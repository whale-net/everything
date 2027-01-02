"""Slack entry points for starting/continuing a whagent-net agent session.

app_mention starts a new per-thread relay workflow (SlackThreadAgentWorkflow,
temporal/whagent/workflow.py). A plain message reply in an already-tracked
thread signals that same workflow rather than starting a new one -- see
get_thread_session's fast "is this thread active" check below.

relay_thread_reply is not a Bolt listener itself: Bolt dispatches only the
first matching listener per event, so events.py's single "message" listener
calls it.
"""

import logging
import re
from dataclasses import dataclass
from typing import Literal

from opentelemetry import trace

from friendly_computing_machine.src.friendly_computing_machine.bot.app import (
    app,
    get_agent_id_for_channel,
    get_bot_config,
    get_slack_web_client,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.identity_link import (
    prompt_identity_link,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    get_agent_link_for_channel,
    get_slack_channel,
    get_thread_session,
    is_music_roundup_thread,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.identity_dal import (
    get_keycloak_identity,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackThreadSession,
    SlackThreadSessionStatusEnum,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.util import (
    get_app_env,
    get_temporal_queue_name,
    signal_workflow,
    start_workflow,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.whagent.workflow import (
    SlackThreadAgentWorkflow,
    SlackThreadAgentWorkflowParams,
    workflow_id_for_thread,
)
from friendly_computing_machine.src.friendly_computing_machine.whagent.client import (
    get_whagent_client,
)

logger = logging.getLogger(__name__)
tracer = trace.get_tracer(__name__)

# Slack renders a mention as "<@U12345> actual text" at the start of the
# message -- strip exactly that leading token, not every mention in the text.
_LEADING_MENTION_RE = re.compile(r"^\s*<@[^>]+>\s*")

# Ephemeral notices for kept-back thread messages.
NOT_STARTER_NOTICE = (
    "This agent is acting for someone else in this thread. "
    "Mention the bot outside the thread to start your own."
)
STARTER_NOT_RECORDED_NOTICE = (
    "This agent no longer follows this thread. "
    "Mention the bot outside the thread to start a new one."
)

ThreadLogReason = Literal["starter_not_recorded", "not_starter"]


@dataclass(frozen=True)
class ThreadDecision:
    """Outcome of the starter-only rules for one message in an ACTIVE thread."""

    pass_on: bool
    notice: str | None = None
    log_reason: ThreadLogReason | None = None


def decide_thread_message(
    *,
    channel_slack_id: str,
    thread_ts: str,
    slack_user_id: str,
    thread_session: SlackThreadSession,
) -> ThreadDecision:
    """Decide whether a human message in an ACTIVE thread reaches the agent.

    Makes no Slack or Temporal calls; reads the round-up run record and the
    channel's enabled agent link, then applies the starter-only rules.
    """
    if is_music_roundup_thread(channel_slack_id, thread_ts):
        # Round-up threads have no agent session behind them.
        return ThreadDecision(pass_on=False)

    starter = thread_session.starter_slack_user_id
    if not starter:
        return ThreadDecision(
            pass_on=False,
            notice=STARTER_NOT_RECORDED_NOTICE,
            log_reason="starter_not_recorded",
        )
    if slack_user_id == starter:
        return ThreadDecision(pass_on=True)

    link = get_agent_link_for_channel(thread_session.slack_channel_id)
    if (
        link is not None
        and link.enabled
        and not link.starter_only
        and thread_session.whagent_agent_id
        and thread_session.whagent_agent_id == link.whagent_agent_id
    ):
        return ThreadDecision(pass_on=True)
    return ThreadDecision(
        pass_on=False,
        notice=NOT_STARTER_NOTICE,
        log_reason="not_starter",
    )


def _strip_bot_mention(text: str) -> str:
    return _LEADING_MENTION_RE.sub("", text, count=1).strip()


def _slack_team_id(event) -> str:
    """The workspace team id for an app_mention event.

    Slack's app_mention payload carries the team as team_id (string) on the
    event, with team sometimes present as a string and sometimes as a dict --
    accept both and ignore anything that isn't a usable team id, so a
    missing/odd team just falls through to the unlinked (unset) behaviour.
    """
    team_id = event.get("team_id")
    if isinstance(team_id, str) and team_id:
        return team_id
    team = event.get("team")
    if isinstance(team, str) and team:
        return team
    if isinstance(team, dict):
        nested = team.get("id")
        if isinstance(nested, str) and nested:
            return nested
    return ""


@app.event("app_mention")
def handle_whagent_app_mention(event, say, client=None, body=None):
    with tracer.start_as_current_span("handle_whagent_app_mention") as span:
        try:
            channel_slack_id = event["channel"]
            thread_ts = event.get("thread_ts") or event["ts"]
            span.set_attribute("slack.channel.id", channel_slack_id)
            span.set_attribute("slack.thread_ts", thread_ts)

            slack_channel = get_slack_channel(slack_channel_slack_id=channel_slack_id)
            existing = (
                get_thread_session(slack_channel.id, thread_ts)
                if slack_channel is not None
                else None
            )
            thread_active = (
                existing is not None
                and existing.status == SlackThreadSessionStatusEnum.ACTIVE
            )
            # An active agent thread is handled by the "message" event: it
            # decides (and notices) for everyone, including unlinked people,
            # so this check runs before the agent and link checks. Round-up
            # threads keep their old mention behaviour instead.
            if thread_active and not is_music_roundup_thread(channel_slack_id, thread_ts):
                span.set_attribute("whagent.thread_already_active", True)
                return

            agent_id = (
                get_agent_id_for_channel(slack_channel.id)
                if slack_channel is not None
                else None
            )
            if agent_id is None:
                span.set_attribute("whagent.agent_configured", False)
                say(
                    text="No whagent-net agent is configured for this channel.",
                    thread_ts=thread_ts,
                )
                return
            span.set_attribute("whagent.agent_id", agent_id)

            # Block-until-linked gate. A mention from a user with no stored
            # Slack->Keycloak mapping gets a one-time link prompt instead of a
            # session, checked before any workflow / slackthreadsession row is
            # created so a blocked mention leaves no orphaned ACTIVE thread.
            # The one lookup below feeds both the gate and on_behalf_of below.
            team_id = _slack_team_id(event)
            slack_user_id = event.get("user", "")
            if not slack_user_id:
                # No human to act for: never fall back to running the agent
                # as fcm's own service account.
                logger.info(
                    "ignoring whagent mention with no slack user channel=%s",
                    channel_slack_id,
                )
                span.set_attribute("whagent.no_slack_user", True)
                return
            identity = get_keycloak_identity(team_id, slack_user_id)
            if identity is None:
                prompt_identity_link(
                    client, channel_slack_id, team_id, slack_user_id, "this agent"
                )
                span.set_attribute("whagent.identity_link_prompted", True)
                return

            # A mention inside an already-active round-up thread replies with
            # nothing; the "message" event for it is handled by the relay.
            if thread_active:
                span.set_attribute("whagent.thread_already_active", True)
                return

            first_message = _strip_bot_mention(event.get("text", ""))
            whagent_client = get_whagent_client()

            # The session runs on behalf of the linked Keycloak identity so
            # whagent-net (and downstream MCP servers) see the human, not the
            # bot. The Slack user never holds a credential -- the asserted
            # subject is only data on fcm's service-credential call.
            span.set_attribute("whagent.on_behalf_of", True)

            workflow_id = workflow_id_for_thread(
                get_app_env(), channel_slack_id, thread_ts
            )
            span.set_attribute("temporal.workflow.id", workflow_id)

            start_workflow(
                SlackThreadAgentWorkflow.run,
                SlackThreadAgentWorkflowParams(
                    channel_slack_id=channel_slack_id,
                    channel_db_id=slack_channel.id,
                    thread_ts=thread_ts,
                    agent_id=agent_id,
                    first_message=first_message,
                    slack_user_id=slack_user_id,
                    whagent_ui_public_url=whagent_client.ui_public_url,
                    on_behalf_of_iss=identity.keycloak_iss,
                    on_behalf_of_sub=identity.keycloak_sub,
                ),
                id=workflow_id,
                task_queue=get_temporal_queue_name("main"),
            )
            span.set_attribute("temporal.workflow.started", True)
        except Exception as e:
            span.record_exception(e)
            span.set_status(trace.Status(trace.StatusCode.ERROR, str(e)))
            raise


def _send_thread_notice(
    client, event, channel_slack_id: str, thread_ts: str, user_id: str, text: str
) -> None:
    """Best-effort ephemeral notice; a send failure never passes the message on."""
    try:
        if client is None:
            client = get_slack_web_client(_slack_team_id(event))
        if client is None:
            logger.warning(
                "no Slack client for starter-only notice channel=%s thread_ts=%s",
                channel_slack_id,
                thread_ts,
            )
            return
        client.chat_postEphemeral(
            channel=channel_slack_id,
            user=user_id,
            thread_ts=thread_ts,
            text=text,
        )
    except Exception:
        logger.warning(
            "failed to send starter-only notice channel=%s thread_ts=%s",
            channel_slack_id,
            thread_ts,
            exc_info=True,
        )


def relay_thread_reply(event, client=None) -> bool:
    """Signal the thread's relay workflow if this message belongs to an active one.

    Returns True if the message was relayed.
    """
    with tracer.start_as_current_span("relay_whagent_thread_reply") as span:
        try:
            # Only plain user messages are turns -- edits, joins, bot
            # posts (including the relay's own placeholder/status
            # messages) never are.
            if event.get("subtype") is not None or event.get("bot_id"):
                return False

            thread_ts = event.get("thread_ts")
            if not thread_ts:
                return False  # not a threaded reply

            user_id = event.get("user")
            if user_id is None:
                return False
            config = get_bot_config()
            if user_id in config.BOT_SLACK_USER_IDS:
                return False

            channel_slack_id = event["channel"]
            slack_channel = get_slack_channel(slack_channel_slack_id=channel_slack_id)
            if slack_channel is None:
                return False

            thread_session = get_thread_session(slack_channel.id, thread_ts)
            if (
                thread_session is None
                or thread_session.status != SlackThreadSessionStatusEnum.ACTIVE
            ):
                return False

            # Decide before any signal is sent, so kept-back text can never
            # join a later combined turn.
            decision = decide_thread_message(
                channel_slack_id=channel_slack_id,
                thread_ts=thread_ts,
                slack_user_id=user_id,
                thread_session=thread_session,
            )
            if not decision.pass_on:
                if decision.log_reason is not None:
                    logger.info(
                        "starter-only kept thread message channel=%s thread_ts=%s "
                        "slack_user_id=%s reason=%s",
                        channel_slack_id,
                        thread_ts,
                        user_id,
                        decision.log_reason,
                    )
                    span.set_attribute("whagent.starter_only.kept", True)
                    span.set_attribute(
                        "whagent.starter_only.reason", decision.log_reason
                    )
                if decision.notice is not None:
                    _send_thread_notice(
                        client,
                        event,
                        channel_slack_id,
                        thread_ts,
                        user_id,
                        decision.notice,
                    )
                return False

            text = _strip_bot_mention(event.get("text", ""))
            workflow_id = workflow_id_for_thread(
                get_app_env(), channel_slack_id, thread_ts
            )
            span.set_attribute("temporal.workflow.id", workflow_id)

            signal_workflow(workflow_id, SlackThreadAgentWorkflow.queue_message, text)
            span.set_attribute("whagent.signal.sent", True)
            return True
        except Exception as e:
            span.record_exception(e)
            span.set_status(trace.Status(trace.StatusCode.ERROR, str(e)))
            raise

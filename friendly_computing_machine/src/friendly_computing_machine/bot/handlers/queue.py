"""/queue slash command and its join/close button handlers."""

import datetime
import json
import logging
import re
import threading
from collections import defaultdict

from slack_bolt import Ack, Respond

from friendly_computing_machine.src.friendly_computing_machine.bot.app import app
from friendly_computing_machine.src.friendly_computing_machine.bot.slack_client import (
    SlackWebClientFCM,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    list_live_ping_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    close_queue,
    get_queue_snapshot,
    join_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_publish import (
    publish_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    PING_QUEUE_CLOSE_ACTION,
    PING_QUEUE_JOIN_ACTION,
    render_queue_blocks,
    render_queue_text,
)

logger = logging.getLogger(__name__)

QUEUE_COMMAND = "/queue"
PING_QUEUE_TAG_CALLBACK = "ping_queue_tag_modal"
PING_QUEUE_TITLE_BLOCK = "ping_queue_title"
PING_QUEUE_GROUPS_BLOCK = "ping_queue_groups"
_VALUE = "value"

DEFAULT_DURATION_MINUTES = 10
MIN_DURATION_MINUTES = 1
MAX_DURATION_MINUTES = 120
# Slack rejects a multi_static_select with more than 100 options.
MAX_TAG_OPTIONS = 100
USAGE = (
    "Usage: /queue or /queue <N>m, for example /queue 30m. "
    "Duration is 1-120 minutes; the default is 10 minutes."
)

_queue_locks = defaultdict(threading.Lock)


def _now():
    return datetime.datetime.now(datetime.UTC)


def parse_queue_duration_minutes(text):
    stripped = (text or "").strip()
    if not stripped:
        return DEFAULT_DURATION_MINUTES
    match = re.fullmatch(r"(\d+)m", stripped)
    if match is None:
        return None
    minutes = int(match.group(1))
    if minutes not in range(MIN_DURATION_MINUTES, MAX_DURATION_MINUTES + 1):
        return None
    return minutes


def _plain(text):
    return {"type": "plain_text", "text": text}


def build_queue_tag_modal(groups, channel_id, team_id, duration_minutes):
    blocks = [
        {
            "type": "input",
            "block_id": PING_QUEUE_TITLE_BLOCK,
            "optional": True,
            "label": _plain("Title (optional)"),
            "element": {
                "type": "plain_text_input",
                "action_id": _VALUE,
                "max_length": 80,
            },
        }
    ]
    if groups:
        if len(groups) > MAX_TAG_OPTIONS:
            logger.warning(
                "ping group dropdown truncated to %s of %s groups",
                MAX_TAG_OPTIONS,
                len(groups),
            )
            groups = groups[:MAX_TAG_OPTIONS]
        blocks.append(
            {
                "type": "input",
                "block_id": PING_QUEUE_GROUPS_BLOCK,
                "optional": True,
                "label": _plain("Tag ping groups"),
                "element": {
                    "type": "multi_static_select",
                    "action_id": _VALUE,
                    "placeholder": _plain("Select groups"),
                    "options": [
                        {"text": _plain(g.name), "value": str(g.id)} for g in groups
                    ],
                },
            }
        )
    else:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": "No ping groups yet."},
            }
        )
    metadata = json.dumps(
        {
            "channel_id": channel_id,
            "team_id": team_id,
            "duration_minutes": duration_minutes,
        }
    )
    return {
        "type": "modal",
        "callback_id": PING_QUEUE_TAG_CALLBACK,
        "private_metadata": metadata,
        "title": _plain("Open a queue"),
        "submit": _plain("Open queue"),
        "close": _plain("Cancel"),
        "blocks": blocks,
    }


def _refresh(client, snapshot):
    queue = snapshot.queue
    if queue.slack_message_ts is None:
        logger.warning("queue %s has no message to update", queue.id)
        return
    now = _now()
    client.chat_update(
        channel=queue.slack_channel_id,
        ts=queue.slack_message_ts,
        text=render_queue_text(snapshot, now),
        blocks=render_queue_blocks(snapshot, now),
    )


@app.command(QUEUE_COMMAND)
def handle_queue_command(ack: Ack, respond: Respond, command, client: SlackWebClientFCM):
    ack()
    minutes = parse_queue_duration_minutes(command.get("text", ""))
    if minutes is None:
        respond(text=USAGE, response_type="ephemeral", replace_original=False)
        return
    groups = list_live_ping_groups(command["team_id"])
    client.views_open(
        trigger_id=command["trigger_id"],
        view=build_queue_tag_modal(
            groups, command["channel_id"], command["team_id"], minutes
        ),
    )


@app.view(PING_QUEUE_TAG_CALLBACK)
def handle_queue_tag_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    metadata = json.loads(view.get("private_metadata") or "{}")
    channel_id = metadata.get("channel_id")
    team_id = metadata.get("team_id") or body.get("team", {}).get("id")
    minutes = int(metadata.get("duration_minutes", DEFAULT_DURATION_MINUTES))
    user_id = body["user"]["id"]
    values = view.get("state", {}).get("values", {})
    title_raw = values.get(PING_QUEUE_TITLE_BLOCK, {}).get(_VALUE, {}).get("value")
    title = title_raw.strip() if title_raw else None
    selected = (
        values.get(PING_QUEUE_GROUPS_BLOCK, {}).get(_VALUE, {}).get("selected_options")
        or []
    )
    group_ids = tuple(int(o["value"]) for o in selected)
    try:
        publish_queue(
            client,
            team_id,
            channel_id,
            user_id,
            datetime.timedelta(minutes=minutes),
            _now(),
            group_ids=group_ids,
            title=title,
        )
    except Exception:
        logger.exception("could not post queue for %s", user_id)
        ack(
            response_action="errors",
            errors={PING_QUEUE_TITLE_BLOCK: "Could not post the queue here."},
        )
        return
    ack()


@app.action(PING_QUEUE_JOIN_ACTION)
def handle_queue_join(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    user_id = body["user"]["id"]
    team_id = body.get("team", {}).get("id")
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        if team_id is None:
            snapshot = get_queue_snapshot(queue_id)
            team_id = snapshot.queue.slack_team_id if snapshot else ""
        join_queue(queue_id, team_id, user_id, _now())
        snapshot = get_queue_snapshot(queue_id)
        if snapshot is not None:
            _refresh(client, snapshot)
        else:
            logger.warning("join for unknown queue %s", queue_id)


@app.action(PING_QUEUE_CLOSE_ACTION)
def handle_queue_close(ack: Ack, body, respond: Respond, client: SlackWebClientFCM):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        snapshot = get_queue_snapshot(queue_id)
        if snapshot is None:
            logger.warning("close requested for unknown queue %s", queue_id)
            return
        if snapshot.queue.creator_slack_user_id != user_id:
            respond(
                text="Only the person who opened this queue can close it.",
                response_type="ephemeral",
                replace_original=False,
            )
            return
        close_queue(queue_id, "creator", user_id, _now())
        snapshot = get_queue_snapshot(queue_id)
        if snapshot is not None:
            _refresh(client, snapshot)
    logger.info("queue %s closed by %s", queue_id, user_id)

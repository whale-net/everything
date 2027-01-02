"""Ping queue tick activity: refresh open queues, expire due ones."""

import datetime
import logging

from temporalio import activity

from friendly_computing_machine.src.friendly_computing_machine.bot.app import (
    get_slack_web_client,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    close_queue,
    get_queue_snapshot,
    list_due_eta_signups,
    list_open_queues,
    mark_eta_pinged,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    render_eta_ping_message,
    render_queue_blocks,
    render_queue_text,
)

logger = logging.getLogger(__name__)


def _as_aware(when):
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def tick_ping_queues(client, now, session=None):
    """Re-render each open queue; close due queues with reason expired."""
    for queue in list_open_queues(session=session):
        # One failing queue must not stop the others from re-rendering this tick.
        try:
            past_close = not (_as_aware(queue.close_at) > _as_aware(now))
            if past_close:
                close_queue(queue.id, "expired", None, now, session=session)
            snapshot = get_queue_snapshot(queue.id, session=session)
            if snapshot is None or snapshot.queue.slack_message_ts is None:
                logger.warning("queue %s has no message to update", queue.id)
                continue
            queue_client = (
                client
                if client is not None
                else get_slack_web_client(snapshot.queue.slack_team_id)
            )
            if queue_client is None:
                logger.warning(
                    "skipping ping queue %s update: no active Slack client for team_id=%s",
                    queue.id,
                    snapshot.queue.slack_team_id,
                )
                continue
            queue_client.chat_update(
                channel=snapshot.queue.slack_channel_id,
                ts=snapshot.queue.slack_message_ts,
                text=render_queue_text(snapshot, now),
                blocks=render_queue_blocks(snapshot, now),
            )
        except Exception:
            logger.exception("ping queue %s tick failed; continuing with other queues", queue.id)

    for signup, queue in list_due_eta_signups(now, session=session):
        try:
            if queue.slack_message_ts is None:
                logger.warning("eta ping for queue %s has no message to reply to", queue.id)
                continue
            queue_client = (
                client
                if client is not None
                else get_slack_web_client(queue.slack_team_id)
            )
            if queue_client is None:
                logger.warning(
                    "skipping eta ping signup %s: no active Slack client for team_id=%s",
                    signup.id,
                    queue.slack_team_id,
                )
                continue
            if not mark_eta_pinged(signup.id, now, session=session):
                continue
            queue_client.chat_postMessage(
                channel=queue.slack_channel_id,
                thread_ts=queue.slack_message_ts,
                text=render_eta_ping_message(signup, queue),
            )
        except Exception:
            logger.exception(
                "eta ping for signup %s on queue %s failed; continuing",
                signup.id,
                queue.id,
            )


@activity.defn
async def tick_ping_queues_activity(now: datetime.datetime) -> None:
    tick_ping_queues(None, now)


@activity.defn
async def run_due_queue_redraws_activity(now: datetime.datetime) -> None:
    raise NotImplementedError(
        "run_due_queue_redraws_activity: implemented in the Implementation lane"
    )

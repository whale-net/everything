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
    list_open_queues,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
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


@activity.defn
async def tick_ping_queues_activity(now: datetime.datetime) -> None:
    tick_ping_queues(None, now)

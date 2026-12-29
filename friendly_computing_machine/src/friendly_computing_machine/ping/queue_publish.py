"""Bolt-free ping queue publishing."""

import logging

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    get_queue_snapshot,
    open_queue,
    set_queue_message,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    render_queue_blocks,
    render_queue_text,
)

logger = logging.getLogger(__name__)


def publish_queue(client, team_id, channel_id, creator_user_id, duration, now, group_ids=(), title=None):
    # group_ids are accepted here and persisted by the tagging task.
    queue = open_queue(
        team_id,
        channel_id,
        creator_user_id,
        duration,
        now,
        title=title,
    )
    snapshot = get_queue_snapshot(queue.id)
    response = client.chat_postMessage(
        channel=channel_id,
        text=render_queue_text(snapshot, now),
        blocks=render_queue_blocks(snapshot, now),
    )
    set_queue_message(queue.id, response["ts"])
    logger.info(
        "queue %s opened by %s in %s", queue.id, creator_user_id, channel_id
    )
    posted = get_queue_snapshot(queue.id)
    return posted.queue if posted is not None else queue

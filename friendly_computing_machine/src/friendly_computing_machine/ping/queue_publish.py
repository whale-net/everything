"""Bolt-free ping queue publishing."""

import logging

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    list_live_members,
    list_live_ping_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    get_queue_snapshot,
    open_queue,
    record_mentions,
    set_queue_message,
    tag_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    render_queue_blocks,
    render_queue_text,
)

logger = logging.getLogger(__name__)


def _channel_member_ids(client, channel_id):
    member_ids = set()
    cursor = None
    seen_cursors = set()
    while True:
        response = client.conversations_members(channel=channel_id, cursor=cursor)
        member_ids.update(response.get("members", []) or [])
        metadata = response.get("response_metadata", {}) or {}
        cursor = metadata.get("next_cursor") or None
        if not cursor or cursor in seen_cursors:
            break
        seen_cursors.add(cursor)
    return member_ids


def publish_queue(
    client,
    team_id,
    channel_id,
    creator_user_id,
    duration,
    now,
    group_ids=(),
    title=None,
    capacity=None,
):
    requested = tuple(dict.fromkeys(int(g) for g in group_ids or ()))
    if requested:
        live_ids = {g.id for g in list_live_ping_groups(team_id)}
        not_live = [g for g in requested if g not in live_ids]
        if not_live:
            raise ValueError(f"ping group {not_live[0]} is not live")
    queue = open_queue(
        team_id,
        channel_id,
        creator_user_id,
        duration,
        now,
        title=title,
        capacity=capacity,
    )
    tagged_ids = tag_groups(queue.id, requested, creator_user_id, now) if requested else []
    if tagged_ids:
        members: dict[tuple[str, str], int] = {}
        for group_id in tagged_ids:
            for member_team_id, member_user_id in list_live_members(group_id):
                members.setdefault((member_team_id, member_user_id), group_id)
        if members:
            channel_members = _channel_member_ids(client, channel_id)
            record_mentions(
                queue.id,
                [
                    (group_id, member_team_id, member_user_id, member_user_id in channel_members)
                    for (member_team_id, member_user_id), group_id in members.items()
                ],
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

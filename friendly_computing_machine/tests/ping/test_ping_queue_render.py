"""Ping queue rendering: rounded time left, closed state."""

import datetime

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueSignup,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    PING_QUEUE_JOIN_ACTION,
    render_queue_blocks,
    render_queue_text,
)

NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)


def _queue(close_at, closed_at=None):
    return PingQueue(
        id=7,
        slack_team_id="T_PING",
        slack_channel_id="C_GENERAL",
        slack_message_ts="111.222",
        creator_slack_user_id="U_CREATOR",
        opened_at=NOW,
        close_at=close_at,
        closed_at=closed_at,
    )


def _texts(blocks):
    return " ".join(
        b.get("text", {}).get("text", "") for b in blocks if isinstance(b, dict)
    )


def _action_ids(blocks):
    ids = []
    for block in blocks:
        for element in block.get("elements", []) or []:
            ids.append(element.get("action_id"))
        accessory = block.get("accessory") or {}
        if accessory:
            ids.append(accessory.get("action_id"))
    return ids


def test_time_left_rounds_to_minutes():
    close_at = NOW + datetime.timedelta(minutes=9, seconds=40)
    snap = PingQueueSnapshot(queue=_queue(close_at), signups=[])
    blocks = render_queue_blocks(snap, NOW)
    assert "10 minutes left" in _texts(blocks)
    assert "10 minutes left" in render_queue_text(snap, NOW)

    close_at = NOW + datetime.timedelta(minutes=9, seconds=20)
    snap = PingQueueSnapshot(queue=_queue(close_at), signups=[])
    assert "9 minutes left" in _texts(render_queue_blocks(snap, NOW))


def test_closed_render_has_no_join_button():
    closed_at = NOW + datetime.timedelta(minutes=3)
    signup = PingQueueSignup(
        id=1,
        queue_id=7,
        slack_team_id="T_PING",
        slack_user_id="U_BOB",
        signed_up_at=NOW,
    )
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), closed_at=closed_at),
        signups=[signup],
    )
    blocks = render_queue_blocks(snap, NOW)
    assert "Closed" in _texts(blocks)
    assert "Closed" in render_queue_text(snap, NOW)
    assert PING_QUEUE_JOIN_ACTION not in _action_ids(blocks)
    assert "1 person joined" in _texts(blocks)

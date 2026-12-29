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
    assert "10 minutes remain" in _texts(blocks)
    assert "10 minutes remain" in render_queue_text(snap, NOW)

    close_at = NOW + datetime.timedelta(minutes=9, seconds=20)
    snap = PingQueueSnapshot(queue=_queue(close_at), signups=[])
    assert "9 minutes remain" in _texts(render_queue_blocks(snap, NOW))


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
    assert "Players:" in _texts(blocks)


def _signup(user_id, signup_id):
    return PingQueueSignup(
        id=signup_id,
        queue_id=7,
        slack_team_id="T_PING",
        slack_user_id=user_id,
        signed_up_at=NOW,
    )


def test_text_layout_with_title():
    queue = _queue(NOW + datetime.timedelta(minutes=10))
    queue.title = "Raid night"
    snap = PingQueueSnapshot(
        queue=queue, signups=[_signup("U_BOB", 1), _signup("U_CAROL", 2)]
    )
    assert render_queue_text(snap, NOW) == (
        "<@U_CREATOR> has started a queue: Raid night\n"
        "10 minutes remain\n"
        "Players:\n"
        "- <@U_BOB>\n"
        "- <@U_CAROL>"
    )


def test_text_layout_without_title():
    queue = _queue(NOW + datetime.timedelta(minutes=10))
    queue.title = None
    snap = PingQueueSnapshot(queue=queue, signups=[])
    assert render_queue_text(snap, NOW) == (
        "<@U_CREATOR> has started a queue.\n10 minutes remain\nPlayers:"
    )


def test_players_are_mentions_in_join_order():
    queue = _queue(NOW + datetime.timedelta(minutes=10))
    queue.title = "Raid night"
    snap = PingQueueSnapshot(
        queue=queue,
        signups=[
            _signup("U_CAROL", 1),
            _signup("U_BOB", 2),
            _signup("U_DAN", 3),
        ],
    )
    expected_players = ["- <@U_CAROL>", "- <@U_BOB>", "- <@U_DAN>"]
    assert render_queue_text(snap, NOW).split("\n")[3:] == expected_players
    block_lines = render_queue_blocks(snap, NOW)[0]["text"]["text"].split("\n")
    assert block_lines[3:] == expected_players


def test_closed_line():
    queue = _queue(
        NOW + datetime.timedelta(minutes=10),
        closed_at=NOW + datetime.timedelta(minutes=3),
    )
    queue.title = "Raid night"
    snap = PingQueueSnapshot(queue=queue, signups=[_signup("U_BOB", 1)])
    text_lines = render_queue_text(snap, NOW).split("\n")
    block_lines = render_queue_blocks(snap, NOW)[0]["text"]["text"].split("\n")
    for lines in (text_lines, block_lines):
        assert lines[:4] == [
            "<@U_CREATOR> has started a queue: Raid night",
            "Closed",
            "Players:",
            "- <@U_BOB>",
        ]
        assert not any("minutes remain" in line for line in lines)


def test_blocks_match_text_layout():
    for closed_at in (None, NOW + datetime.timedelta(minutes=3)):
        queue = _queue(
            NOW + datetime.timedelta(minutes=10), closed_at=closed_at
        )
        queue.title = "Raid night"
        snap = PingQueueSnapshot(
            queue=queue,
            signups=[_signup("U_BOB", 1), _signup("U_CAROL", 2)],
        )
        blocks = render_queue_blocks(snap, NOW)
        assert blocks[0]["text"]["text"] == render_queue_text(snap, NOW)

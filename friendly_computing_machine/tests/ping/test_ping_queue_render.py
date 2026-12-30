"""Ping queue rendering: Slack emojis, +N spots, states, actions, thread helpers."""

import datetime
import re

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueSignup,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    PING_QUEUE_CLOSE_ACTION,
    PING_QUEUE_DECLINE_ACTION,
    PING_QUEUE_JOIN_ACTION,
    PING_QUEUE_JOIN_OPTION_ACTION,
    PING_QUEUE_LATE_INTEREST_ACTION,
    PING_QUEUE_LEAVE_ACTION,
    PING_QUEUE_REPING_ACTION,
    render_full_thread_message,
    render_queue_blocks,
    render_queue_text,
    render_reping_message,
)

NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)
EMOJI_SHORTCODE = re.compile(r":[a-z0-9_+-]+:")


def _queue(
    close_at,
    closed_at=None,
    close_reason=None,
    title=None,
    capacity=None,
    repinged_at=None,
):
    return PingQueue(
        id=7,
        slack_team_id="T_PING",
        slack_channel_id="C_GENERAL",
        slack_message_ts="111.222",
        title=title,
        creator_slack_user_id="U_CREATOR",
        opened_at=NOW,
        close_at=close_at,
        closed_at=closed_at,
        close_reason=close_reason,
        capacity=capacity,
        repinged_at=repinged_at,
    )


def _signup(user_id, signup_id, withdrawn_at=None):
    return PingQueueSignup(
        id=signup_id,
        queue_id=7,
        slack_team_id="T_PING",
        slack_user_id=user_id,
        signed_up_at=NOW,
        withdrawn_at=withdrawn_at,
    )


def _texts(blocks):
    parts = []
    for block in blocks:
        if not isinstance(block, dict):
            continue
        text = block.get("text", {}).get("text")
        if text:
            parts.append(text)
        if block.get("type") == "context":
            for el in block.get("elements", []) or []:
                if el.get("text"):
                    parts.append(el["text"])
    return " ".join(parts)


def _action_buttons(blocks):
    buttons = []
    for block in blocks:
        if block.get("type") == "actions":
            buttons.extend(block.get("elements", []) or [])
    return buttons


def _action_ids(blocks):
    return [b.get("action_id") for b in _action_buttons(blocks)]


def test_time_left_rounds_to_minutes_and_singular():
    close_at = NOW + datetime.timedelta(minutes=9, seconds=40)
    snap = PingQueueSnapshot(queue=_queue(close_at), signups=[])
    blocks = render_queue_blocks(snap, NOW)
    assert "10 minutes remaining" in _texts(blocks)
    assert "10 minutes remaining" in render_queue_text(snap, NOW)

    close_at = NOW + datetime.timedelta(minutes=9, seconds=20)
    snap = PingQueueSnapshot(queue=_queue(close_at), signups=[])
    assert "9 minutes remaining" in _texts(render_queue_blocks(snap, NOW))

    close_at = NOW + datetime.timedelta(minutes=1, seconds=10)
    snap = PingQueueSnapshot(queue=_queue(close_at), signups=[])
    assert "1 minute remaining" in _texts(render_queue_blocks(snap, NOW))
    assert "1 minute remaining" in render_queue_text(snap, NOW)


def test_emojis_present_in_open_full_and_closed_renders():
    open_snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), title="Raid night"),
        signups=[_signup("U_BOB", 1)],
    )
    full_snap = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=2),
            close_reason="full",
            title="Raid night",
            capacity=1,
        ),
        signups=[_signup("U_BOB", 1)],
    )
    closed_snap = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=3),
            close_reason="creator",
            title="Raid night",
        ),
        signups=[_signup("U_BOB", 1)],
    )

    for snap, expected_emoji in (
        (open_snap, ":hourglass_flowing_sand:"),
        (full_snap, ":white_check_mark:"),
        (closed_snap, ":lock:"),
    ):
        blocks_text = _texts(render_queue_blocks(snap, NOW))
        fallback_text = render_queue_text(snap, NOW)
        assert expected_emoji in blocks_text
        assert expected_emoji in fallback_text
        assert EMOJI_SHORTCODE.search(blocks_text)
        assert EMOJI_SHORTCODE.search(fallback_text)


def test_spots_counter_with_and_without_capacity():
    capped = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), capacity=5),
        signups=[_signup("U_BOB", 1), _signup("U_CAROL", 2)],
    )
    capped_blocks = _texts(render_queue_blocks(capped, NOW))
    capped_text = render_queue_text(capped, NOW)
    assert "2 / 5" in capped_blocks
    assert "(3 open)" in capped_blocks
    assert ":ticket:" in capped_blocks
    assert "2 / 5" in capped_text

    uncapped = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), capacity=None),
        signups=[_signup("U_BOB", 1), _signup("U_CAROL", 2)],
    )
    uncapped_blocks = _texts(render_queue_blocks(uncapped, NOW))
    uncapped_text = render_queue_text(uncapped, NOW)
    assert " / " not in uncapped_blocks
    assert " / " not in uncapped_text
    assert "2 joined" in uncapped_blocks
    assert "2 joined" in uncapped_text


def test_players_rendered_as_mentions_in_join_order_with_divider():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), title="Raid night"),
        signups=[
            _signup("U_CAROL", 1),
            _signup("U_BOB", 2),
            _signup("U_DAN", 3),
        ],
    )
    blocks = render_queue_blocks(snap, NOW)
    assert blocks[1] == {"type": "divider"}
    roster_text = blocks[2]["text"]["text"]
    assert roster_text.split("\n")[1:] == [
        "- <@U_CAROL>",
        "- <@U_BOB>",
        "- <@U_DAN>",
    ]
    assert "<@U_CAROL> <@U_BOB> <@U_DAN>" in render_queue_text(snap, NOW)


def test_empty_players_shows_italic_prompt():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10)),
        signups=[],
    )
    blocks = render_queue_blocks(snap, NOW)
    assert "_No one has joined yet — be the first!_" in blocks[2]["text"]["text"]


def test_tagged_groups_and_mentions_use_bell_and_warning_emojis():
    group = PingGroup(
        id=1,
        name="raid-team",
        slack_team_id="T_PING",
        created_by_slack_user_id="U_CREATOR",
    )
    reached = PingQueueMention(
        id=1,
        queue_id=7,
        ping_group_id=1,
        slack_team_id="T_PING",
        slack_user_id="U_IN",
        reached=True,
        created_at=NOW,
    )
    unreached = PingQueueMention(
        id=2,
        queue_id=7,
        ping_group_id=1,
        slack_team_id="T_PING",
        slack_user_id="U_OUT",
        reached=False,
        created_at=NOW,
    )
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10)),
        signups=[],
        tagged_groups=[group],
        mentions=[reached, unreached],
    )
    text = _texts(render_queue_blocks(snap, NOW))
    assert ":bell:" in text
    assert "raid-team" in text
    assert "<@U_IN>" in text
    assert ":warning:" in text
    assert "<@U_OUT>" in text


def test_open_actions_have_join_primary_leave_and_close():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10)),
        signups=[],
    )
    blocks = render_queue_blocks(snap, NOW)
    buttons = _action_buttons(blocks)
    assert [b["action_id"] for b in buttons] == [
        PING_QUEUE_JOIN_ACTION,
        PING_QUEUE_JOIN_OPTION_ACTION,
        PING_QUEUE_DECLINE_ACTION,
        PING_QUEUE_LEAVE_ACTION,
        PING_QUEUE_CLOSE_ACTION,
    ]
    assert buttons[0]["style"] == "primary"


def test_full_before_expiry_shows_leave_and_reping():
    snap = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=2),
            close_reason="full",
            capacity=1,
        ),
        signups=[_signup("U_BOB", 1)],
    )
    blocks = render_queue_blocks(snap, NOW + datetime.timedelta(minutes=3))
    assert _action_ids(blocks) == [
        PING_QUEUE_LEAVE_ACTION,
        PING_QUEUE_REPING_ACTION,
        PING_QUEUE_LATE_INTEREST_ACTION,
    ]
    assert "Full — queue closed" in _texts(blocks)


def test_full_after_expiry_omits_leave_but_keeps_reping():
    close_at = NOW + datetime.timedelta(minutes=10)
    snap = PingQueueSnapshot(
        queue=_queue(
            close_at,
            closed_at=NOW + datetime.timedelta(minutes=2),
            close_reason="full",
            capacity=1,
        ),
        signups=[_signup("U_BOB", 1)],
    )
    blocks = render_queue_blocks(snap, close_at)
    assert _action_ids(blocks) == [
        PING_QUEUE_REPING_ACTION,
        PING_QUEUE_LATE_INTEREST_ACTION,
    ]


def test_closed_before_reping_shows_reping_only_with_signups():
    closed_with_signup = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=3),
            close_reason="expired",
        ),
        signups=[_signup("U_BOB", 1)],
    )
    blocks = render_queue_blocks(closed_with_signup, NOW)
    assert "Queue Closed" in _texts(blocks)
    assert _action_ids(blocks) == [
        PING_QUEUE_REPING_ACTION,
        PING_QUEUE_LATE_INTEREST_ACTION,
    ]

    closed_empty = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=3),
            close_reason="expired",
        ),
        signups=[],
    )
    assert _action_ids(render_queue_blocks(closed_empty, NOW)) == [
        PING_QUEUE_LATE_INTEREST_ACTION
    ]


def test_closed_after_reping_omits_button_and_shows_context_note():
    snap = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=3),
            close_reason="expired",
            repinged_at=NOW + datetime.timedelta(minutes=10),
        ),
        signups=[_signup("U_BOB", 1)],
    )
    blocks = render_queue_blocks(snap, NOW + datetime.timedelta(minutes=11))
    assert PING_QUEUE_REPING_ACTION not in _action_ids(blocks)
    context_blocks = [b for b in blocks if b.get("type") == "context"]
    assert len(context_blocks) == 1
    assert ":mega:" in context_blocks[0]["elements"][0]["text"]
    assert "re-pinged" in context_blocks[0]["elements"][0]["text"]


def test_render_full_thread_message_mentions_creator():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), capacity=3),
        signups=[_signup("U_A", 1), _signup("U_B", 2), _signup("U_C", 3)],
    )
    msg = render_full_thread_message(snap)
    assert ":tada:" in msg
    assert "<@U_CREATOR>" in msg
    assert "3" in msg


def test_render_reping_message_mentions_all_active_signups():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), capacity=3),
        signups=[
            _signup("U_A", 1),
            _signup("U_WITHDRAWN", 2, withdrawn_at=NOW + datetime.timedelta(minutes=1)),
            _signup("U_B", 3),
        ],
    )
    msg = render_reping_message(snap)
    assert ":loudspeaker:" in msg
    assert "<@U_A>" in msg
    assert "<@U_B>" in msg
    assert "<@U_WITHDRAWN>" not in msg


def test_withdrawn_signups_excluded_from_blocks_and_text():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10), capacity=2),
        signups=[
            _signup("U_ACTIVE", 1),
            _signup("U_GONE", 2, withdrawn_at=NOW + datetime.timedelta(minutes=1)),
        ],
    )
    blocks_text = _texts(render_queue_blocks(snap, NOW))
    fallback_text = render_queue_text(snap, NOW)
    assert "1 / 2" in blocks_text
    assert "<@U_ACTIVE>" in blocks_text
    assert "<@U_GONE>" not in blocks_text
    assert "1 / 2" in fallback_text
    assert "<@U_ACTIVE>" in fallback_text
    assert "<@U_GONE>" not in fallback_text


def test_spots_counter_shows_full_suffix_at_capacity():
    snap = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=2),
            close_reason="full",
            capacity=2,
        ),
        signups=[_signup("U_A", 1), _signup("U_B", 2)],
    )
    blocks_text = _texts(render_queue_blocks(snap, NOW + datetime.timedelta(minutes=3)))
    assert "`2 / 2` (full)" in blocks_text


def test_late_interest_rendered_as_non_blocking_section():
    snap = PingQueueSnapshot(
        queue=_queue(
            NOW + datetime.timedelta(minutes=10),
            closed_at=NOW + datetime.timedelta(minutes=3),
            close_reason="expired",
        ),
        signups=[_signup("U_BOB", 1)],
        late_interests=[
            PingQueueLateInterest(
                id=1,
                queue_id=7,
                slack_team_id="T_PING",
                slack_user_id="U_LATE",
                created_at=NOW + datetime.timedelta(minutes=5),
            )
        ],
    )
    blocks_text = _texts(render_queue_blocks(snap, NOW + datetime.timedelta(minutes=6)))
    fallback_text = render_queue_text(snap, NOW + datetime.timedelta(minutes=6))
    assert "Late interest" in blocks_text
    assert "non-blocking" in blocks_text
    assert "<@U_LATE>" in blocks_text
    assert "Late interest: <@U_LATE>" in fallback_text


def test_declines_rendered_as_non_blocking_section():
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=10)),
        signups=[_signup("U_BOB", 1)],
        declines=[
            PingQueueDecline(
                id=1,
                queue_id=7,
                slack_team_id="T_PING",
                slack_user_id="U_NO",
                created_at=NOW + datetime.timedelta(minutes=1),
            )
        ],
    )
    blocks_text = _texts(render_queue_blocks(snap, NOW + datetime.timedelta(minutes=2)))
    fallback_text = render_queue_text(snap, NOW + datetime.timedelta(minutes=2))
    assert "Can't make it" in blocks_text
    assert "<@U_NO>" in blocks_text
    assert "Can't make it: <@U_NO>" in fallback_text

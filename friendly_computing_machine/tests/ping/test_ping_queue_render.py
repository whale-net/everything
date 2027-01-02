"""Ping queue rendering: Slack emojis, +N spots, states, actions, thread helpers."""

import datetime
import html
import json
import re

import pytest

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
    render_eta_ping_blocks,
    render_eta_ping_message,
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


def _signup(
    user_id,
    signup_id,
    withdrawn_at=None,
    eta_at=None,
    eta_note=None,
    eta_note_plain=False,
):
    return PingQueueSignup(
        id=signup_id,
        queue_id=7,
        slack_team_id="T_PING",
        slack_user_id=user_id,
        signed_up_at=NOW,
        withdrawn_at=withdrawn_at,
        eta_at=eta_at,
        eta_note=eta_note,
        eta_note_plain=eta_note_plain,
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


# Slack syntax that notifies, links, or restyles when interpreted as mrkdwn.
PLAIN_AWKWARD_NOTES = [
    "<@U123>",
    "<!channel>",
    "<!here>",
    "<http://x|click>",
    "&amp;",
    "*b*",
    "_i_",
    "`code`",
    ":tada:",
    "http://example.com/some/path",
]


def _saturated_120(token):
    return ((token + " ") * 60)[:120]


PLAIN_LONG_NOTES = [_saturated_120(t) for t in PLAIN_AWKWARD_NOTES] + ["x" * 120]
PLAIN_ALL_NOTES = PLAIN_AWKWARD_NOTES + PLAIN_LONG_NOTES


def _rich_text_blocks(blocks):
    return [b for b in blocks if b.get("type") == "rich_text"]


def _rich_text_elements(blocks):
    return [
        element
        for block in _rich_text_blocks(blocks)
        for section in block.get("elements", [])
        for element in section.get("elements", [])
    ]


def _mrkdwn_section_texts(blocks):
    return [
        b["text"]["text"]
        for b in blocks
        if b.get("type") == "section" and b.get("text", {}).get("type") == "mrkdwn"
    ]


@pytest.mark.parametrize("note", PLAIN_ALL_NOTES)
def test_agent_note_is_verbatim_rich_text_in_roster(note):
    signup = _signup(
        "U_BOB",
        1,
        eta_at=NOW + datetime.timedelta(minutes=10),
        eta_note=note,
        eta_note_plain=True,
    )
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=20)), signups=[signup]
    )
    blocks = render_queue_blocks(snap, NOW)
    rich = _rich_text_blocks(blocks)
    assert rich, "agent note must be rendered in rich_text blocks"
    player_sections = [
        section
        for block in rich
        for section in block["elements"]
        if any(
            e.get("type") == "user" and e.get("user_id") == "U_BOB"
            for e in section["elements"]
        )
    ]
    assert len(player_sections) == 1
    elements = player_sections[0]["elements"]
    text_elements = [e["text"] for e in elements if e.get("type") == "text"]
    assert text_elements == ["- ", " (needs 10m — ", note, ")"]
    assert note not in _mrkdwn_section_texts(blocks)
    assert json.loads(json.dumps(blocks)) == blocks


@pytest.mark.parametrize("note", PLAIN_ALL_NOTES)
@pytest.mark.parametrize("signup_id", [0, 1, 2])
def test_agent_note_is_verbatim_rich_text_in_eta_ping(note, signup_id):
    signup = _signup(
        "U_LATE",
        signup_id,
        eta_at=NOW,
        eta_note=note,
        eta_note_plain=True,
    )
    blocks = render_eta_ping_blocks(signup)
    assert len(blocks) == 1 and blocks[0]["type"] == "rich_text"
    elements = blocks[0]["elements"][0]["elements"]
    assert {"type": "user", "user_id": "U_LATE"} in elements
    text_elements = [e["text"] for e in elements if e.get("type") == "text"]
    assert text_elements.count(note) == 1
    assert ' ("' in text_elements
    assert '")' in text_elements
    # The template's leading shortcode is an emoji element, not literal text.
    emoji_names = [e["name"] for e in elements if e.get("type") == "emoji"]
    assert emoji_names in (["hourglass"], ["alarm_clock"], ["eyes"])
    user_index = elements.index({"type": "user", "user_id": "U_LATE"})
    before_user = elements[:user_index]
    assert any(e.get("type") == "emoji" for e in before_user)
    assert all(not e["text"].strip().startswith(":") for e in before_user if e.get("type") == "text")
    assert len(json.dumps(blocks)) <= 50000
    for text in text_elements:
        assert len(text) <= 3000

    escaped = html.escape(note, quote=False)
    fallback = render_eta_ping_message(signup)
    assert f'"{escaped}"' in fallback
    if escaped != note:
        assert f'"{note}"' not in fallback
    assert "<@U_LATE>" in fallback


def test_slack_form_note_renders_byte_for_byte_as_before():
    note = "see <@U123> *b* _i_ :tada: http://x &amp; `c`"
    eta = NOW + datetime.timedelta(minutes=10)
    signup = _signup(
        "U_BOB", 1, eta_at=eta, eta_note=note, eta_note_plain=False
    )
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=20)), signups=[signup]
    )
    blocks = render_queue_blocks(snap, NOW)
    assert len(blocks) == 4
    assert blocks[2] == {
        "type": "section",
        "text": {
            "type": "mrkdwn",
            "text": (
                ":busts_in_silhouette: *Players*\n"
                f"- <@U_BOB> _(needs 10m — {note})_"
            ),
        },
    }

    ping_signup = _signup(
        "U_LATE", 1, eta_at=NOW, eta_note=note, eta_note_plain=False
    )
    assert render_eta_ping_message(ping_signup) == (
        ":alarm_clock: <@U_LATE> said they just needed a minute. "
        f'That minute has arrived — any day now. ("{note}")'
    )


def test_mixed_agent_and_slack_form_notes_keep_roster_order():
    eta = NOW + datetime.timedelta(minutes=10)
    agent_one = "<@U123> *bold*"
    slack_note = "<@U456> slack *note*"
    agent_two = ":tada: second _note_"
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=20)),
        signups=[
            _signup("U_AGENT1", 1, eta_at=eta, eta_note=agent_one, eta_note_plain=True),
            _signup("U_SLACK", 2, eta_at=eta, eta_note=slack_note),
            _signup("U_AGENT2", 3, eta_at=eta, eta_note=agent_two, eta_note_plain=True),
        ],
    )
    blocks = render_queue_blocks(snap, NOW)
    roster = blocks[2:-1]
    assert [b["type"] for b in roster] == ["rich_text", "section", "rich_text"]

    first_rich_elements = [
        e for sec in roster[0]["elements"] for e in sec["elements"]
    ]
    assert {"type": "user", "user_id": "U_AGENT1"} in first_rich_elements
    assert agent_one in [
        e["text"] for e in first_rich_elements if e.get("type") == "text"
    ]

    slack_text = roster[1]["text"]["text"]
    assert slack_text == f"- <@U_SLACK> _(needs 10m — {slack_note})_"

    third_rich_elements = [
        e for sec in roster[2]["elements"] for e in sec["elements"]
    ]
    assert {"type": "user", "user_id": "U_AGENT2"} in third_rich_elements
    assert agent_two in [
        e["text"] for e in third_rich_elements if e.get("type") == "text"
    ]
    assert agent_one not in slack_text
    assert agent_two not in slack_text


def test_agent_note_roster_blocks_stay_within_slack_limits():
    eta = NOW + datetime.timedelta(minutes=10)
    signups = [
        _signup(
            f"U_{i:03d}",
            i + 1,
            eta_at=eta,
            eta_note=PLAIN_LONG_NOTES[i % len(PLAIN_LONG_NOTES)],
            eta_note_plain=True,
        )
        for i in range(90)
    ]
    snap = PingQueueSnapshot(
        queue=_queue(NOW + datetime.timedelta(minutes=20)), signups=signups
    )
    blocks = render_queue_blocks(snap, NOW)
    assert len(blocks) <= 50
    assert len(json.dumps(blocks)) <= 50000
    for block in blocks:
        if block["type"] == "section":
            assert len(block["text"]["text"]) <= 3000
        if block["type"] == "rich_text":
            total = 0
            for section in block["elements"]:
                for element in section["elements"]:
                    if element.get("type") == "text":
                        assert len(element["text"]) <= 3000
                        total += len(element["text"])
            assert total <= 10000
    rendered = json.dumps(blocks)
    for i in range(90):
        note = PLAIN_LONG_NOTES[i % len(PLAIN_LONG_NOTES)]
        assert json.dumps(note)[1:-1] in rendered

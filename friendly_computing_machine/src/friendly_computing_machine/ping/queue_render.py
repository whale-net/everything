"""Block Kit builders for ping queue messages."""

import datetime
import html

PING_QUEUE_JOIN_ACTION = "ping_queue_join"
PING_QUEUE_JOIN_OPTION_ACTION = "ping_queue_join_option"
PING_QUEUE_LEAVE_ACTION = "ping_queue_leave"
PING_QUEUE_CLOSE_ACTION = "ping_queue_close"
PING_QUEUE_REPING_ACTION = "ping_queue_reping"
PING_QUEUE_DECLINE_ACTION = "ping_queue_decline"
PING_QUEUE_LATE_INTEREST_ACTION = "ping_queue_late_interest"

_ETA_PING_TEMPLATES = (
    ":hourglass: {mention} your time is up. Well? We're all still waiting.{note_clause}",
    ":alarm_clock: {mention} said they just needed a minute. That minute has arrived — any day now.{note_clause}",
    ":eyes: {mention} clock's out. Hope that was worth making everyone wait.{note_clause}",
)


def _plain(text):
    return {"type": "plain_text", "text": text}


def _button(action_id, label, value, style=None):
    btn = {
        "type": "button",
        "action_id": action_id,
        "text": _plain(label),
        "value": str(value),
    }
    if style is not None:
        btn["style"] = style
    return btn


def _as_aware(when):
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _queue_and_signups(snapshot):
    queue = getattr(snapshot, "queue", snapshot)
    signups = getattr(snapshot, "signups", []) or []
    active = [s for s in signups if getattr(s, "withdrawn_at", None) is None]
    return queue, active


def _tagged_names(snapshot):
    groups = getattr(snapshot, "tagged_groups", None) or []
    names = [g.name for g in groups if getattr(g, "name", None)]
    if names:
        return names
    tags = getattr(snapshot, "tags", None) or []
    return [str(t.ping_group_id) for t in tags]


def _mention_ids(snapshot, reached):
    mentions = getattr(snapshot, "mentions", None)
    if mentions is None:
        reached_rows = getattr(snapshot, "reached_mentions", None) or []
        unreached_rows = getattr(snapshot, "unreached_mentions", None) or []
        rows = reached_rows if reached else unreached_rows
        return [m.slack_user_id for m in rows]
    return [m.slack_user_id for m in mentions if bool(m.reached) is reached]


def _mention_text(user_id):
    return f"<@{user_id}>"


def _is_full(queue):
    return queue.closed_at is not None and getattr(queue, "close_reason", None) == "full"


def minutes_left(queue, now):
    seconds = (_as_aware(queue.close_at) - _as_aware(now)).total_seconds()
    return max(0, int(seconds / 60 + 0.5))


def _status_text(queue, now):
    if _is_full(queue):
        return ":white_check_mark: *Full — queue closed*"
    if queue.closed_at is not None:
        return ":lock: *Queue Closed*"
    mins = minutes_left(queue, now)
    unit = "minute" if mins == 1 else "minutes"
    return f":hourglass_flowing_sand: *{mins} {unit} remaining*"


def _spots_text(queue, count):
    capacity = getattr(queue, "capacity", None)
    if capacity is not None:
        open_spots = max(0, capacity - count)
        suffix = f"({open_spots} open)" if open_spots > 0 else "(full)"
        return f":ticket: *Spots:* `{count} / {capacity}` {suffix}"
    return f":busts_in_silhouette: *Players:* `{count} joined`"


def render_plain_note(text):
    """A rich_text text element that Slack shows literally, without parsing it."""
    return {"type": "text", "text": text}


def _has_plain_note(signup):
    return bool(
        getattr(signup, "eta_note_plain", False) and getattr(signup, "eta_note", None)
    )


def _signup_eta_label(signup, now):
    eta_at = getattr(signup, "eta_at", None)
    if eta_at is None:
        return None
    if getattr(signup, "eta_pinged_at", None) is not None:
        return "pinged"
    if now is None:
        return "delayed"
    seconds = (_as_aware(eta_at) - _as_aware(now)).total_seconds()
    mins = max(0, int(seconds / 60 + 0.5))
    if mins == 0:
        return "ready now"
    return f"needs {mins}m"


def _signup_eta_suffix(signup, now):
    label = _signup_eta_label(signup, now)
    if label is None:
        return ""
    note = getattr(signup, "eta_note", None)
    note_part = f" — {note}" if note else ""
    return f" _({label}{note_part})_"


def _signup_eta_plain_elements(signup, now):
    label = _signup_eta_label(signup, now)
    if label is None:
        return []
    italic = {"italic": True}
    note = getattr(signup, "eta_note", None)
    if not note:
        return [{"type": "text", "text": f" ({label})", "style": italic}]
    note_element = render_plain_note(note)
    note_element["style"] = italic
    return [
        {"type": "text", "text": f" ({label} — ", "style": italic},
        note_element,
        {"type": "text", "text": ")", "style": italic},
    ]


def _player_roster_text(signups, now=None):
    if not signups:
        return ":busts_in_silhouette: *Players*\n_No one has joined yet — be the first!_"
    bullets = "\n".join(
        f"- {_mention_text(s.slack_user_id)}{_signup_eta_suffix(s, now)}"
        for s in signups
    )
    return f":busts_in_silhouette: *Players*\n{bullets}"


def _rich_roster_blocks(signups, now, with_header):
    sections = []
    if with_header:
        sections.append(
            {
                "type": "rich_text_section",
                "elements": [
                    {"type": "emoji", "name": "busts_in_silhouette"},
                    {"type": "text", "text": " "},
                    {"type": "text", "text": "Players", "style": {"bold": True}},
                ],
            }
        )
    for signup in signups:
        elements = [
            {"type": "text", "text": "- "},
            {"type": "user", "user_id": signup.slack_user_id},
        ]
        elements.extend(_signup_eta_plain_elements(signup, now))
        sections.append({"type": "rich_text_section", "elements": elements})
    # Keep each rich_text block well under Slack's per-block section limit.
    return [
        {"type": "rich_text", "elements": sections[start : start + 40]}
        for start in range(0, len(sections), 40)
    ]


def _roster_blocks(signups, now):
    if not signups or not any(_has_plain_note(s) for s in signups):
        return [
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": _player_roster_text(signups, now)},
            }
        ]
    blocks = []
    first_block = True
    index = 0
    while index < len(signups):
        plain = _has_plain_note(signups[index])
        end = index + 1
        while end < len(signups) and _has_plain_note(signups[end]) == plain:
            end += 1
        run = signups[index:end]
        if plain:
            blocks.extend(_rich_roster_blocks(run, now, with_header=first_block))
        else:
            lines = []
            if first_block:
                lines.append(":busts_in_silhouette: *Players*")
            lines.extend(
                f"- {_mention_text(s.slack_user_id)}{_signup_eta_suffix(s, now)}"
                for s in run
            )
            blocks.append(
                {
                    "type": "section",
                    "text": {"type": "mrkdwn", "text": "\n".join(lines)},
                }
            )
        first_block = False
        index = end
    return blocks


def _decline_text(declines):
    bullets = "\n".join(f"- {_mention_text(d.slack_user_id)}" for d in declines)
    return f":no_entry_sign: *Can't make it:*\n{bullets}"


def _late_interest_text(late_interests):
    bullets = "\n".join(f"- {_mention_text(m.slack_user_id)}" for m in late_interests)
    return f":wave: *Late interest (non-blocking):*\n{bullets}"


def _action_elements(queue, signups, now):
    elements = []
    if queue.closed_at is None:
        elements.append(_button(PING_QUEUE_JOIN_ACTION, "Join queue", queue.id, style="primary"))
        elements.append(_button(PING_QUEUE_JOIN_OPTION_ACTION, "Join with option", queue.id))
        elements.append(_button(PING_QUEUE_DECLINE_ACTION, "Can't make it", queue.id))
        elements.append(_button(PING_QUEUE_LEAVE_ACTION, "Leave queue", queue.id))
        elements.append(_button(PING_QUEUE_CLOSE_ACTION, "Close queue", queue.id))
        return elements

    if _is_full(queue) and _as_aware(now) < _as_aware(queue.close_at):
        elements.append(_button(PING_QUEUE_LEAVE_ACTION, "Leave queue", queue.id))

    repinged_at = getattr(queue, "repinged_at", None)
    if repinged_at is None and signups:
        elements.append(_button(PING_QUEUE_REPING_ACTION, "Re-ping players", queue.id))
    elements.append(
        _button(PING_QUEUE_LATE_INTEREST_ACTION, "Late reply, interested", queue.id)
    )
    return elements


def render_queue_text(snapshot, now):
    queue, signups = _queue_and_signups(snapshot)
    if queue.title:
        header = f":video_game: {queue.title}"
    else:
        header = ":speech_balloon: Queue"

    parts = [header, _status_text(queue, now).replace("*", "")]
    capacity = getattr(queue, "capacity", None)
    if capacity is not None:
        parts.append(f":ticket: {len(signups)} / {capacity} spots")
    else:
        parts.append(f":busts_in_silhouette: {len(signups)} joined")

    if signups:
        parts.append(" ".join(_mention_text(s.slack_user_id) for s in signups))

    declines = getattr(snapshot, "declines", None) or []
    if declines:
        parts.append(
            f":no_entry_sign: Can't make it: {' '.join(_mention_text(d.slack_user_id) for d in declines)}"
        )

    late_interests = getattr(snapshot, "late_interests", None) or []
    if late_interests:
        parts.append(
            f":wave: Late interest: {' '.join(_mention_text(m.slack_user_id) for m in late_interests)}"
        )

    reached = [_mention_text(u) for u in _mention_ids(snapshot, True)]
    if reached:
        parts.append(f":bell: {' '.join(reached)}")

    unreached = [_mention_text(u) for u in _mention_ids(snapshot, False)]
    if unreached:
        parts.append(f":warning: Not reached: {', '.join(unreached)}")

    return " — ".join(parts[:2]) + (" | " + " | ".join(parts[2:]) if len(parts) > 2 else "")


def render_queue_blocks(snapshot, now):
    queue, signups = _queue_and_signups(snapshot)
    creator = _mention_text(queue.creator_slack_user_id)
    if queue.title:
        title_line = f":video_game: *{queue.title}*"
    else:
        title_line = ":speech_balloon: *Queue*"

    blocks = [
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": (
                    f"{title_line}\n"
                    f"{creator} has started a queue.\n"
                    f"{_status_text(queue, now)}  |  {_spots_text(queue, len(signups))}"
                ),
            },
        },
        {"type": "divider"},
        *_roster_blocks(signups, now),
    ]

    declines = getattr(snapshot, "declines", None) or []
    if declines:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": _decline_text(declines)},
            }
        )

    late_interests = getattr(snapshot, "late_interests", None) or []
    if late_interests:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": _late_interest_text(late_interests)},
            }
        )

    names = _tagged_names(snapshot)
    reached = [_mention_text(u) for u in _mention_ids(snapshot, True)]
    bell_lines = []
    if names:
        bell_lines.append(f":bell: *Tagged:* {', '.join(names)}")
    if reached:
        prefix = "" if names else ":bell: "
        bell_lines.append(f"{prefix}{' '.join(reached)}")
    if bell_lines:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": "\n".join(bell_lines)},
            }
        )

    unreached = [_mention_text(u) for u in _mention_ids(snapshot, False)]
    if unreached:
        blocks.append(
            {
                "type": "section",
                "text": {
                    "type": "mrkdwn",
                    "text": f":warning: *Not in channel:* {', '.join(unreached)}",
                },
            }
        )

    if getattr(queue, "repinged_at", None) is not None:
        blocks.append(
            {
                "type": "context",
                "elements": [
                    {"type": "mrkdwn", "text": ":mega: Players were re-pinged"}
                ],
            }
        )

    elements = _action_elements(queue, signups, now)
    if elements:
        blocks.append({"type": "actions", "elements": elements})

    return blocks


def render_full_thread_message(snapshot) -> str:
    queue, signups = _queue_and_signups(snapshot)
    creator = _mention_text(queue.creator_slack_user_id)
    capacity = getattr(queue, "capacity", None)
    spot_count = capacity if capacity is not None else len(signups)
    return f":tada: Queue is full! {creator} — all {spot_count} spots are claimed."


def render_reping_message(snapshot) -> str:
    _, signups = _queue_and_signups(snapshot)
    mentions = " ".join(_mention_text(s.slack_user_id) for s in signups)
    if not mentions:
        return ":loudspeaker: *Roll call!* No accepted players to ping."
    return f":loudspeaker: *Roll call!* Still waiting on: {mentions}"


def render_eta_ping_message(signup, queue=None) -> str:
    mention = _mention_text(signup.slack_user_id)
    note = getattr(signup, "eta_note", None)
    if note and getattr(signup, "eta_note_plain", False):
        note = html.escape(note, quote=False)
    note_clause = f' ("{note}")' if note else ""
    template = _ETA_PING_TEMPLATES[(getattr(signup, "id", 0) or 0) % len(_ETA_PING_TEMPLATES)]
    return template.format(mention=mention, note_clause=note_clause)


def render_eta_ping_blocks(signup, queue=None):
    """Rich-text blocks for an agent-note reminder; the user mention still notifies."""
    template = _ETA_PING_TEMPLATES[
        (getattr(signup, "id", 0) or 0) % len(_ETA_PING_TEMPLATES)
    ]
    before, rest = template.split("{mention}", 1)
    after, _ = rest.split("{note_clause}", 1)
    elements = []
    if before.startswith(":"):
        end = before.find(":", 1)
        if end > 1:
            elements.append({"type": "emoji", "name": before[1:end]})
            before = before[end + 1 :]
    if before:
        elements.append({"type": "text", "text": before})
    elements.append({"type": "user", "user_id": signup.slack_user_id})
    if after:
        elements.append({"type": "text", "text": after})
    note = getattr(signup, "eta_note", None)
    if note:
        elements.append({"type": "text", "text": ' ("'})
        elements.append(render_plain_note(note))
        elements.append({"type": "text", "text": '")'})
    return [
        {
            "type": "rich_text",
            "elements": [{"type": "rich_text_section", "elements": elements}],
        }
    ]

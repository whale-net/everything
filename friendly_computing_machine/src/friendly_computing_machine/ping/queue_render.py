"""Block Kit builders for ping queue messages."""

import datetime

PING_QUEUE_JOIN_ACTION = "ping_queue_join"
PING_QUEUE_LEAVE_ACTION = "ping_queue_leave"
PING_QUEUE_CLOSE_ACTION = "ping_queue_close"
PING_QUEUE_REPING_ACTION = "ping_queue_reping"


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


def _player_roster_text(signups):
    if not signups:
        return ":busts_in_silhouette: *Players*\n_No one has joined yet — be the first!_"
    bullets = "\n".join(f"- {_mention_text(s.slack_user_id)}" for s in signups)
    return f":busts_in_silhouette: *Players*\n{bullets}"


def _action_elements(queue, signups, now):
    elements = []
    if queue.closed_at is None:
        elements.append(_button(PING_QUEUE_JOIN_ACTION, "Join queue", queue.id, style="primary"))
        elements.append(_button(PING_QUEUE_LEAVE_ACTION, "Leave queue", queue.id))
        elements.append(_button(PING_QUEUE_CLOSE_ACTION, "Close queue", queue.id))
        return elements

    if _is_full(queue) and _as_aware(now) < _as_aware(queue.close_at):
        elements.append(_button(PING_QUEUE_LEAVE_ACTION, "Leave queue", queue.id))

    repinged_at = getattr(queue, "repinged_at", None)
    if repinged_at is None and signups:
        elements.append(_button(PING_QUEUE_REPING_ACTION, "Re-ping players", queue.id))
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
        {
            "type": "section",
            "text": {"type": "mrkdwn", "text": _player_roster_text(signups)},
        },
    ]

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

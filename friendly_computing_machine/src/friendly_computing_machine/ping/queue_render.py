"""Block Kit builders for ping queue messages."""

import datetime

PING_QUEUE_JOIN_ACTION = "ping_queue_join"
PING_QUEUE_CLOSE_ACTION = "ping_queue_close"


def _plain(text):
    return {"type": "plain_text", "text": text}


def _as_aware(when):
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _queue_and_count(snapshot):
    queue = getattr(snapshot, "queue", snapshot)
    signups = getattr(snapshot, "signups", []) or []
    return queue, len(signups)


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


def minutes_left(queue, now):
    seconds = (_as_aware(queue.close_at) - _as_aware(now)).total_seconds()
    return max(0, int(seconds / 60 + 0.5))


def _joined_text(count):
    if count == 1:
        return "1 person joined"
    return f"{count} people joined"


def render_queue_text(snapshot, now):
    queue, count = _queue_and_count(snapshot)
    title = queue.title or "Queue"
    if queue.closed_at is not None:
        text = f"{title} - Closed"
    else:
        text = f"{title} - {minutes_left(queue, now)} minutes left - {_joined_text(count)}"
    names = _tagged_names(snapshot)
    if names:
        text += f" - Tagged: {', '.join(names)}"
    reached = [_mention_text(u) for u in _mention_ids(snapshot, True)]
    if reached:
        text += " " + " ".join(reached)
    unreached = [_mention_text(u) for u in _mention_ids(snapshot, False)]
    if unreached:
        text += f" - Not reached: {', '.join(unreached)}"
    return text


def render_queue_blocks(snapshot, now):
    queue, count = _queue_and_count(snapshot)
    title = queue.title or "Queue"
    if queue.closed_at is not None:
        header = f"*{title}* - Closed - {_joined_text(count)}"
    else:
        mins = minutes_left(queue, now)
        unit = "minute" if mins == 1 else "minutes"
        header = f"*{title}* - {mins} {unit} left - {_joined_text(count)}"
    blocks = [
        {
            "type": "section",
            "text": {"type": "mrkdwn", "text": header},
        }
    ]
    names = _tagged_names(snapshot)
    if names:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": f"Tagged groups: {', '.join(names)}"},
            }
        )
    reached = [_mention_text(u) for u in _mention_ids(snapshot, True)]
    if reached:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": " ".join(reached)},
            }
        )
    unreached = [_mention_text(u) for u in _mention_ids(snapshot, False)]
    if unreached:
        blocks.append(
            {
                "type": "section",
                "text": {
                    "type": "mrkdwn",
                    "text": f"Not reached: {', '.join(unreached)}",
                },
            }
        )
    if queue.closed_at is None:
        blocks.append(
            {
                "type": "actions",
                "elements": [
                    {
                        "type": "button",
                        "action_id": PING_QUEUE_JOIN_ACTION,
                        "text": _plain("Join queue"),
                        "value": str(queue.id),
                    },
                    {
                        "type": "button",
                        "action_id": PING_QUEUE_CLOSE_ACTION,
                        "text": _plain("Close queue"),
                        "value": str(queue.id),
                    },
                ],
            }
        )
    return blocks

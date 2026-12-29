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
        return f"{title} - Closed"
    return f"{title} - {minutes_left(queue, now)} minutes left - {_joined_text(count)}"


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

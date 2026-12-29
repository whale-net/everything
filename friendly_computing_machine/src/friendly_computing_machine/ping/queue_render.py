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


def _queue_and_signups(snapshot):
    queue = getattr(snapshot, "queue", snapshot)
    signups = getattr(snapshot, "signups", []) or []
    return queue, signups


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


def _player_lines(signups):
    return ["Players:"] + [f"- {_mention_text(s.slack_user_id)}" for s in signups]


def _layout_lines(snapshot, now):
    queue, signups = _queue_and_signups(snapshot)
    creator = _mention_text(queue.creator_slack_user_id)
    if queue.title:
        lines = [f"{creator} has started a queue: {queue.title}"]
    else:
        lines = [f"{creator} has started a queue."]
    if queue.closed_at is not None:
        lines.append("Closed")
    else:
        lines.append(f"{minutes_left(queue, now)} minutes remain")
    return lines + _player_lines(signups)


def render_queue_text(snapshot, now):
    lines = _layout_lines(snapshot, now)
    names = _tagged_names(snapshot)
    if names:
        lines.append(f"Tagged: {', '.join(names)}")
    reached = [_mention_text(u) for u in _mention_ids(snapshot, True)]
    if reached:
        lines.append(" ".join(reached))
    unreached = [_mention_text(u) for u in _mention_ids(snapshot, False)]
    if unreached:
        lines.append(f"Not reached: {', '.join(unreached)}")
    return "\n".join(lines)


def render_queue_blocks(snapshot, now):
    queue, _ = _queue_and_signups(snapshot)
    blocks = [
        {
            "type": "section",
            "text": {"type": "mrkdwn", "text": "\n".join(_layout_lines(snapshot, now))},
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

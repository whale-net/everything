"""Block Kit builders for ping queue messages (scaffold)."""

PING_QUEUE_JOIN_ACTION = "ping_queue_join"
PING_QUEUE_CLOSE_ACTION = "ping_queue_close"


def render_queue_blocks(snapshot, now) -> list[dict]:
    raise NotImplementedError


def render_queue_text(snapshot, now) -> str:
    raise NotImplementedError

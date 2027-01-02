"""Fake Slack client for queue message edit tests.

Stands in for a Slack WebClient that answers chat.update. Tests script each
call as accepted, refused, 429 with Retry-After, or timeout, and read back
what each queue message currently shows.
"""

import dataclasses
from typing import Any, Literal

EditBehavior = Literal["accept", "refuse", "rate_limit", "timeout"]


@dataclasses.dataclass(frozen=True)
class SlackEditCall:
    channel: str
    ts: str
    text: str | None
    blocks: list[dict[str, Any]] | None


class FakeSlackEdits:
    """Slack client double for ordered queue message edits."""

    def __init__(self, token: str = "xoxb-fake-edit") -> None:
        self.token = token
        self.calls: list[SlackEditCall] = []

    def script(
        self,
        behavior: EditBehavior,
        *,
        retry_after: int | None = None,
        times: int = 1,
    ) -> None:
        """Queue `times` chat.update results; accepted is the default."""
        raise NotImplementedError(
            "FakeSlackEdits.script: implemented in the Implementation lane"
        )

    def chat_update(self, **kwargs: Any) -> dict[str, Any]:
        raise NotImplementedError(
            "FakeSlackEdits.chat_update: implemented in the Implementation lane"
        )

    def message_text(self, channel: str, ts: str) -> str | None:
        """Text the message currently shows, or None when never accepted."""
        raise NotImplementedError(
            "FakeSlackEdits.message_text: implemented in the Implementation lane"
        )

    def message_blocks(self, channel: str, ts: str) -> list[dict[str, Any]] | None:
        """Blocks the message currently shows, or None when never accepted."""
        raise NotImplementedError(
            "FakeSlackEdits.message_blocks: implemented in the Implementation lane"
        )

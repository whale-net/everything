"""Fake Slack client for queue message edit tests.

Stands in for a Slack WebClient that answers chat.update. Tests script each
call as accepted, refused, 429 with Retry-After, or timeout, and read back
what each queue message currently shows.
"""

import dataclasses
from collections import deque
from typing import Any, Literal

from slack_sdk.errors import SlackApiError

EditBehavior = Literal["accept", "refuse", "rate_limit", "timeout"]

DEFAULT_RETRY_AFTER = 60


@dataclasses.dataclass(frozen=True)
class SlackEditCall:
    channel: str
    ts: str
    text: str | None
    blocks: list[dict[str, Any]] | None


class _FakeSlackResponse:
    """Just enough of slack_sdk's SlackResponse for SlackApiError."""

    def __init__(
        self,
        status_code: int,
        data: dict[str, Any],
        headers: dict[str, str] | None = None,
    ) -> None:
        self.status_code = status_code
        self.data = data
        self.headers = headers or {}

    def get(self, key: str, default: Any = None) -> Any:
        return self.data.get(key, default)

    def __getitem__(self, key: str) -> Any:
        return self.data.get(key)

    def __str__(self) -> str:
        return str(self.data)


def _api_error(message: str, response: _FakeSlackResponse) -> SlackApiError:
    return SlackApiError(message=message, response=response)


class FakeSlackEdits:
    """Slack client double for ordered queue message edits."""

    def __init__(self, token: str = "xoxb-fake-edit") -> None:
        self.token = token
        self.calls: list[SlackEditCall] = []
        self._script: deque[tuple[EditBehavior, int | None]] = deque()
        self._shown: dict[tuple[str, str], tuple[str | None, list[dict[str, Any]] | None]] = {}

    def script(
        self,
        behavior: EditBehavior,
        *,
        retry_after: int | None = None,
        times: int = 1,
    ) -> None:
        """Queue `times` chat.update results; accepted is the default."""
        for _ in range(times):
            self._script.append((behavior, retry_after))

    def chat_update(self, **kwargs: Any) -> dict[str, Any]:
        channel = kwargs["channel"]
        ts = kwargs["ts"]
        text = kwargs.get("text")
        blocks = kwargs.get("blocks")
        self.calls.append(
            SlackEditCall(channel=channel, ts=ts, text=text, blocks=blocks)
        )
        behavior, retry_after = (
            self._script.popleft() if self._script else ("accept", None)
        )
        if behavior == "accept":
            self._shown[(channel, ts)] = (text, blocks)
            return _FakeSlackResponse(
                200, {"ok": True, "channel": channel, "ts": ts, "text": text}
            )
        if behavior == "refuse":
            raise _api_error(
                "The request to the Slack API failed.",
                _FakeSlackResponse(
                    200, {"ok": False, "error": "cant_update_message"}
                ),
            )
        if behavior == "rate_limit":
            seconds = DEFAULT_RETRY_AFTER if retry_after is None else int(retry_after)
            value = str(seconds)
            raise _api_error(
                "The request to the Slack API failed.",
                _FakeSlackResponse(
                    429,
                    {"ok": False, "error": "ratelimited"},
                    headers={"Retry-After": value, "retry-after": value},
                ),
            )
        if behavior == "timeout":
            raise TimeoutError("chat.update timed out")
        raise ValueError(f"unknown scripted behavior {behavior!r}")

    def message_text(self, channel: str, ts: str) -> str | None:
        """Text the message currently shows, or None when never accepted."""
        shown = self._shown.get((channel, ts))
        return None if shown is None else shown[0]

    def message_blocks(self, channel: str, ts: str) -> list[dict[str, Any]] | None:
        """Blocks the message currently shows, or None when never accepted."""
        shown = self._shown.get((channel, ts))
        return None if shown is None else shown[1]

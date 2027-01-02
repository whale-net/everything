"""Opaque references to ping queues.

A reference names a queue and optionally one Slack user. It grants nothing:
every use is checked again by queue_access. Unreadable text parses to None.
"""

import base64
import hashlib
import re
from dataclasses import dataclass

_PREFIX = "qr1"
_CHECK_LEN = 6
_SEPARATOR = "|"
_REFERENCE_RE = re.compile(r"qr1-([a-z2-7]+)-([0-9a-f]{6})")
_SLACK_ID_RE = re.compile(r"[A-Za-z0-9]+")


@dataclass(frozen=True)
class QueueReference:
    queue_id: int
    slack_team_id: str | None = None
    slack_user_id: str | None = None


def _checksum(body: str) -> str:
    return hashlib.sha256(f"{_PREFIX}-{body}".encode()).hexdigest()[:_CHECK_LEN]


def make_queue_reference(
    queue_id: int,
    slack_team_id: str | None = None,
    slack_user_id: str | None = None,
) -> str:
    """Return the reference text for a queue, optionally naming one Slack user."""
    if isinstance(queue_id, bool) or not isinstance(queue_id, int) or queue_id < 1:
        raise ValueError(f"queue id must be a positive integer, not {queue_id!r}")
    if (slack_team_id is None) != (slack_user_id is None):
        raise ValueError("a Slack user reference needs both workspace and user id")
    for value in (slack_team_id, slack_user_id):
        if value is not None and not _SLACK_ID_RE.fullmatch(value):
            raise ValueError(f"not a Slack id: {value!r}")
    payload = _SEPARATOR.join([str(queue_id), slack_team_id or "", slack_user_id or ""])
    body = base64.b32encode(payload.encode()).decode().rstrip("=").lower()
    return f"{_PREFIX}-{body}-{_checksum(body)}"


def parse_queue_reference(text: str) -> QueueReference | None:
    """Return the named queue and user, or None if the text is not a valid reference."""
    if not isinstance(text, str):
        return None
    match = _REFERENCE_RE.fullmatch(text.strip().lower())
    if match is None:
        return None
    body, check = match.groups()
    if _checksum(body) != check:
        return None
    try:
        payload = base64.b32decode(body.upper() + "=" * (-len(body) % 8)).decode()
    except (ValueError, UnicodeDecodeError):
        return None
    parts = payload.split(_SEPARATOR)
    if len(parts) != 3:
        return None
    queue_text, team, user = parts
    if not queue_text.isdecimal() or str(int(queue_text)) != queue_text or int(queue_text) < 1:
        return None
    queue_id = int(queue_text)
    if not team and not user:
        return QueueReference(queue_id)
    if not team or not user:
        return None
    if not _SLACK_ID_RE.fullmatch(team) or not _SLACK_ID_RE.fullmatch(user):
        return None
    return QueueReference(queue_id, team, user)

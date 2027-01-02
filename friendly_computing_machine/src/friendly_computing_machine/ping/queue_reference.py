"""Opaque references to ping queues.

A reference names a queue and optionally one Slack user. It grants nothing:
every use is checked again by queue_access. Unreadable text parses to None.
"""

from dataclasses import dataclass


@dataclass(frozen=True)
class QueueReference:
    queue_id: int
    slack_team_id: str | None = None
    slack_user_id: str | None = None


def make_queue_reference(
    queue_id: int,
    slack_team_id: str | None = None,
    slack_user_id: str | None = None,
) -> str:
    """Return the reference text for a queue, optionally naming one Slack user."""
    raise NotImplementedError


def parse_queue_reference(text: str) -> QueueReference | None:
    """Return the named queue and user, or None if the text is not a valid reference."""
    raise NotImplementedError

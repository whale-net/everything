"""Agent join and decline for a queue: one transaction per call.

Database layer only: no tool, no Slack call. Every change calls
bump_redraw_version in the same transaction. A refusal stores nothing in
queue_tool_call so a repeat is judged afresh; a committed row there is the
record of one successful call, keyed by (tool, person, idempotency key).
"""

import datetime
from dataclasses import dataclass
from enum import Enum
from typing import Protocol

JOIN_TOOL = "join_queue"
DECLINE_TOOL = "decline_queue"


class AnswerCode(str, Enum):
    """Fixed cause for an agent answer result."""

    OK = "ok"
    QUEUE_FULL = "queue_full"
    QUEUE_CLOSED = "queue_closed"
    OPENER_TAKES_NO_PLACE = "opener_takes_no_place"
    ALREADY_JOINED = "already_joined"
    ALREADY_DECLINED = "already_declined"
    TOO_LATE_TO_LEAVE = "too_late_to_leave"
    KEY_REUSED = "key_reused"
    UNCONFIRMED = "unconfirmed"


class ActingPerson(Protocol):
    """The acting person's verified Keycloak identity."""

    keycloak_iss: str
    keycloak_sub: str


class SlackUserTarget(Protocol):
    """The Slack user the answer is recorded for."""

    slack_team_id: str
    slack_user_id: str


@dataclass(frozen=True)
class AnswerResult:
    """Outcome of an agent join or decline, read from the record after the change.

    Success fields are None/False for refusals. places_left is None when the
    queue has no limit on places. queue_closed_as_full tells a too_late_to_leave
    refusal whether the queue is open or closed as full.
    """

    code: AnswerCode
    queue_title: str | None = None
    slack_team_id: str | None = None
    slack_user_id: str | None = None
    answer: str | None = None
    eta_at: datetime.datetime | None = None
    eta_note: str | None = None
    places_left: int | None = None
    gave_up_place: bool = False
    queue_filled: bool = False
    queue_reopened: bool = False
    queue_closed_as_full: bool = False


def agent_join(
    person: ActingPerson,
    slack_user: SlackUserTarget,
    queue_id: int,
    minutes: int | None,
    note: str | None,
    key: str,
    inputs_hash: str,
    deadline: float,
) -> AnswerResult:
    """Join or update a place as if the person pressed the queue button."""
    raise NotImplementedError("agent_join: implemented in the Implementation lane")


def agent_decline(
    person: ActingPerson,
    slack_user: SlackUserTarget,
    queue_id: int,
    key: str,
    inputs_hash: str,
    deadline: float,
) -> AnswerResult:
    """Give up any held place and record Can't make it, or neither."""
    raise NotImplementedError("agent_decline: implemented in the Implementation lane")

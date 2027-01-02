"""Agent join and decline for a queue: request bodies, outcome codes and text.

Routes are POST /internal/queue/v1/queues/join and /queues/decline, behind the
service credential and the verified acting person. The person comes only from
the verified identity headers, never from the body.
"""

import logging
from dataclasses import dataclass
from typing import Any, Callable, Optional

from pydantic import BaseModel, ConfigDict, ValidationError
from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
    INVALID_INPUT,
    QueueApiRefused,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)

logger = logging.getLogger(__name__)

# Codes that are not an AnswerCode from the DAL.
QUEUE_NOT_FOUND = "queue_not_found"
WHICH_PERSON = "which_person"


class JoinRequest(BaseModel):
    """Body for POST /queues/join: a queue reference, a key and optional arrival."""

    model_config = ConfigDict(extra="forbid")

    queue: str
    idempotency_key: str
    arrival_minutes: int | None = None
    note: str | None = None


class DeclineRequest(BaseModel):
    """Body for POST /queues/decline: a queue reference and a key."""

    model_config = ConfigDict(extra="forbid")

    queue: str
    idempotency_key: str


@dataclass(frozen=True)
class WhichPersonChoice:
    """One of the person's Slack users who may answer, as a reference and name."""

    reference: str
    display_name: str


def _validate(model: type[BaseModel], raw: Any) -> Any:
    if not isinstance(raw, dict):
        raise QueueApiRefused(400, INVALID_INPUT)
    try:
        return model.model_validate(raw)
    except ValidationError:
        raise QueueApiRefused(400, INVALID_INPUT)


def parse_join_body(raw: Any) -> JoinRequest:
    """Validate a join body; unknown extra fields are refused as invalid_input."""
    return _validate(JoinRequest, raw)


def parse_decline_body(raw: Any) -> DeclineRequest:
    """Validate a decline body; unknown extra fields are refused as invalid_input."""
    return _validate(DeclineRequest, raw)


def join_queue(
    person: ActingPerson,
    config: QueueApiConfig,
    body: JoinRequest,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
    session: Optional[Session] = None,
    now: Any = None,
) -> dict[str, Any]:
    """Answer join for the verified person. Implemented in the Implementation lane."""
    raise NotImplementedError("join_queue: implemented in the Implementation lane")


def decline_queue(
    person: ActingPerson,
    config: QueueApiConfig,
    body: DeclineRequest,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
    session: Optional[Session] = None,
    now: Any = None,
) -> dict[str, Any]:
    """Answer decline for the verified person. Implemented in the Implementation lane."""
    raise NotImplementedError("decline_queue: implemented in the Implementation lane")

"""Who may see a ping queue, and resolving a queue reference for one person.

Bolt-free: the Slack client for a workspace is passed in as client_for_team.
Every rule is checked on each call; nothing is cached between calls.
"""

import logging
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackKeycloakIdentity,
)

logger = logging.getLogger(__name__)

# the one answer for every case in which a reference does not yield a user
NOT_FOUND_TEXT = "not found, or it could not be checked just now"


@dataclass(frozen=True)
class VisibilityResult:
    # queue id -> Slack user ids (in the queue's workspace) who may see it
    visible_user_ids: dict[int, frozenset[str]] = field(default_factory=dict)
    # queue ids for which a Slack membership check failed or timed out
    slack_check_failed: frozenset[int] = frozenset()


@dataclass(frozen=True)
class SlackUserRef:
    slack_team_id: str
    slack_user_id: str


@dataclass(frozen=True)
class Resolved:
    queue_id: int
    user: SlackUserRef


@dataclass(frozen=True)
class ChooseSlackUser:
    queue_id: int
    candidates: tuple[SlackUserRef, ...]


@dataclass(frozen=True)
class NotFound:
    text: str = NOT_FOUND_TEXT


Resolution = Resolved | ChooseSlackUser | NotFound


def check_visibility(
    snapshots: Sequence[PingQueueSnapshot],
    identities: Sequence[SlackKeycloakIdentity],
    client_for_team: Callable[[str], object | None],
    deadline: float,
) -> VisibilityResult:
    """Return, per queue, the linked Slack users who may see it.

    deadline is a time.monotonic() instant; every Slack call must finish by it.
    """
    raise NotImplementedError


def resolve_reference(
    text: str,
    identities: Sequence[SlackKeycloakIdentity],
    client_for_team: Callable[[str], object | None],
    deadline: float,
) -> Resolution:
    """Resolve reference text for one person. Unknown or unreadable text is NotFound."""
    raise NotImplementedError

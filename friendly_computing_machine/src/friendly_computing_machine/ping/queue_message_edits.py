"""One shared place for ordered, rate-aware ping queue message edits.

Callers only say "redraw this queue"; this module owns ordering, Retry-After
waits, correction after an unknown result and the final redraw after closing.
The ping package must not import the bot package.
"""

import datetime
from collections.abc import Callable
from enum import StrEnum
from typing import Any

ClientForTeam = Callable[[str], Any]


class RedrawResult(StrEnum):
    UPDATED = "updated"
    PENDING = "pending"
    GAVE_UP = "gave_up"
    NOT_POSTED = "not_posted"


def redraw_queue_message(
    queue_id: int,
    client: Any,
    *,
    force: bool = False,
    wait_seconds: float = 0,
) -> RedrawResult:
    """Edit the queue's Slack message, drawing from the record after claiming the edit."""
    raise NotImplementedError(
        "redraw_queue_message: implemented in the Implementation lane"
    )


def run_due_queue_redraws(
    client_for_team: ClientForTeam,
    now: datetime.datetime,
) -> None:
    """Redraw every queue due at now; one failing queue does not stop the rest."""
    raise NotImplementedError(
        "run_due_queue_redraws: implemented in the Implementation lane"
    )

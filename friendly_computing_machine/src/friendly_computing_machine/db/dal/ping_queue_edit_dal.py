"""DAL for ordered, rate-aware ping queue message edits.

Timestamps and waits come from the database clock. No transaction or row lock
is held across a Slack call.
"""

import datetime

from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueMessageEdit,
    PingQueueMessageEditOutcome,
)


def bump_redraw_version(session: Session, queue: PingQueue) -> None:
    """Raise the queue's redraw_version by 1 and stamp redraw_requested_at in the caller's transaction."""
    raise NotImplementedError(
        "bump_redraw_version: implemented in the Implementation lane"
    )


def begin_edit(
    queue_id: int,
    session: Session | None = None,
) -> PingQueueMessageEdit | None:
    """Claim the queue's single running edit slot; None if one is already running."""
    raise NotImplementedError("begin_edit: implemented in the Implementation lane")


def finish_edit(
    edit_id: int,
    outcome: PingQueueMessageEditOutcome,
    *,
    drawn_version: int | None = None,
    session: Session | None = None,
) -> None:
    """Record a running edit's result and end it."""
    raise NotImplementedError("finish_edit: implemented in the Implementation lane")


def list_due_redraws(
    now: datetime.datetime,
    session: Session | None = None,
) -> list[PingQueue]:
    """Queues due for an edit at now, people's changes before countdown refreshes."""
    raise NotImplementedError("list_due_redraws: implemented in the Implementation lane")


def set_workspace_wait(
    slack_team_id: str,
    wait_until: datetime.datetime,
    session: Session | None = None,
) -> None:
    """Raise a workspace's edit wait to wait_until without shortening it."""
    raise NotImplementedError("set_workspace_wait: implemented in the Implementation lane")

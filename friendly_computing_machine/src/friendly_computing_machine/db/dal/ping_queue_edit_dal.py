"""DAL for ordered, rate-aware ping queue message edits.

Timestamps and waits come from the database clock. No transaction or row lock
is held across a Slack call.

Edit rows drive the automatic redraw state of a queue:
- ``running`` younger than ``RUNNING_EDIT_STALE_AFTER`` blocks other edits;
  older counts as ``unknown`` and stops blocking.
- ``unknown`` is corrected ``UNKNOWN_EDIT_CORRECTION_DELAY`` after it started.
- ``refused`` is retried ``REFUSED_EDIT_RETRY_DELAY`` after it finished; a
  closed queue stops after ``CLOSED_QUEUE_GIVE_UP_AFTER``.
- ``accepted`` means the message shows ``drawn_version``; the queue is behind
  the record while ``redraw_version`` is higher.

A refused row with ``drawn_version`` set is the tombstone of a closed queue
that was given up on for that version; automatic redraws skip it while
``redraw_version`` is unchanged.
"""

import datetime
import logging
from dataclasses import dataclass
from typing import Any

from sqlalchemy import delete, func, inspect, update
from sqlalchemy.exc import IntegrityError
from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueMessageEdit,
    PingQueueMessageEditOutcome,
    SlackEditWait,
)

logger = logging.getLogger(__name__)

RUNNING_EDIT_STALE_AFTER = datetime.timedelta(seconds=30)
UNKNOWN_EDIT_CORRECTION_DELAY = datetime.timedelta(minutes=2)
REFUSED_EDIT_RETRY_DELAY = datetime.timedelta(minutes=1)
CLOSED_QUEUE_GIVE_UP_AFTER = datetime.timedelta(hours=1)
COUNTDOWN_REFRESH_DELAY = datetime.timedelta(minutes=1)
EDIT_RETENTION = datetime.timedelta(days=1)

_RUNNING = PingQueueMessageEditOutcome.RUNNING.value
_ACCEPTED = PingQueueMessageEditOutcome.ACCEPTED.value
_REFUSED = PingQueueMessageEditOutcome.REFUSED.value
_UNKNOWN = PingQueueMessageEditOutcome.UNKNOWN.value


def _as_aware(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _db_now(session: Session) -> datetime.datetime:
    return session.execute(select(func.now())).scalar_one()


def _clock(session: Session, now: datetime.datetime | None) -> datetime.datetime:
    """Database clock, or the injected one when a caller supplies it."""
    if now is None:
        return _as_aware(_db_now(session))
    return _as_aware(now)


def _outcome_value(outcome: Any) -> str:
    if isinstance(outcome, PingQueueMessageEditOutcome):
        return outcome.value
    return str(outcome)


@dataclass(frozen=True)
class QueueEditState:
    """What an edit attempt needs to know about a queue, read at one moment."""

    queue: PingQueue
    last_edit: PingQueueMessageEdit | None
    waiting: bool
    running: bool
    up_to_date: bool
    given_up: bool


def bump_redraw_version(session: Session, queue: PingQueue) -> None:
    """Raise the queue's redraw_version by 1 and stamp redraw_requested_at in the caller's transaction."""
    session.execute(
        update(PingQueue)
        .where(PingQueue.id == queue.id)
        .values(
            redraw_version=PingQueue.redraw_version + 1,
            redraw_requested_at=func.now(),
        )
    )
    if inspect(queue).persistent:
        session.refresh(queue)


def begin_edit(
    queue_id: int,
    session: Session | None = None,
    *,
    now: datetime.datetime | None = None,
) -> PingQueueMessageEdit | None:
    """Claim the queue's single running edit slot; None if one is already running."""
    with SessionManager(session) as owned:
        now = _clock(owned, now)
        # A stuck running edit no longer blocks others and counts as unknown.
        owned.execute(
            update(PingQueueMessageEdit)
            .where(
                PingQueueMessageEdit.queue_id == queue_id,
                PingQueueMessageEdit.outcome == _RUNNING,
                PingQueueMessageEdit.started_at < now - RUNNING_EDIT_STALE_AFTER,
            )
            .values(outcome=_UNKNOWN, finished_at=now)
        )
        edit = PingQueueMessageEdit(
            queue_id=queue_id, started_at=now, outcome=_RUNNING
        )
        owned.add(edit)
        try:
            owned.commit()
        except IntegrityError:
            owned.rollback()
            return None
        owned.refresh(edit)
        if session is None:
            owned.expunge(edit)
        return edit


def finish_edit(
    edit_id: int,
    outcome: PingQueueMessageEditOutcome,
    *,
    drawn_version: int | None = None,
    session: Session | None = None,
    now: datetime.datetime | None = None,
) -> None:
    """Record a running edit's result and end it."""
    with SessionManager(session) as owned:
        edit = owned.get(PingQueueMessageEdit, edit_id)
        if edit is None:
            logger.warning("finish_edit for unknown edit %s", edit_id)
            return
        if edit.outcome != _RUNNING:
            # Already counted as unknown by a later attempt; leave that record alone.
            logger.info(
                "finish_edit for edit %s already marked %s", edit_id, edit.outcome
            )
            return
        edit.outcome = _outcome_value(outcome)
        edit.finished_at = _clock(owned, now)
        if drawn_version is not None:
            edit.drawn_version = drawn_version
        owned.commit()


def record_gave_up(
    queue_id: int,
    session: Session | None = None,
    *,
    now: datetime.datetime | None = None,
) -> None:
    """Tombstone a queue so automatic redraws stop after giving up on it."""
    with SessionManager(session) as owned:
        queue = owned.get(PingQueue, queue_id)
        if queue is None:
            return
        now = _clock(owned, now)
        owned.add(
            PingQueueMessageEdit(
                queue_id=queue_id,
                started_at=now,
                finished_at=now,
                outcome=_REFUSED,
                drawn_version=queue.redraw_version,
            )
        )
        owned.commit()


def set_workspace_wait(
    slack_team_id: str,
    wait_until: datetime.datetime,
    session: Session | None = None,
) -> None:
    """Raise a workspace's edit wait to wait_until without shortening it."""
    with SessionManager(session) as owned:
        row = owned.get(SlackEditWait, slack_team_id)
        if row is None:
            try:
                owned.add(
                    SlackEditWait(slack_team_id=slack_team_id, wait_until=wait_until)
                )
                owned.commit()
                return
            except IntegrityError:
                owned.rollback()
                row = owned.get(SlackEditWait, slack_team_id)
        if row is not None and _as_aware(row.wait_until) < _as_aware(wait_until):
            row.wait_until = wait_until
            owned.commit()


def _latest_edit(session: Session, queue_id: int) -> PingQueueMessageEdit | None:
    return session.exec(
        select(PingQueueMessageEdit)
        .where(PingQueueMessageEdit.queue_id == queue_id)
        .order_by(PingQueueMessageEdit.id.desc())
        .limit(1)
    ).first()


def _workspace_waiting(
    session: Session, slack_team_id: str, now: datetime.datetime
) -> bool:
    row = session.get(SlackEditWait, slack_team_id)
    return row is not None and _as_aware(row.wait_until) > now


def _up_to_date(queue: PingQueue, last: PingQueueMessageEdit | None) -> bool:
    return (
        last is not None
        and last.outcome == _ACCEPTED
        and last.drawn_version == queue.redraw_version
    )


def _running_young(last: PingQueueMessageEdit | None, now: datetime.datetime) -> bool:
    return (
        last is not None
        and last.outcome == _RUNNING
        and _as_aware(last.started_at) + RUNNING_EDIT_STALE_AFTER > now
    )


def _tombstoned(queue: PingQueue, last: PingQueueMessageEdit | None) -> bool:
    """A gave-up refusal still covering the queue's current record version."""
    return (
        last is not None
        and last.outcome == _REFUSED
        and last.drawn_version is not None
        and last.drawn_version >= queue.redraw_version
    )


def _given_up(
    queue: PingQueue, last: PingQueueMessageEdit | None, now: datetime.datetime
) -> bool:
    if queue.closed_at is None or queue.redraw_requested_at is None:
        return False
    if last is None or last.outcome != _REFUSED or _tombstoned(queue, last):
        return False
    changed_at = _as_aware(queue.redraw_requested_at)
    return now > changed_at + CLOSED_QUEUE_GIVE_UP_AFTER


def get_edit_state(
    queue_id: int,
    now: datetime.datetime | None = None,
    session: Session | None = None,
) -> QueueEditState | None:
    """Read a queue's edit state; None when the queue does not exist."""
    with SessionManager(session) as owned:
        queue = owned.get(PingQueue, queue_id)
        if queue is None:
            return None
        now = _clock(owned, now)
        last = _latest_edit(owned, queue_id)
        state = QueueEditState(
            queue=queue,
            last_edit=last,
            waiting=_workspace_waiting(owned, queue.slack_team_id, now),
            running=_running_young(last, now),
            up_to_date=_up_to_date(queue, last),
            given_up=_given_up(queue, last, now),
        )
        if session is None:
            owned.expunge_all()
        return state


def _pending_unknown_due(session: Session, queue_id: int, now: datetime.datetime) -> bool:
    """An unknown edit still needs its correction redraw, even if later edits succeeded."""
    unknown = session.exec(
        select(PingQueueMessageEdit)
        .where(
            PingQueueMessageEdit.queue_id == queue_id,
            PingQueueMessageEdit.outcome.in_((_UNKNOWN, _RUNNING)),
        )
        .order_by(PingQueueMessageEdit.id.desc())
        .limit(1)
    ).first()
    if unknown is None or _running_young(unknown, now):
        return False
    due_at = _as_aware(unknown.started_at) + UNKNOWN_EDIT_CORRECTION_DELAY
    if now < due_at:
        return False
    # Any edit that started at or after due_at is the correction.
    corrected = session.exec(
        select(PingQueueMessageEdit.id)
        .where(
            PingQueueMessageEdit.queue_id == queue_id,
            PingQueueMessageEdit.started_at >= due_at,
        )
        .limit(1)
    ).first()
    return corrected is None


def _due_kind(
    queue: PingQueue, last: PingQueueMessageEdit | None, now: datetime.datetime
) -> str | None:
    """'change' (people's change or retry), 'countdown', or None when not due."""
    if last is None:
        return "change"
    if last.outcome == _RUNNING:
        started = _as_aware(last.started_at)
        if _running_young(last, now):
            return None
        # Stale running edits count as unknown; due once waited out.
        if now >= started + UNKNOWN_EDIT_CORRECTION_DELAY:
            return "change"
        return None
    if last.outcome == _UNKNOWN:
        started = _as_aware(last.started_at)
        if now >= started + UNKNOWN_EDIT_CORRECTION_DELAY:
            return "change"
        return None
    if last.outcome == _REFUSED:
        if _tombstoned(queue, last):
            return None
        finished = _as_aware(last.finished_at or last.started_at)
        if now < finished + REFUSED_EDIT_RETRY_DELAY:
            return None
        return "change"
    if last.drawn_version is None or last.drawn_version < queue.redraw_version:
        return "change"
    if queue.closed_at is None:
        finished = _as_aware(last.finished_at or last.started_at)
        if now >= finished + COUNTDOWN_REFRESH_DELAY:
            return "countdown"
    return None


def list_due_redraws(
    now: datetime.datetime,
    session: Session | None = None,
) -> list[PingQueue]:
    """Queues due for an edit at now, people's changes before countdown refreshes."""
    now = _as_aware(now)
    with SessionManager(session) as owned:
        if session is None:
            owned.execute(
                delete(PingQueueMessageEdit).where(
                    PingQueueMessageEdit.started_at < now - EDIT_RETENTION
                )
            )
            owned.commit()
        queues = list(
            owned.exec(
                select(PingQueue)
                .where(
                    PingQueue.slack_message_ts.is_not(None),
                    PingQueue.redraw_requested_at.is_not(None),
                )
                .order_by(PingQueue.id)
            ).all()
        )
        people: list[PingQueue] = []
        countdown: list[PingQueue] = []
        for queue in queues:
            if _workspace_waiting(owned, queue.slack_team_id, now):
                continue
            last = _latest_edit(owned, queue.id)
            kind = _due_kind(queue, last, now)
            if kind is None and _pending_unknown_due(owned, queue.id, now):
                kind = "change"
            if kind == "change":
                people.append(queue)
            elif kind == "countdown":
                countdown.append(queue)
        if session is None:
            owned.expunge_all()
        return people + countdown

"""Agent join and decline for a queue: one transaction per call.

Database layer only: no tool, no Slack call. Every change calls
bump_redraw_version in the same transaction. A refusal stores nothing in
queue_tool_call so a repeat is judged afresh; a committed row there is the
record of one successful call, keyed by (tool, person, idempotency key).
"""

import datetime
import logging
import time
from dataclasses import dataclass, field, replace
from enum import Enum
from typing import Protocol

from sqlalchemy import func, text
from sqlalchemy.exc import IntegrityError, SQLAlchemyError
from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    WITHDRAW_GRACE,
    JoinOutcome,
    _as_aware,
    _join_queue_locked,
    _lock_queue,
    get_queue_snapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_edit_dal import (
    bump_redraw_version,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueueDecline,
    PingQueueSignup,
    QueueToolCall,
)

logger = logging.getLogger(__name__)

JOIN_TOOL = "join_queue"
DECLINE_TOOL = "decline_queue"

_ANSWER_JOINED = "joined"
_ANSWER_DECLINED = "declined"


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
    # True when this call returned another call's stored result, not a fresh write.
    is_repeat: bool = field(default=False, compare=False)


class _DeadlinePassed(Exception):
    """The call's time budget ran out before the transaction could commit."""


def _db_now(session: Session) -> datetime.datetime:
    return _as_aware(session.exec(select(func.now())).one())


def _remaining(deadline: float) -> float:
    return deadline - time.monotonic()


def _set_deadline_timeouts(session: Session, deadline: float) -> None:
    remaining = _remaining(deadline)
    if remaining <= 0:
        raise _DeadlinePassed()
    if session.get_bind().dialect.name != "postgresql":
        return
    millis = max(1, int(remaining * 1000))
    value = f"{millis}ms"
    session.execute(
        text(
            "SELECT set_config('lock_timeout', :lock, true), "
            "set_config('statement_timeout', :statement, true), "
            "set_config('idle_in_transaction_session_timeout', :idle, true)"
        ),
        {"lock": value, "statement": value, "idle": value},
    )


def _rollback_quietly(session: Session) -> None:
    try:
        session.rollback()
    except Exception:
        logger.debug("queue answer rollback failed", exc_info=True)


def _commit_before_deadline(
    session: Session, deadline: float
) -> AnswerResult | None:
    """Commit, or return an unconfirmed result if time ran out or the result is unknown."""
    if _remaining(deadline) <= 0:
        _rollback_quietly(session)
        return AnswerResult(code=AnswerCode.UNCONFIRMED)
    try:
        session.commit()
    except Exception:
        logger.warning("queue answer commit result unknown", exc_info=True)
        _rollback_quietly(session)
        return AnswerResult(code=AnswerCode.UNCONFIRMED)
    return None


def _result_to_dict(result: AnswerResult) -> dict:
    return {
        "code": result.code.value,
        "queue_title": result.queue_title,
        "slack_team_id": result.slack_team_id,
        "slack_user_id": result.slack_user_id,
        "answer": result.answer,
        "eta_at": result.eta_at.isoformat() if result.eta_at is not None else None,
        "eta_note": result.eta_note,
        "places_left": result.places_left,
        "gave_up_place": result.gave_up_place,
        "queue_filled": result.queue_filled,
        "queue_reopened": result.queue_reopened,
        "queue_closed_as_full": result.queue_closed_as_full,
    }


def _result_from_dict(data: dict) -> AnswerResult:
    eta_raw = data.get("eta_at")
    eta_at = datetime.datetime.fromisoformat(eta_raw) if eta_raw else None
    return AnswerResult(
        code=AnswerCode(data["code"]),
        queue_title=data.get("queue_title"),
        slack_team_id=data.get("slack_team_id"),
        slack_user_id=data.get("slack_user_id"),
        answer=data.get("answer"),
        eta_at=eta_at,
        eta_note=data.get("eta_note"),
        places_left=data.get("places_left"),
        gave_up_place=bool(data.get("gave_up_place", False)),
        queue_filled=bool(data.get("queue_filled", False)),
        queue_reopened=bool(data.get("queue_reopened", False)),
        queue_closed_as_full=bool(data.get("queue_closed_as_full", False)),
    )


def _lookup_tool_call(
    session: Session, tool: str, person: ActingPerson, key: str
) -> QueueToolCall | None:
    return session.exec(
        select(QueueToolCall).where(
            QueueToolCall.tool == tool,
            QueueToolCall.keycloak_iss == person.keycloak_iss,
            QueueToolCall.keycloak_sub == person.keycloak_sub,
            QueueToolCall.idempotency_key == key,
        )
    ).first()


def _repeat_result(stored: QueueToolCall, inputs_hash: str) -> AnswerResult:
    if stored.inputs_hash == inputs_hash:
        return replace(_result_from_dict(stored.result), is_repeat=True)
    return AnswerResult(code=AnswerCode.KEY_REUSED)


def lookup_answer(
    tool: str,
    person: ActingPerson,
    key: str,
    inputs_hash: str,
    session: Session | None = None,
) -> AnswerResult | None:
    """Return the stored result or KEY_REUSED for a known key, or None."""
    with SessionManager(session) as db:
        stored = _lookup_tool_call(db, tool, person, key)
        if stored is None:
            return None
        return _repeat_result(stored, inputs_hash)


def _resolve_key_conflict(
    session: Session,
    tool: str,
    person: ActingPerson,
    key: str,
    inputs_hash: str,
    deadline: float,
) -> AnswerResult:
    """Read the committed winner after a concurrent key insert lost the race."""
    if _remaining(deadline) <= 0:
        return AnswerResult(code=AnswerCode.UNCONFIRMED)
    try:
        _set_deadline_timeouts(session, deadline)
        stored = _lookup_tool_call(session, tool, person, key)
        result = (
            _repeat_result(stored, inputs_hash)
            if stored is not None
            else AnswerResult(code=AnswerCode.UNCONFIRMED)
        )
        _rollback_quietly(session)
        return result
    except (_DeadlinePassed, SQLAlchemyError):
        _rollback_quietly(session)
        return AnswerResult(code=AnswerCode.UNCONFIRMED)


def _add_tool_call(
    session: Session,
    tool: str,
    person: ActingPerson,
    queue_id: int,
    key: str,
    inputs_hash: str,
    result: AnswerResult,
) -> None:
    session.add(
        QueueToolCall(
            tool=tool,
            keycloak_iss=person.keycloak_iss,
            keycloak_sub=person.keycloak_sub,
            idempotency_key=key,
            inputs_hash=inputs_hash,
            queue_id=queue_id,
            result=_result_to_dict(result),
        )
    )


def _places_left(snapshot, capacity: int | None) -> int | None:
    if capacity is None:
        return None
    return max(0, capacity - len(snapshot.signups))


def _join_result(
    snapshot, slack_user: SlackUserTarget, just_filled: bool
) -> AnswerResult:
    signup = next(
        (
            s
            for s in snapshot.signups
            if s.slack_team_id == slack_user.slack_team_id
            and s.slack_user_id == slack_user.slack_user_id
        ),
        None,
    )
    return AnswerResult(
        code=AnswerCode.OK,
        queue_title=snapshot.queue.title,
        slack_team_id=slack_user.slack_team_id,
        slack_user_id=slack_user.slack_user_id,
        answer=_ANSWER_JOINED,
        eta_at=signup.eta_at if signup is not None else None,
        eta_note=signup.eta_note if signup is not None else None,
        places_left=_places_left(snapshot, snapshot.queue.capacity),
        gave_up_place=False,
        queue_filled=just_filled,
        queue_reopened=False,
        queue_closed_as_full=False,
    )


def _decline_result(
    snapshot,
    slack_user: SlackUserTarget,
    gave_up_place: bool,
    reopened: bool,
) -> AnswerResult:
    return AnswerResult(
        code=AnswerCode.OK,
        queue_title=snapshot.queue.title,
        slack_team_id=slack_user.slack_team_id,
        slack_user_id=slack_user.slack_user_id,
        answer=_ANSWER_DECLINED,
        eta_at=None,
        eta_note=None,
        places_left=_places_left(snapshot, snapshot.queue.capacity),
        gave_up_place=gave_up_place,
        queue_filled=False,
        queue_reopened=reopened,
        queue_closed_as_full=False,
    )


def _active_signup(
    session: Session, queue_id: int, team_id: str, user_id: str
) -> PingQueueSignup | None:
    return session.exec(
        select(PingQueueSignup).where(
            PingQueueSignup.queue_id == queue_id,
            PingQueueSignup.slack_team_id == team_id,
            PingQueueSignup.slack_user_id == user_id,
            PingQueueSignup.withdrawn_at.is_(None),
        )
    ).first()


def _existing_decline(
    session: Session, queue_id: int, team_id: str, user_id: str
) -> PingQueueDecline | None:
    return session.exec(
        select(PingQueueDecline).where(
            PingQueueDecline.queue_id == queue_id,
            PingQueueDecline.slack_team_id == team_id,
            PingQueueDecline.slack_user_id == user_id,
        )
    ).first()


def _count_active_signups(session: Session, queue_id: int) -> int:
    return int(
        session.exec(
            select(func.count())
            .select_from(PingQueueSignup)
            .where(
                PingQueueSignup.queue_id == queue_id,
                PingQueueSignup.withdrawn_at.is_(None),
            )
        ).one()
    )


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
    if _remaining(deadline) <= 0:
        return AnswerResult(code=AnswerCode.UNCONFIRMED)
    with SessionManager() as session:
        try:
            _set_deadline_timeouts(session, deadline)
            queue = _lock_queue(session, queue_id)
            if queue is None or queue.slack_team_id != slack_user.slack_team_id:
                _rollback_quietly(session)
                raise ValueError(f"queue {queue_id} not found for workspace")
            stored = _lookup_tool_call(session, JOIN_TOOL, person, key)
            if stored is not None:
                repeat = _repeat_result(stored, inputs_hash)
                _rollback_quietly(session)
                return repeat

            now = _db_now(session)
            eta_at = (
                now + datetime.timedelta(minutes=minutes)
                if minutes is not None
                else None
            )
            outcome, just_filled, stamped_expired = _join_queue_locked(
                session,
                queue,
                slack_user.slack_team_id,
                slack_user.slack_user_id,
                now,
                eta_at,
                note,
                update_existing_eta=minutes is not None,
                eta_note_plain=bool(note),
            )
            if outcome == JoinOutcome.NOT_FOUND:
                _rollback_quietly(session)
                raise ValueError(f"queue {queue_id} not found for workspace")
            if outcome == JoinOutcome.NOT_OPEN:
                if stamped_expired:
                    failed = _commit_before_deadline(session, deadline)
                    if failed is not None:
                        return failed
                else:
                    _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.QUEUE_CLOSED)
            if outcome == JoinOutcome.CREATOR_EXCLUDED:
                _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.OPENER_TAKES_NO_PLACE)
            if outcome == JoinOutcome.ALREADY_JOINED:
                _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.ALREADY_JOINED)
            if outcome == JoinOutcome.FULL:
                _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.QUEUE_FULL)

            try:
                session.flush()
            except IntegrityError:
                _rollback_quietly(session)
                return _resolve_key_conflict(
                    session, JOIN_TOOL, person, key, inputs_hash, deadline
                )
            snapshot = get_queue_snapshot(queue_id, session=session)
            if snapshot is None:
                _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.UNCONFIRMED)
            result = _join_result(snapshot, slack_user, just_filled)
            _add_tool_call(
                session, JOIN_TOOL, person, queue_id, key, inputs_hash, result
            )
            try:
                session.flush()
            except IntegrityError:
                _rollback_quietly(session)
                return _resolve_key_conflict(
                    session, JOIN_TOOL, person, key, inputs_hash, deadline
                )
            failed = _commit_before_deadline(session, deadline)
            return failed if failed is not None else result
        except _DeadlinePassed:
            _rollback_quietly(session)
            return AnswerResult(code=AnswerCode.UNCONFIRMED)
        except ValueError:
            raise
        except SQLAlchemyError:
            logger.warning("queue join answer failed; returning unconfirmed", exc_info=True)
            _rollback_quietly(session)
            return AnswerResult(code=AnswerCode.UNCONFIRMED)


def agent_decline(
    person: ActingPerson,
    slack_user: SlackUserTarget,
    queue_id: int,
    key: str,
    inputs_hash: str,
    deadline: float,
) -> AnswerResult:
    """Give up any held place and record Can't make it, or neither."""
    if _remaining(deadline) <= 0:
        return AnswerResult(code=AnswerCode.UNCONFIRMED)
    with SessionManager() as session:
        try:
            _set_deadline_timeouts(session, deadline)
            queue = _lock_queue(session, queue_id)
            if queue is None or queue.slack_team_id != slack_user.slack_team_id:
                _rollback_quietly(session)
                raise ValueError(f"queue {queue_id} not found for workspace")
            stored = _lookup_tool_call(session, DECLINE_TOOL, person, key)
            if stored is not None:
                repeat = _repeat_result(stored, inputs_hash)
                _rollback_quietly(session)
                return repeat

            team_id = slack_user.slack_team_id
            user_id = slack_user.slack_user_id
            now = _db_now(session)
            past_close = not (_as_aware(queue.close_at) > _as_aware(now))
            if past_close or (
                queue.closed_at is not None and queue.close_reason != "full"
            ):
                if past_close and queue.closed_at is None:
                    queue.closed_at = now
                    queue.close_reason = "expired"
                    bump_redraw_version(session, queue)
                    failed = _commit_before_deadline(session, deadline)
                    if failed is not None:
                        return failed
                else:
                    _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.QUEUE_CLOSED)

            if _existing_decline(session, queue_id, team_id, user_id) is not None:
                _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.ALREADY_DECLINED)

            signup = _active_signup(session, queue_id, team_id, user_id)
            if (
                signup is not None
                and queue.capacity is not None
                and _as_aware(now) - _as_aware(signup.signed_up_at) > WITHDRAW_GRACE
            ):
                closed_as_full = (
                    queue.closed_at is not None and queue.close_reason == "full"
                )
                _rollback_quietly(session)
                return AnswerResult(
                    code=AnswerCode.TOO_LATE_TO_LEAVE,
                    queue_closed_as_full=closed_as_full,
                )

            if signup is None:
                is_full = queue.closed_at is not None
                if not is_full and queue.capacity is not None:
                    is_full = _count_active_signups(session, queue_id) >= queue.capacity
                if is_full:
                    _rollback_quietly(session)
                    return AnswerResult(code=AnswerCode.QUEUE_FULL)

            gave_up_place = signup is not None
            reopened = False
            if signup is not None:
                signup.withdrawn_at = now
            session.add(
                PingQueueDecline(
                    queue_id=queue_id,
                    slack_team_id=team_id,
                    slack_user_id=user_id,
                    created_at=now,
                )
            )
            if queue.closed_at is not None and queue.close_reason == "full":
                queue.closed_at = None
                queue.close_reason = None
                reopened = True
            bump_redraw_version(session, queue)

            try:
                session.flush()
            except IntegrityError:
                _rollback_quietly(session)
                return _resolve_key_conflict(
                    session, DECLINE_TOOL, person, key, inputs_hash, deadline
                )
            snapshot = get_queue_snapshot(queue_id, session=session)
            if snapshot is None:
                _rollback_quietly(session)
                return AnswerResult(code=AnswerCode.UNCONFIRMED)
            result = _decline_result(
                snapshot,
                slack_user,
                gave_up_place,
                reopened,
            )
            _add_tool_call(
                session, DECLINE_TOOL, person, queue_id, key, inputs_hash, result
            )
            try:
                session.flush()
            except IntegrityError:
                _rollback_quietly(session)
                return _resolve_key_conflict(
                    session, DECLINE_TOOL, person, key, inputs_hash, deadline
                )
            failed = _commit_before_deadline(session, deadline)
            return failed if failed is not None else result
        except _DeadlinePassed:
            _rollback_quietly(session)
            return AnswerResult(code=AnswerCode.UNCONFIRMED)
        except ValueError:
            raise
        except SQLAlchemyError:
            logger.warning(
                "queue decline answer failed; returning unconfirmed", exc_info=True
            )
            _rollback_quietly(session)
            return AnswerResult(code=AnswerCode.UNCONFIRMED)

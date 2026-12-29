"""Ping queue DAL functions."""

import datetime
import logging
from dataclasses import dataclass, field
from enum import StrEnum

from sqlalchemy.exc import IntegrityError
from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueSignup,
)

logger = logging.getLogger(__name__)


class JoinOutcome(StrEnum):
    JOINED = "joined"
    ALREADY_JOINED = "already_joined"
    NOT_OPEN = "not_open"
    NOT_FOUND = "not_found"


@dataclass
class PingQueueSnapshot:
    queue: PingQueue
    signups: list[PingQueueSignup] = field(default_factory=list)

    @property
    def joined_count(self) -> int:
        return len(self.signups)

    @property
    def joined_user_ids(self) -> list[str]:
        return [s.slack_user_id for s in self.signups]


def _as_aware(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _snapshot(session: Session, queue_id: int) -> PingQueueSnapshot | None:
    queue = session.get(PingQueue, queue_id)
    if queue is None:
        return None
    signups = list(
        session.exec(
            select(PingQueueSignup)
            .where(
                PingQueueSignup.queue_id == queue_id,
                PingQueueSignup.withdrawn_at.is_(None),
            )
            .order_by(PingQueueSignup.signed_up_at, PingQueueSignup.id)
        ).all()
    )
    return PingQueueSnapshot(queue=queue, signups=signups)


def open_queue(
    team_id: str,
    channel_id: str,
    creator_user_id: str,
    duration: datetime.timedelta,
    now: datetime.datetime,
    session: Session | None = None,
    title: str | None = None,
) -> PingQueue:
    with SessionManager(session) as owned:
        queue = PingQueue(
            slack_team_id=team_id,
            slack_channel_id=channel_id,
            title=title,
            creator_slack_user_id=creator_user_id,
            opened_at=now,
            close_at=now + duration,
        )
        owned.add(queue)
        owned.commit()
        owned.refresh(queue)
        owned.expunge(queue)
        return queue


def set_queue_message(queue_id: int, message_ts: str, session: Session | None = None) -> None:
    with SessionManager(session) as owned:
        queue = owned.get(PingQueue, queue_id)
        if queue is None:
            logger.warning("set_queue_message for unknown queue %s", queue_id)
            return
        queue.slack_message_ts = message_ts
        owned.commit()


def join_queue(
    queue_id: int,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> JoinOutcome:
    with SessionManager(session) as owned:
        queue = owned.get(PingQueue, queue_id)
        if queue is None or queue.slack_team_id != team_id:
            owned.rollback()
            return JoinOutcome.NOT_FOUND
        past_close = not (_as_aware(queue.close_at) > _as_aware(now))
        if queue.closed_at is not None or past_close:
            owned.rollback()
            return JoinOutcome.NOT_OPEN
        owned.add(
            PingQueueSignup(
                queue_id=queue_id,
                slack_team_id=team_id,
                slack_user_id=user_id,
                signed_up_at=now,
            )
        )
        try:
            owned.commit()
        except IntegrityError:
            owned.rollback()
            logger.info("user %s already joined queue %s", user_id, queue_id)
            return JoinOutcome.ALREADY_JOINED
        return JoinOutcome.JOINED


def close_queue(
    queue_id: int,
    reason: str,
    actor_user_id: str | None,
    now: datetime.datetime,
    session: Session | None = None,
) -> PingQueue | None:
    with SessionManager(session) as owned:
        queue = owned.get(PingQueue, queue_id)
        if queue is None:
            return None
        if queue.closed_at is None:
            queue.closed_at = now
            queue.close_reason = reason
            owned.commit()
            owned.refresh(queue)
        owned.expunge(queue)
        return queue


def get_queue_snapshot(queue_id: int, session: Session | None = None) -> PingQueueSnapshot | None:
    with SessionManager(session) as owned:
        snap = _snapshot(owned, queue_id)
        if snap is not None and session is None:
            owned.expunge_all()
        return snap


def list_open_queues(session: Session | None = None) -> list[PingQueue]:
    with SessionManager(session) as owned:
        queues = list(
            owned.exec(
                select(PingQueue)
                .where(PingQueue.closed_at.is_(None))
                .order_by(PingQueue.id)
            ).all()
        )
        if session is None:
            owned.expunge_all()
        return queues

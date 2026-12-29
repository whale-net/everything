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
    PingGroup,
    PingQueue,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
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
    tags: list[PingQueueTag] = field(default_factory=list)
    tagged_groups: list[PingGroup] = field(default_factory=list)
    mentions: list[PingQueueMention] = field(default_factory=list)

    @property
    def joined_count(self) -> int:
        return len(self.signups)

    @property
    def joined_user_ids(self) -> list[str]:
        return [s.slack_user_id for s in self.signups]

    @property
    def tagged_group_ids(self) -> list[int]:
        return [t.ping_group_id for t in self.tags]

    @property
    def reached_mentions(self) -> list[PingQueueMention]:
        return [m for m in self.mentions if m.reached]

    @property
    def unreached_mentions(self) -> list[PingQueueMention]:
        return [m for m in self.mentions if not m.reached]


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
    tags = list(
        session.exec(
            select(PingQueueTag)
            .where(PingQueueTag.queue_id == queue_id)
            .order_by(PingQueueTag.id)
        ).all()
    )
    tagged_groups = [
        group
        for tag in tags
        if (group := session.get(PingGroup, tag.ping_group_id)) is not None
    ]
    mentions = list(
        session.exec(
            select(PingQueueMention)
            .where(PingQueueMention.queue_id == queue_id)
            .order_by(PingQueueMention.id)
        ).all()
    )
    return PingQueueSnapshot(
        queue=queue, signups=signups, tags=tags, tagged_groups=tagged_groups, mentions=mentions
    )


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


def tag_groups(
    queue_id: int,
    group_ids,
    actor_user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> list[int]:
    """Tag live groups by id; raise ValueError writing nothing if any is not live."""
    unique_ids = list(dict.fromkeys(int(g) for g in group_ids or ()))
    with SessionManager(session) as owned:
        queue = owned.get(PingQueue, queue_id)
        if queue is None:
            raise ValueError(f"unknown queue {queue_id}")
        for group_id in unique_ids:
            group = owned.get(PingGroup, group_id)
            if (
                group is None
                or group.deleted_at is not None
                or group.slack_team_id != queue.slack_team_id
            ):
                raise ValueError(f"ping group {group_id} is not live")
        existing = {
            t.ping_group_id
            for t in owned.exec(
                select(PingQueueTag).where(PingQueueTag.queue_id == queue_id)
            ).all()
        }
        for group_id in unique_ids:
            if group_id not in existing:
                owned.add(
                    PingQueueTag(
                        queue_id=queue_id,
                        ping_group_id=group_id,
                        tagged_by_slack_user_id=actor_user_id,
                        tagged_at=now,
                    )
                )
        try:
            owned.commit()
        except IntegrityError:
            owned.rollback()
            raise ValueError(f"ping group already tagged on queue {queue_id}") from None
        return unique_ids


def list_tags(queue_id: int, session: Session | None = None) -> list[PingQueueTag]:
    with SessionManager(session) as owned:
        tags = list(
            owned.exec(
                select(PingQueueTag)
                .where(PingQueueTag.queue_id == queue_id)
                .order_by(PingQueueTag.id)
            ).all()
        )
        if session is None:
            owned.expunge_all()
        return tags


def list_mentions(
    queue_id: int, session: Session | None = None
) -> list[PingQueueMention]:
    with SessionManager(session) as owned:
        mentions = list(
            owned.exec(
                select(PingQueueMention)
                .where(PingQueueMention.queue_id == queue_id)
                .order_by(PingQueueMention.id)
            ).all()
        )
        if session is None:
            owned.expunge_all()
        return mentions


def record_mentions(queue_id: int, rows, session: Session | None = None) -> int:
    """Insert `(group_id, team_id, user_id, reached)` rows, skipping present members."""
    seen: dict[tuple[str, str], tuple] = {}
    for row in rows or ():
        seen.setdefault((row[1], row[2]), row)
    with SessionManager(session) as owned:
        existing = {
            (m.slack_team_id, m.slack_user_id)
            for m in owned.exec(
                select(PingQueueMention).where(PingQueueMention.queue_id == queue_id)
            ).all()
        }
        inserted = 0
        now = datetime.datetime.now(datetime.UTC)
        for (team_id, user_id), row in seen.items():
            if (team_id, user_id) in existing:
                continue
            owned.add(
                PingQueueMention(
                    queue_id=queue_id,
                    ping_group_id=int(row[0]),
                    slack_team_id=team_id,
                    slack_user_id=user_id,
                    reached=bool(row[3]),
                    created_at=now,
                )
            )
            inserted += 1
        try:
            owned.commit()
        except IntegrityError:
            owned.rollback()
            logger.warning("mention recording raced for queue %s", queue_id)
            return 0
        return inserted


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

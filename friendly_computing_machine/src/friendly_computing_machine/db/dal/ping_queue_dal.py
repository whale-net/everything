"""Ping queue DAL functions."""

import datetime
import logging
from dataclasses import dataclass, field
from enum import StrEnum

from sqlalchemy.exc import IntegrityError
from sqlmodel import Session, func, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_edit_dal import (
    bump_redraw_version,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
)

logger = logging.getLogger(__name__)


WITHDRAW_GRACE = datetime.timedelta(minutes=15)
REPING_MIN_DELAY = datetime.timedelta(minutes=5)
REPING_MAX_DELAY = datetime.timedelta(hours=2)
RECENT_GROUP_PING_WINDOW = datetime.timedelta(minutes=60)


class JoinOutcome(StrEnum):
    JOINED = "joined"
    ETA_UPDATED = "eta_updated"
    ALREADY_JOINED = "already_joined"
    FULL = "full"
    CREATOR_EXCLUDED = "creator_excluded"
    NOT_OPEN = "not_open"
    NOT_FOUND = "not_found"


class WithdrawOutcome(StrEnum):
    WITHDRAWN = "withdrawn"
    NOT_SIGNED_UP = "not_signed_up"
    GRACE_EXPIRED = "grace_expired"
    CLOSED = "closed"
    NOT_FOUND = "not_found"


class RepingOutcome(StrEnum):
    ALLOWED = "allowed"
    NOT_CLOSED = "not_closed"
    TOO_SOON = "too_soon"
    TOO_LATE = "too_late"
    ALREADY_REPINGED = "already_repinged"
    NOT_CREATOR = "not_creator"
    NOT_FOUND = "not_found"


class DeclineOutcome(StrEnum):
    RECORDED = "recorded"
    ALREADY_RECORDED = "already_recorded"
    CLOSED = "closed"
    NOT_FOUND = "not_found"


class LateInterestOutcome(StrEnum):
    RECORDED = "recorded"
    ALREADY_RECORDED = "already_recorded"
    NOT_CLOSED = "not_closed"
    NOT_FOUND = "not_found"


@dataclass(frozen=True)
class RecentGroupPing:
    ping_group_id: int
    group_name: str
    tagged_by_slack_user_id: str
    tagged_at: datetime.datetime
    queue_id: int
    slack_channel_id: str
    slack_message_ts: str | None = None
    closed_at: datetime.datetime | None = None
    close_reason: str | None = None
    capacity: int | None = None
    joined_count: int = 0
    unreached_count: int = 0


@dataclass
class PingQueueSnapshot:
    queue: PingQueue
    signups: list[PingQueueSignup] = field(default_factory=list)
    tags: list[PingQueueTag] = field(default_factory=list)
    tagged_groups: list[PingGroup] = field(default_factory=list)
    mentions: list[PingQueueMention] = field(default_factory=list)
    late_interests: list[PingQueueLateInterest] = field(default_factory=list)
    declines: list[PingQueueDecline] = field(default_factory=list)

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
    late_interests = list(
        session.exec(
            select(PingQueueLateInterest)
            .where(PingQueueLateInterest.queue_id == queue_id)
            .order_by(PingQueueLateInterest.created_at, PingQueueLateInterest.id)
        ).all()
    )
    declines = list(
        session.exec(
            select(PingQueueDecline)
            .where(PingQueueDecline.queue_id == queue_id)
            .order_by(PingQueueDecline.created_at, PingQueueDecline.id)
        ).all()
    )
    return PingQueueSnapshot(
        queue=queue,
        signups=signups,
        tags=tags,
        tagged_groups=tagged_groups,
        mentions=mentions,
        late_interests=late_interests,
        declines=declines,
    )


def _lock_queue(session: Session, queue_id: int) -> PingQueue | None:
    return session.exec(
        select(PingQueue).where(PingQueue.id == queue_id).with_for_update()
    ).first()


def _snapshot_for_caller(
    owned: Session, queue_id: int, caller_session: Session | None
) -> PingQueueSnapshot | None:
    snap = _snapshot(owned, queue_id)
    if snap is not None and caller_session is None:
        owned.expunge_all()
    return snap


def open_queue(
    team_id: str,
    channel_id: str,
    creator_user_id: str,
    duration: datetime.timedelta,
    now: datetime.datetime,
    session: Session | None = None,
    title: str | None = None,
    capacity: int | None = None,
) -> PingQueue:
    if capacity is not None and capacity < 1:
        raise ValueError(f"capacity must be >= 1, got {capacity}")
    with SessionManager(session) as owned:
        queue = PingQueue(
            slack_team_id=team_id,
            slack_channel_id=channel_id,
            title=title,
            capacity=capacity,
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
        bump_redraw_version(owned, queue)
        owned.commit()


def _join_queue_locked(
    session: Session,
    queue: PingQueue,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    eta_at: datetime.datetime | None,
    eta_note: str | None,
    update_existing_eta: bool,
    eta_note_plain: bool = False,
) -> tuple[JoinOutcome, bool, bool]:
    """Apply join rules under the locked queue; returns (outcome, just_filled, stamped_expired)."""
    queue_id = queue.id
    past_close = not (_as_aware(queue.close_at) > _as_aware(now))
    if past_close or (queue.closed_at is not None and queue.close_reason != "full"):
        # Stamp expired queues on attempted join so callers can refresh stale messages.
        if past_close and queue.closed_at is None:
            queue.closed_at = now
            queue.close_reason = "expired"
            bump_redraw_version(session, queue)
            return JoinOutcome.NOT_OPEN, False, True
        return JoinOutcome.NOT_OPEN, False, False
    if queue.capacity is not None and user_id == queue.creator_slack_user_id:
        return JoinOutcome.CREATOR_EXCLUDED, False, False
    existing = session.exec(
        select(PingQueueSignup).where(
            PingQueueSignup.queue_id == queue_id,
            PingQueueSignup.slack_team_id == team_id,
            PingQueueSignup.slack_user_id == user_id,
            PingQueueSignup.withdrawn_at.is_(None),
        )
    ).first()
    if existing is not None:
        if update_existing_eta and eta_at is not None:
            existing.eta_at = eta_at
            existing.eta_note = eta_note
            existing.eta_note_plain = eta_note_plain
            existing.eta_pinged_at = None
            bump_redraw_version(session, queue)
            return JoinOutcome.ETA_UPDATED, False, False
        return JoinOutcome.ALREADY_JOINED, False, False
    if queue.closed_at is not None:
        return JoinOutcome.FULL, False, False
    active_count = 0
    if queue.capacity is not None:
        active_count = session.exec(
            select(func.count())
            .select_from(PingQueueSignup)
            .where(
                PingQueueSignup.queue_id == queue_id,
                PingQueueSignup.withdrawn_at.is_(None),
            )
        ).one()
        if active_count >= queue.capacity:
            return JoinOutcome.FULL, False, False
    # Clear any prior "Can't make it" row so joining and declining stay mutually exclusive.
    prior_decline = session.exec(
        select(PingQueueDecline).where(
            PingQueueDecline.queue_id == queue_id,
            PingQueueDecline.slack_team_id == team_id,
            PingQueueDecline.slack_user_id == user_id,
        )
    ).first()
    if prior_decline is not None:
        session.delete(prior_decline)
    session.add(
        PingQueueSignup(
            queue_id=queue_id,
            slack_team_id=team_id,
            slack_user_id=user_id,
            signed_up_at=now,
            eta_at=eta_at,
            eta_note=eta_note,
            eta_note_plain=eta_note_plain,
        )
    )
    just_filled = False
    if queue.capacity is not None and active_count + 1 == queue.capacity:
        queue.closed_at = now
        queue.close_reason = "full"
        just_filled = True
    bump_redraw_version(session, queue)
    return JoinOutcome.JOINED, just_filled, False


def join_queue_atomic(
    queue_id: int,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
    eta_at: datetime.datetime | None = None,
    eta_note: str | None = None,
    update_existing_eta: bool = False,
) -> tuple[JoinOutcome, PingQueueSnapshot | None, bool]:
    with SessionManager(session) as owned:
        queue = _lock_queue(owned, queue_id)
        if queue is None or queue.slack_team_id != team_id:
            owned.rollback()
            return JoinOutcome.NOT_FOUND, None, False
        outcome, just_filled, stamped_expired = _join_queue_locked(
            owned,
            queue,
            team_id,
            user_id,
            now,
            eta_at,
            eta_note,
            update_existing_eta,
        )
        if outcome == JoinOutcome.NOT_OPEN:
            if stamped_expired:
                owned.commit()
            snap = _snapshot_for_caller(owned, queue_id, session)
            return JoinOutcome.NOT_OPEN, snap, False
        if outcome in (JoinOutcome.JOINED, JoinOutcome.ETA_UPDATED):
            try:
                owned.commit()
            except IntegrityError:
                owned.rollback()
                logger.info("user %s already joined queue %s", user_id, queue_id)
                snap = _snapshot_for_caller(owned, queue_id, session)
                return JoinOutcome.ALREADY_JOINED, snap, False
            snap = _snapshot_for_caller(owned, queue_id, session)
            return outcome, snap, just_filled
        snap = _snapshot_for_caller(owned, queue_id, session)
        return outcome, snap, False


def join_queue(
    queue_id: int,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> JoinOutcome:
    outcome, _, _ = join_queue_atomic(queue_id, team_id, user_id, now, session=session)
    return outcome


def withdraw_queue(
    queue_id: int,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> tuple[WithdrawOutcome, PingQueueSnapshot | None, bool]:
    with SessionManager(session) as owned:
        queue = _lock_queue(owned, queue_id)
        if queue is None or queue.slack_team_id != team_id:
            owned.rollback()
            return WithdrawOutcome.NOT_FOUND, None, False
        signup = owned.exec(
            select(PingQueueSignup).where(
                PingQueueSignup.queue_id == queue_id,
                PingQueueSignup.slack_team_id == team_id,
                PingQueueSignup.slack_user_id == user_id,
                PingQueueSignup.withdrawn_at.is_(None),
            )
        ).first()
        if signup is None:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return WithdrawOutcome.NOT_SIGNED_UP, snap, False
        reopened = False
        if queue.capacity is not None:
            elapsed = _as_aware(now) - _as_aware(signup.signed_up_at)
            if elapsed > WITHDRAW_GRACE:
                snap = _snapshot_for_caller(owned, queue_id, session)
                return WithdrawOutcome.GRACE_EXPIRED, snap, False
            if queue.closed_at is not None and queue.close_reason in ("creator", "expired"):
                snap = _snapshot_for_caller(owned, queue_id, session)
                return WithdrawOutcome.CLOSED, snap, False
            if (
                queue.closed_at is not None
                and queue.close_reason == "full"
                and _as_aware(now) >= _as_aware(queue.close_at)
            ):
                snap = _snapshot_for_caller(owned, queue_id, session)
                return WithdrawOutcome.CLOSED, snap, False
            signup.withdrawn_at = now
            if (
                queue.closed_at is not None
                and queue.close_reason == "full"
                and _as_aware(now) < _as_aware(queue.close_at)
            ):
                queue.closed_at = None
                queue.close_reason = None
                reopened = True
        else:
            if queue.closed_at is not None:
                snap = _snapshot_for_caller(owned, queue_id, session)
                return WithdrawOutcome.CLOSED, snap, False
            signup.withdrawn_at = now
        bump_redraw_version(owned, queue)
        owned.commit()
        snap = _snapshot_for_caller(owned, queue_id, session)
        return WithdrawOutcome.WITHDRAWN, snap, reopened


def claim_reping(
    queue_id: int,
    team_id: str,
    actor_user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> tuple[RepingOutcome, PingQueueSnapshot | None]:
    with SessionManager(session) as owned:
        queue = _lock_queue(owned, queue_id)
        if queue is None or queue.slack_team_id != team_id:
            owned.rollback()
            return RepingOutcome.NOT_FOUND, None
        if actor_user_id != queue.creator_slack_user_id:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return RepingOutcome.NOT_CREATOR, snap
        if queue.closed_at is None:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return RepingOutcome.NOT_CLOSED, snap
        if queue.repinged_at is not None:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return RepingOutcome.ALREADY_REPINGED, snap
        elapsed = _as_aware(now) - _as_aware(queue.closed_at)
        if elapsed < REPING_MIN_DELAY:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return RepingOutcome.TOO_SOON, snap
        if elapsed > REPING_MAX_DELAY:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return RepingOutcome.TOO_LATE, snap
        queue.repinged_at = now
        queue.repinged_by_slack_user_id = actor_user_id
        bump_redraw_version(owned, queue)
        owned.commit()
        snap = _snapshot_for_caller(owned, queue_id, session)
        return RepingOutcome.ALLOWED, snap


def record_decline(
    queue_id: int,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> tuple[DeclineOutcome, PingQueueSnapshot | None]:
    """Record a non-blocking 'Can't make it' response while a queue is open."""
    with SessionManager(session) as owned:
        queue = _lock_queue(owned, queue_id)
        if queue is None or queue.slack_team_id != team_id:
            owned.rollback()
            return DeclineOutcome.NOT_FOUND, None
        past_close = not (_as_aware(queue.close_at) > _as_aware(now))
        if past_close or queue.closed_at is not None:
            if past_close and queue.closed_at is None:
                queue.closed_at = now
                queue.close_reason = "expired"
                bump_redraw_version(owned, queue)
                owned.commit()
            snap = _snapshot_for_caller(owned, queue_id, session)
            return DeclineOutcome.CLOSED, snap
        existing = owned.exec(
            select(PingQueueDecline).where(
                PingQueueDecline.queue_id == queue_id,
                PingQueueDecline.slack_team_id == team_id,
                PingQueueDecline.slack_user_id == user_id,
            )
        ).first()
        if existing is not None:
            snap = _snapshot_for_caller(owned, queue_id, session)
            return DeclineOutcome.ALREADY_RECORDED, snap
        # Withdraw any active signup so declining and joining stay mutually exclusive.
        active_signup = owned.exec(
            select(PingQueueSignup).where(
                PingQueueSignup.queue_id == queue_id,
                PingQueueSignup.slack_team_id == team_id,
                PingQueueSignup.slack_user_id == user_id,
                PingQueueSignup.withdrawn_at.is_(None),
            )
        ).first()
        if active_signup is not None:
            active_signup.withdrawn_at = now
        owned.add(
            PingQueueDecline(
                queue_id=queue_id,
                slack_team_id=team_id,
                slack_user_id=user_id,
                created_at=now,
            )
        )
        bump_redraw_version(owned, queue)
        try:
            owned.commit()
        except IntegrityError:
            owned.rollback()
            snap = _snapshot_for_caller(owned, queue_id, session)
            return DeclineOutcome.ALREADY_RECORDED, snap
        snap = _snapshot_for_caller(owned, queue_id, session)
        return DeclineOutcome.RECORDED, snap


def record_late_interest(
    queue_id: int,
    team_id: str,
    user_id: str,
    now: datetime.datetime,
    session: Session | None = None,
) -> tuple[LateInterestOutcome, PingQueueSnapshot | None]:
    """Record non-blocking interest after a queue has closed; idempotent per user."""
    with SessionManager(session) as owned:
        queue = _lock_queue(owned, queue_id)
        if queue is None or queue.slack_team_id != team_id:
            owned.rollback()
            return LateInterestOutcome.NOT_FOUND, None
        past_close = not (_as_aware(queue.close_at) > _as_aware(now))
        stamped_expired = False
        if queue.closed_at is None:
            if not past_close:
                snap = _snapshot_for_caller(owned, queue_id, session)
                return LateInterestOutcome.NOT_CLOSED, snap
            queue.closed_at = now
            queue.close_reason = "expired"
            stamped_expired = True
        existing = owned.exec(
            select(PingQueueLateInterest).where(
                PingQueueLateInterest.queue_id == queue_id,
                PingQueueLateInterest.slack_team_id == team_id,
                PingQueueLateInterest.slack_user_id == user_id,
            )
        ).first()
        if existing is not None:
            if stamped_expired:
                bump_redraw_version(owned, queue)
                owned.commit()
            snap = _snapshot_for_caller(owned, queue_id, session)
            return LateInterestOutcome.ALREADY_RECORDED, snap
        owned.add(
            PingQueueLateInterest(
                queue_id=queue_id,
                slack_team_id=team_id,
                slack_user_id=user_id,
                created_at=now,
            )
        )
        bump_redraw_version(owned, queue)
        try:
            owned.commit()
        except IntegrityError:
            owned.rollback()
            snap = _snapshot_for_caller(owned, queue_id, session)
            return LateInterestOutcome.ALREADY_RECORDED, snap
        snap = _snapshot_for_caller(owned, queue_id, session)
        return LateInterestOutcome.RECORDED, snap


def close_queue(
    queue_id: int,
    reason: str,
    actor_user_id: str | None,
    now: datetime.datetime,
    session: Session | None = None,
) -> PingQueue | None:
    with SessionManager(session) as owned:
        queue = _lock_queue(owned, queue_id)
        if queue is None:
            owned.rollback()
            return None
        if queue.closed_at is None:
            if reason == "expired" and _as_aware(queue.close_at) > _as_aware(now):
                # Reopened or extended after the caller read it; nothing to close.
                owned.rollback()
                owned.refresh(queue)
            else:
                queue.closed_at = now
                queue.close_reason = reason
                bump_redraw_version(owned, queue)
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


def find_recent_group_pings(
    team_id: str,
    group_ids,
    now: datetime.datetime,
    window: datetime.timedelta = RECENT_GROUP_PING_WINDOW,
    session: Session | None = None,
) -> list[RecentGroupPing]:
    """Return the most recent tag per group within `window` for `team_id`."""
    unique_ids = list(dict.fromkeys(int(g) for g in group_ids or ()))
    if not unique_ids:
        return []
    cutoff = _as_aware(now) - window
    with SessionManager(session) as owned:
        rows = owned.exec(
            select(PingQueueTag, PingGroup.name, PingQueue)
            .join(PingQueue, PingQueue.id == PingQueueTag.queue_id)
            .join(PingGroup, PingGroup.id == PingQueueTag.ping_group_id)
            .where(
                PingQueue.slack_team_id == team_id,
                PingQueueTag.ping_group_id.in_(unique_ids),
                PingGroup.deleted_at.is_(None),
            )
            .order_by(PingQueueTag.tagged_at.desc(), PingQueueTag.id.desc())
        ).all()
        latest_by_group: dict[int, RecentGroupPing] = {}
        for tag, group_name, queue in rows:
            if tag.ping_group_id in latest_by_group:
                continue
            if _as_aware(tag.tagged_at) < cutoff:
                continue
            joined_count = owned.exec(
                select(func.count())
                .select_from(PingQueueSignup)
                .where(
                    PingQueueSignup.queue_id == queue.id,
                    PingQueueSignup.withdrawn_at.is_(None),
                )
            ).one()
            unreached_count = owned.exec(
                select(func.count())
                .select_from(PingQueueMention)
                .where(
                    PingQueueMention.queue_id == queue.id,
                    PingQueueMention.ping_group_id == tag.ping_group_id,
                    PingQueueMention.reached.is_(False),
                )
            ).one()
            latest_by_group[tag.ping_group_id] = RecentGroupPing(
                ping_group_id=tag.ping_group_id,
                group_name=group_name,
                tagged_by_slack_user_id=tag.tagged_by_slack_user_id,
                tagged_at=tag.tagged_at,
                queue_id=queue.id,
                slack_channel_id=queue.slack_channel_id,
                slack_message_ts=queue.slack_message_ts,
                closed_at=queue.closed_at,
                close_reason=queue.close_reason,
                capacity=queue.capacity,
                joined_count=int(joined_count),
                unreached_count=int(unreached_count),
            )
        return list(latest_by_group.values())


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


def list_due_eta_signups(
    now: datetime.datetime, session: Session | None = None
) -> list[tuple[PingQueueSignup, PingQueue]]:
    """Return active signups whose delayed-join ETA has arrived and not been pinged."""
    with SessionManager(session) as owned:
        rows = list(
            owned.exec(
                select(PingQueueSignup, PingQueue)
                .join(PingQueue, PingQueue.id == PingQueueSignup.queue_id)
                .where(
                    PingQueueSignup.eta_at.is_not(None),
                    PingQueueSignup.eta_pinged_at.is_(None),
                    PingQueueSignup.withdrawn_at.is_(None),
                    PingQueueSignup.eta_at <= now,
                )
                .order_by(PingQueueSignup.eta_at, PingQueueSignup.id)
            ).all()
        )
        if session is None:
            owned.expunge_all()
        return rows


def mark_eta_pinged(
    signup_id: int, now: datetime.datetime, session: Session | None = None
) -> bool:
    """Atomically stamp `eta_pinged_at` once; return False if already pinged or gone."""
    with SessionManager(session) as owned:
        signup = owned.exec(
            select(PingQueueSignup)
            .where(PingQueueSignup.id == signup_id)
            .with_for_update()
        ).first()
        if (
            signup is None
            or signup.withdrawn_at is not None
            or signup.eta_pinged_at is not None
        ):
            return False
        signup.eta_pinged_at = now
        owned.commit()
        return True

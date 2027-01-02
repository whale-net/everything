"""Ping queue DAL: open/close times, join outcomes, idempotent close."""

import datetime

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    REPING_MAX_DELAY,
    REPING_MIN_DELAY,
    WITHDRAW_GRACE,
    JoinOutcome,
    RepingOutcome,
    WithdrawOutcome,
    claim_reping,
    close_queue,
    find_recent_group_pings,
    get_queue_snapshot,
    join_queue,
    join_queue_atomic,
    open_queue,
    tag_groups,
    withdraw_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)


@pytest.fixture
def session():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine,
        tables=[
            PingGroup.__table__,
            PingQueue.__table__,
            PingQueueDecline.__table__,
            PingQueueLateInterest.__table__,
            PingQueueSignup.__table__,
            PingQueueTag.__table__,
            PingQueueMention.__table__,
        ],
    )
    with Session(engine) as s:
        yield s


def _signup_count(session) -> int:
    return session.exec(select(func.count()).select_from(PingQueueSignup)).one()


def _open(session, minutes=10, capacity=None):
    return open_queue(
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=minutes),
        NOW,
        session=session,
        capacity=capacity,
    )


def test_open_stores_close_at_from_duration(session):
    queue = _open(session, minutes=15)
    assert queue.close_at - queue.opened_at == datetime.timedelta(minutes=15)
    # SQLite drops tzinfo; wall time is UTC.
    assert queue.opened_at == NOW.replace(tzinfo=None)
    assert queue.closed_at is None
    assert queue.close_reason is None


def test_join_records_once(session):
    queue = _open(session)
    outcome = join_queue(queue.id, TEAM, "U_BOB", NOW, session=session)
    assert outcome == JoinOutcome.JOINED
    assert _signup_count(session) == 1
    snap = get_queue_snapshot(queue.id, session=session)
    assert snap.joined_user_ids == ["U_BOB"]


def test_second_join_returns_already_joined_no_row(session):
    queue = _open(session)
    assert join_queue(queue.id, TEAM, "U_BOB", NOW, session=session) == JoinOutcome.JOINED
    outcome = join_queue(queue.id, TEAM, "U_BOB", NOW, session=session)
    assert outcome == JoinOutcome.ALREADY_JOINED
    assert _signup_count(session) == 1


def test_join_closed_queue_returns_not_open(session):
    queue = _open(session)
    close_queue(queue.id, "creator", CREATOR, NOW, session=session)
    outcome = join_queue(queue.id, TEAM, "U_BOB", NOW, session=session)
    assert outcome == JoinOutcome.NOT_OPEN
    assert _signup_count(session) == 0


def test_join_unknown_queue_returns_not_found(session):
    outcome = join_queue(9999, TEAM, "U_BOB", NOW, session=session)
    assert outcome == JoinOutcome.NOT_FOUND
    assert _signup_count(session) == 0


def test_close_by_creator_sets_reason_creator(session):
    queue = _open(session)
    closed = close_queue(queue.id, "creator", CREATOR, NOW, session=session)
    assert closed.closed_at == NOW.replace(tzinfo=None)
    assert closed.close_reason == "creator"


def test_close_is_idempotent(session):
    queue = _open(session)
    first = close_queue(queue.id, "creator", CREATOR, NOW, session=session)
    later = NOW + datetime.timedelta(minutes=5)
    again = close_queue(queue.id, "expired", None, later, session=session)
    assert again.closed_at == first.closed_at
    assert again.close_reason == "creator"


@pytest.mark.parametrize("bad_capacity", [0, -1, -10])
def test_open_rejects_invalid_capacity(session, bad_capacity):
    with pytest.raises(ValueError, match="capacity"):
        _open(session, capacity=bad_capacity)


def test_capacity_cap_closes_on_nth_and_rejects_extra(session):
    queue = _open(session, minutes=30, capacity=2)

    outcome1, snap1, filled1 = join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)
    assert outcome1 == JoinOutcome.JOINED
    assert filled1 is False
    assert snap1.joined_user_ids == ["U_1"]
    assert snap1.queue.closed_at is None

    outcome2, snap2, filled2 = join_queue_atomic(queue.id, TEAM, "U_2", NOW, session=session)
    assert outcome2 == JoinOutcome.JOINED
    assert filled2 is True
    assert snap2.joined_user_ids == ["U_1", "U_2"]
    assert snap2.queue.closed_at == NOW.replace(tzinfo=None)
    assert snap2.queue.close_reason == "full"

    outcome3, snap3, filled3 = join_queue_atomic(queue.id, TEAM, "U_3", NOW, session=session)
    assert outcome3 == JoinOutcome.FULL
    assert filled3 is False
    assert snap3.joined_user_ids == ["U_1", "U_2"]
    assert _signup_count(session) == 2


def test_capacity_excludes_creator(session):
    queue = _open(session, minutes=30, capacity=2)
    outcome, snap, filled = join_queue_atomic(queue.id, TEAM, CREATOR, NOW, session=session)
    assert outcome == JoinOutcome.CREATOR_EXCLUDED
    assert filled is False
    assert snap.joined_count == 0
    assert _signup_count(session) == 0


def test_join_atomic_already_joined_on_full_queue(session):
    queue = _open(session, minutes=30, capacity=1)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)
    outcome, _, filled = join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)
    assert outcome == JoinOutcome.ALREADY_JOINED
    assert filled is False


def test_withdraw_within_grace_preserves_row_and_reopens_full_queue(session):
    queue = _open(session, minutes=30, capacity=1)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)

    later = NOW + datetime.timedelta(minutes=5)
    outcome, snap, reopened = withdraw_queue(queue.id, TEAM, "U_1", later, session=session)
    assert outcome == WithdrawOutcome.WITHDRAWN
    assert reopened is True
    assert snap.joined_count == 0
    assert snap.queue.closed_at is None
    assert snap.queue.close_reason is None

    # Row is preserved with withdrawn_at stamped.
    assert _signup_count(session) == 1
    row = session.exec(select(PingQueueSignup)).one()
    assert row.withdrawn_at == later.replace(tzinfo=None)


def test_withdraw_from_full_queue_after_close_at_refused(session):
    queue = _open(session, minutes=10, capacity=1)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)

    at_close = NOW + datetime.timedelta(minutes=10)
    outcome, snap, reopened = withdraw_queue(queue.id, TEAM, "U_1", at_close, session=session)
    assert outcome == WithdrawOutcome.CLOSED
    assert reopened is False
    assert snap.joined_count == 1
    assert snap.queue.close_reason == "full"


def test_withdraw_after_grace_expired_refused(session):
    queue = _open(session, minutes=60, capacity=2)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)

    after_grace = NOW + WITHDRAW_GRACE + datetime.timedelta(seconds=1)
    outcome, snap, reopened = withdraw_queue(queue.id, TEAM, "U_1", after_grace, session=session)
    assert outcome == WithdrawOutcome.GRACE_EXPIRED
    assert reopened is False
    assert snap.joined_user_ids == ["U_1"]
    row = session.exec(select(PingQueueSignup)).one()
    assert row.withdrawn_at is None


def test_withdraw_from_creator_or_expired_closed_queue_refused(session):
    queue = _open(session, minutes=30, capacity=2)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)
    close_queue(queue.id, "creator", CREATOR, NOW, session=session)

    outcome, _, reopened = withdraw_queue(
        queue.id, TEAM, "U_1", NOW + datetime.timedelta(minutes=1), session=session
    )
    assert outcome == WithdrawOutcome.CLOSED
    assert reopened is False

    expired_queue = _open(session, minutes=30, capacity=2)
    join_queue_atomic(expired_queue.id, TEAM, "U_2", NOW, session=session)
    close_queue(
        expired_queue.id,
        "expired",
        None,
        NOW + datetime.timedelta(minutes=30),
        session=session,
    )

    outcome_exp, _, reopened_exp = withdraw_queue(
        expired_queue.id, TEAM, "U_2", NOW + datetime.timedelta(minutes=1), session=session
    )
    assert outcome_exp == WithdrawOutcome.CLOSED
    assert reopened_exp is False


def test_withdraw_at_exact_grace_boundary_succeeds(session):
    queue = _open(session, minutes=60, capacity=2)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)

    at_grace = NOW + WITHDRAW_GRACE
    outcome, snap, reopened = withdraw_queue(queue.id, TEAM, "U_1", at_grace, session=session)
    assert outcome == WithdrawOutcome.WITHDRAWN
    assert reopened is False
    assert snap.joined_count == 0
    row = session.exec(select(PingQueueSignup)).one()
    assert row.withdrawn_at == at_grace.replace(tzinfo=None)


def test_withdraw_without_capacity_ignores_grace_and_refuses_when_closed(session):
    queue = _open(session, minutes=60, capacity=None)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)
    join_queue_atomic(queue.id, TEAM, "U_2", NOW, session=session)

    # Allowed past 15 minutes while queue is still open.
    later = NOW + datetime.timedelta(minutes=30)
    outcome, snap, reopened = withdraw_queue(queue.id, TEAM, "U_1", later, session=session)
    assert outcome == WithdrawOutcome.WITHDRAWN
    assert reopened is False
    assert snap.joined_user_ids == ["U_2"]

    close_queue(queue.id, "creator", CREATOR, later, session=session)
    outcome2, _, reopened2 = withdraw_queue(
        queue.id, TEAM, "U_2", later + datetime.timedelta(minutes=1), session=session
    )
    assert outcome2 == WithdrawOutcome.CLOSED
    assert reopened2 is False


def test_withdraw_not_signed_up_and_not_found(session):
    queue = _open(session, minutes=30, capacity=2)
    outcome, _, reopened = withdraw_queue(queue.id, TEAM, "U_NOPE", NOW, session=session)
    assert outcome == WithdrawOutcome.NOT_SIGNED_UP
    assert reopened is False

    missing, snap, reopened = withdraw_queue(9999, TEAM, "U_NOPE", NOW, session=session)
    assert missing == WithdrawOutcome.NOT_FOUND
    assert snap is None
    assert reopened is False


def test_rejoin_after_withdraw_creates_fresh_row(session):
    queue = _open(session, minutes=30, capacity=1)
    join_queue_atomic(queue.id, TEAM, "U_1", NOW, session=session)
    withdraw_queue(queue.id, TEAM, "U_1", NOW + datetime.timedelta(minutes=1), session=session)

    outcome, snap, filled = join_queue_atomic(
        queue.id, TEAM, "U_1", NOW + datetime.timedelta(minutes=2), session=session
    )
    assert outcome == JoinOutcome.JOINED
    assert filled is True
    assert snap.joined_user_ids == ["U_1"]
    assert _signup_count(session) == 2

    rows = list(
        session.exec(select(PingQueueSignup).order_by(PingQueueSignup.id)).all()
    )
    assert rows[0].withdrawn_at is not None
    assert rows[1].withdrawn_at is None


def test_claim_reping_rules(session):
    # Unknown queue.
    missing, snap = claim_reping(9999, TEAM, CREATOR, NOW, session=session)
    assert missing == RepingOutcome.NOT_FOUND
    assert snap is None

    queue = _open(session, minutes=30, capacity=2)

    # Non-creator refused.
    outcome, _ = claim_reping(queue.id, TEAM, "U_OTHER", NOW, session=session)
    assert outcome == RepingOutcome.NOT_CREATOR

    # Open queue refused.
    outcome, _ = claim_reping(queue.id, TEAM, CREATOR, NOW, session=session)
    assert outcome == RepingOutcome.NOT_CLOSED

    closed_at = NOW + datetime.timedelta(minutes=5)
    close_queue(queue.id, "creator", CREATOR, closed_at, session=session)

    # Too soon (< 5m after close).
    too_soon = closed_at + REPING_MIN_DELAY - datetime.timedelta(seconds=1)
    outcome, _ = claim_reping(queue.id, TEAM, CREATOR, too_soon, session=session)
    assert outcome == RepingOutcome.TOO_SOON

    # Too late (> 2h after close).
    too_late = closed_at + REPING_MAX_DELAY + datetime.timedelta(seconds=1)
    outcome, _ = claim_reping(queue.id, TEAM, CREATOR, too_late, session=session)
    assert outcome == RepingOutcome.TOO_LATE

    # Allowed inside [5m, 2h].
    allowed_at = closed_at + REPING_MIN_DELAY
    outcome, snap = claim_reping(queue.id, TEAM, CREATOR, allowed_at, session=session)
    assert outcome == RepingOutcome.ALLOWED
    assert snap.queue.repinged_at == allowed_at.replace(tzinfo=None)
    assert snap.queue.repinged_by_slack_user_id == CREATOR

    # One-time only.
    again, _ = claim_reping(
        queue.id, TEAM, CREATOR, allowed_at + datetime.timedelta(minutes=1), session=session
    )
    assert again == RepingOutcome.ALREADY_REPINGED


def test_claim_reping_at_exact_max_delay_allowed(session):
    queue = _open(session, minutes=30, capacity=2)
    closed_at = NOW + datetime.timedelta(minutes=5)
    close_queue(queue.id, "creator", CREATOR, closed_at, session=session)

    at_max = closed_at + REPING_MAX_DELAY
    outcome, snap = claim_reping(queue.id, TEAM, CREATOR, at_max, session=session)
    assert outcome == RepingOutcome.ALLOWED
    assert snap.queue.repinged_at == at_max.replace(tzinfo=None)
    assert snap.queue.repinged_by_slack_user_id == CREATOR


def test_find_recent_group_pings_respects_window_team_and_latest_tag(session):
    g1 = PingGroup(name="deadlock", slack_team_id=TEAM, created_by_slack_user_id=CREATOR)
    g2 = PingGroup(name="old-group", slack_team_id=TEAM, created_by_slack_user_id=CREATOR)
    g_other = PingGroup(name="deadlock", slack_team_id="T_OTHER", created_by_slack_user_id=CREATOR)
    session.add_all([g1, g2, g_other])
    session.commit()
    session.refresh(g1)
    session.refresh(g2)
    session.refresh(g_other)

    q_old = _open(session, minutes=30)
    tag_groups(q_old.id, [g1.id, g2.id], "U_OLD", NOW - datetime.timedelta(minutes=61), session=session)

    q_recent = _open(session, minutes=30)
    tag_groups(q_recent.id, [g1.id], "U_RECENT", NOW - datetime.timedelta(minutes=25), session=session)

    q_other = open_queue("T_OTHER", CHANNEL, CREATOR, datetime.timedelta(minutes=30), NOW, session=session)
    tag_groups(q_other.id, [g_other.id], "U_OTHER", NOW - datetime.timedelta(minutes=5), session=session)

    recent = find_recent_group_pings(TEAM, [g1.id, g2.id, g_other.id], NOW, session=session)
    assert len(recent) == 1
    assert recent[0].ping_group_id == g1.id
    assert recent[0].group_name == "deadlock"
    assert recent[0].tagged_by_slack_user_id == "U_RECENT"
    assert recent[0].queue_id == q_recent.id
    assert recent[0].slack_channel_id == CHANNEL
    assert recent[0].closed_at is None
    assert recent[0].joined_count == 0
    assert recent[0].unreached_count == 0

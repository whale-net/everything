"""Ping queue DAL: open/close times, join outcomes, idempotent close."""

import datetime

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    JoinOutcome,
    close_queue,
    get_queue_snapshot,
    join_queue,
    open_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingQueue,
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
            PingQueueSignup.__table__,
            PingQueueTag.__table__,
            PingQueueMention.__table__,
        ],
    )
    with Session(engine) as s:
        yield s


def _signup_count(session) -> int:
    return session.exec(select(func.count()).select_from(PingQueueSignup)).one()


def _open(session, minutes=10):
    return open_queue(
        TEAM, CHANNEL, CREATOR, datetime.timedelta(minutes=minutes), NOW, session=session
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

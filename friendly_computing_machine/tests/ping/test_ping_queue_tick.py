"""Ping queue tick: refresh open queues, expire due queues, idempotent."""

import datetime
from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    get_queue_snapshot,
    open_queue,
    set_queue_message,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingQueue,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    tick_ping_queues,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)


@pytest.fixture
def db(monkeypatch):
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
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _open_posted(minutes=10):
    queue = open_queue(
        TEAM, CHANNEL, CREATOR, datetime.timedelta(minutes=minutes), NOW
    )
    set_queue_message(queue.id, "111.222")
    return queue


def _block_text(kwargs) -> str:
    return " ".join(
        b.get("text", {}).get("text", "") for b in kwargs["blocks"] if isinstance(b, dict)
    )


def test_tick_refreshes_open_queue_message(db):
    queue = _open_posted()
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=3))
    client.chat_update.assert_called_once()
    kwargs = client.chat_update.call_args.kwargs
    assert kwargs["channel"] == CHANNEL
    assert kwargs["ts"] == "111.222"
    assert "7 minutes left" in _block_text(kwargs)
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at is None


def test_tick_closes_expired_queue_with_reason_expired(db):
    queue = _open_posted()
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=10))
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at == (NOW + datetime.timedelta(minutes=10)).replace(tzinfo=None)
        assert snap.queue.close_reason == "expired"
    client.chat_update.assert_called_once()
    assert "Closed" in _block_text(client.chat_update.call_args.kwargs)


def test_tick_is_idempotent(db):
    queue = _open_posted()
    client = Mock()
    tick_time = NOW + datetime.timedelta(minutes=11)
    tick_ping_queues(client, tick_time)
    with Session(db) as session:
        closed_at = get_queue_snapshot(queue.id, session=session).queue.closed_at
    tick_ping_queues(client, tick_time + datetime.timedelta(minutes=5))
    client.chat_update.assert_called_once()
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at == closed_at
        assert snap.queue.close_reason == "expired"

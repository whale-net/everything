"""Ping queue tick: refresh open queues, expire due queues, idempotent."""

import datetime
import logging
import re
from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    get_queue_snapshot,
    list_open_queues,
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
    assert "7 minutes remain" in _block_text(kwargs)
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


def _tick_minutes_left(kwargs) -> int:
    match = re.search(r"(\d+) minutes? remain", _block_text(kwargs))
    assert match, _block_text(kwargs)
    return int(match.group(1))


def test_tick_rerenders_open_queue_each_tick(db):
    _open_posted(minutes=10)
    client = Mock()
    for step in range(1, 4):
        tick_ping_queues(client, NOW + datetime.timedelta(minutes=step))
    assert client.chat_update.call_count == 3
    minutes = [_tick_minutes_left(c.kwargs) for c in client.chat_update.call_args_list]
    assert minutes == [9, 8, 7]


def test_tick_continues_after_one_queue_fails(db, caplog):
    _open_posted()
    second = open_queue(TEAM, CHANNEL, CREATOR, datetime.timedelta(minutes=10), NOW)
    set_queue_message(second.id, "333.444")

    client = Mock()

    def chat_update(**kwargs):
        if kwargs["ts"] == "111.222":
            raise RuntimeError("ratelimited")

    client.chat_update.side_effect = chat_update
    with caplog.at_level(logging.ERROR):
        tick_ping_queues(client, NOW + datetime.timedelta(minutes=1))

    assert [c.kwargs["ts"] for c in client.chat_update.call_args_list] == [
        "111.222",
        "333.444",
    ]
    errors = [r for r in caplog.records if r.levelno == logging.ERROR]
    assert len(errors) == 1


def test_tick_closes_due_queue_as_expired(db):
    queue = _open_posted(minutes=3)
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=2))
    with Session(db) as session:
        assert get_queue_snapshot(queue.id, session=session).queue.closed_at is None

    close_time = NOW + datetime.timedelta(minutes=3)
    tick_ping_queues(client, close_time)
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at == close_time.replace(tzinfo=None)
        assert snap.queue.close_reason == "expired"
        assert list_open_queues(session=session) == []
    last_text = _block_text(client.chat_update.call_args.kwargs)
    assert "Closed" in last_text
    assert "minutes left" not in last_text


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

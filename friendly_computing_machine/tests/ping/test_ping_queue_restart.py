"""Ping queue expiry survives restart: close_at is read from the DB column."""

import datetime
from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlmodel import Session, create_engine

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    JoinOutcome,
    RepingOutcome,
    WithdrawOutcome,
    claim_reping,
    get_queue_snapshot,
    join_queue_atomic,
    open_queue,
    set_queue_message,
    withdraw_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueMessageEdit,
    PingQueueSignup,
    PingQueueTag,
    SlackEditWait,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    tick_ping_queues,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)


def _make_engine(path, monkeypatch):
    # Tables live in the `fcm` schema (Base metadata), so attach the
    # file-backed DB as `fcm`; disposing/reopening the engine reattaches it.
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute(f"ATTACH DATABASE '{path}' AS fcm")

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
            PingQueueMessageEdit.__table__,
            SlackEditWait.__table__,
        ],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    return engine


@pytest.fixture
def db_path(tmp_path):
    return tmp_path / "ping_queue.db"


def _open_posted(monkeypatch, db_path, minutes=10, capacity=None):
    engine = _make_engine(db_path, monkeypatch)
    queue = open_queue(
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=minutes),
        NOW,
        capacity=capacity,
    )
    set_queue_message(queue.id, "111.222")
    close_at = queue.close_at
    engine.dispose()
    return queue.id, close_at


def _restarted_snapshot(queue_id, monkeypatch, db_path):
    engine = _make_engine(db_path, monkeypatch)
    with Session(engine) as session:
        snap = get_queue_snapshot(queue_id, session=session)
        session.expunge(snap.queue)
        return snap.queue, engine


def _block_text(kwargs) -> str:
    return " ".join(
        b.get("text", {}).get("text", "") for b in kwargs["blocks"] if isinstance(b, dict)
    )


def test_open_queue_survives_engine_restart(monkeypatch, db_path):
    queue_id, close_at = _open_posted(monkeypatch, db_path)
    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    expected = close_at if close_at.tzinfo else close_at.replace(tzinfo=datetime.UTC)
    actual = queue.close_at if queue.close_at.tzinfo else queue.close_at.replace(tzinfo=datetime.UTC)
    assert actual == expected == NOW + datetime.timedelta(minutes=10)
    assert queue.closed_at is None
    assert queue.slack_message_ts == "111.222"


def test_tick_after_restart_before_close_at_keeps_queue_open(monkeypatch, db_path):
    queue_id, _ = _open_posted(monkeypatch, db_path)
    _restarted_snapshot(queue_id, monkeypatch, db_path)
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=3))
    client.chat_update.assert_called_once()
    assert "7 minutes remain" in _block_text(client.chat_update.call_args.kwargs)
    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    assert queue.closed_at is None
    assert queue.close_reason is None


def test_expired_queue_closed_on_first_tick_after_restart(monkeypatch, db_path):
    queue_id, _ = _open_posted(monkeypatch, db_path)
    _restarted_snapshot(queue_id, monkeypatch, db_path)
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=11))
    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    assert queue.closed_at is not None
    assert queue.close_reason == "expired"
    client.chat_update.assert_called_once()
    assert "Closed" in _block_text(client.chat_update.call_args.kwargs)


def test_close_decision_reads_close_at_from_column(monkeypatch, db_path):
    queue_id, _ = _open_posted(monkeypatch, db_path)
    _, engine = _restarted_snapshot(queue_id, monkeypatch, db_path)
    # Move the stored close_at an hour out; the original 10m value is past
    # by tick time, so staying open proves the tick read the column.
    with Session(engine) as session:
        queue = session.get(PingQueue, queue_id)
        queue.close_at = NOW + datetime.timedelta(hours=1)
        session.commit()
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=11))
    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    assert queue.closed_at is None
    assert queue.close_reason is None
    client.chat_update.assert_called_once()


def test_full_queue_survives_restart_without_expiring(monkeypatch, db_path):
    queue_id, _ = _open_posted(monkeypatch, db_path, minutes=10, capacity=1)
    _, engine = _restarted_snapshot(queue_id, monkeypatch, db_path)
    fill_time = NOW + datetime.timedelta(minutes=1)
    outcome, _, just_filled = join_queue_atomic(queue_id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled is True
    engine.dispose()

    _restarted_snapshot(queue_id, monkeypatch, db_path)
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=3))
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=15))
    client.chat_update.assert_not_called()

    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    assert queue.closed_at == fill_time.replace(tzinfo=None)
    assert queue.close_reason == "full"


def test_reopened_queue_expires_at_original_close_at_after_restart(monkeypatch, db_path):
    queue_id, _ = _open_posted(monkeypatch, db_path, minutes=10, capacity=1)
    _, engine = _restarted_snapshot(queue_id, monkeypatch, db_path)
    fill_time = NOW + datetime.timedelta(minutes=1)
    outcome, _, just_filled = join_queue_atomic(queue_id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled is True

    withdraw_time = NOW + datetime.timedelta(minutes=3)
    w_outcome, _, reopened = withdraw_queue(queue_id, TEAM, "U_P1", withdraw_time)
    assert w_outcome == WithdrawOutcome.WITHDRAWN
    assert reopened is True
    engine.dispose()

    _restarted_snapshot(queue_id, monkeypatch, db_path)
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=4))
    assert "6 minutes remain" in _block_text(client.chat_update.call_args.kwargs)

    close_time = NOW + datetime.timedelta(minutes=10)
    tick_ping_queues(client, close_time)
    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    assert queue.closed_at == close_time.replace(tzinfo=None)
    assert queue.close_reason == "expired"
    assert "Closed" in _block_text(client.chat_update.call_args.kwargs)


def test_repinged_closed_queue_survives_restart_intact(monkeypatch, db_path):
    queue_id, _ = _open_posted(monkeypatch, db_path, minutes=10, capacity=1)
    _, engine = _restarted_snapshot(queue_id, monkeypatch, db_path)
    fill_time = NOW + datetime.timedelta(minutes=1)
    outcome, _, just_filled = join_queue_atomic(queue_id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled is True

    reping_time = fill_time + datetime.timedelta(minutes=5)
    r_outcome, _ = claim_reping(queue_id, TEAM, CREATOR, reping_time)
    assert r_outcome == RepingOutcome.ALLOWED
    engine.dispose()

    _restarted_snapshot(queue_id, monkeypatch, db_path)
    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=15))
    client.chat_update.assert_not_called()

    queue, _ = _restarted_snapshot(queue_id, monkeypatch, db_path)
    assert queue.close_reason == "full"
    assert queue.closed_at == fill_time.replace(tzinfo=None)
    assert queue.repinged_at == reping_time.replace(tzinfo=None)
    assert queue.repinged_by_slack_user_id == CREATOR

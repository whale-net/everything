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
    JoinOutcome,
    RepingOutcome,
    WithdrawOutcome,
    claim_reping,
    close_queue,
    get_queue_snapshot,
    join_queue_atomic,
    list_open_queues,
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
    yield engine


def _open_posted(minutes=10, capacity=None):
    queue = open_queue(
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=minutes),
        NOW,
        capacity=capacity,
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
    with caplog.at_level(logging.WARNING):
        tick_ping_queues(client, NOW + datetime.timedelta(minutes=1))

    assert [c.kwargs["ts"] for c in client.chat_update.call_args_list] == [
        "111.222",
        "333.444",
    ]
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) == 1
    assert "reason=" in warnings[0].getMessage()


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


def test_tick_skips_full_queue_before_and_after_close_at(db):
    queue = _open_posted(minutes=10, capacity=1)
    fill_time = NOW + datetime.timedelta(minutes=1)
    outcome, _, just_filled = join_queue_atomic(queue.id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled is True

    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=3))
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=15))

    client.chat_update.assert_not_called()
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at == fill_time.replace(tzinfo=None)
        assert snap.queue.close_reason == "full"


def test_tick_full_reopen_expires_at_original_close_at(db):
    queue = _open_posted(minutes=10, capacity=1)
    fill_time = NOW + datetime.timedelta(minutes=1)
    outcome, _, just_filled = join_queue_atomic(queue.id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled is True

    withdraw_time = NOW + datetime.timedelta(minutes=3)
    w_outcome, _, reopened = withdraw_queue(queue.id, TEAM, "U_P1", withdraw_time)
    assert w_outcome == WithdrawOutcome.WITHDRAWN
    assert reopened is True

    client = Mock()
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=4))
    assert _tick_minutes_left(client.chat_update.call_args.kwargs) == 6
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at is None
        assert snap.queue.close_reason is None

    close_time = NOW + datetime.timedelta(minutes=10)
    tick_ping_queues(client, close_time)
    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.closed_at == close_time.replace(tzinfo=None)
        assert snap.queue.close_reason == "expired"
    assert "Closed" in _block_text(client.chat_update.call_args.kwargs)


def test_tick_does_not_overwrite_full_queue_close_reason_on_race(db):
    queue = _open_posted(minutes=5, capacity=1)
    fill_time = NOW + datetime.timedelta(minutes=1)
    outcome, _, just_filled = join_queue_atomic(queue.id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled is True

    closed = close_queue(queue.id, "expired", None, NOW + datetime.timedelta(minutes=10))
    assert closed.close_reason == "full"
    assert closed.closed_at == fill_time.replace(tzinfo=None)


@pytest.mark.parametrize("reason", ["full", "creator", "expired"])
def test_tick_preserves_repinged_at_and_close_reason(db, reason):
    capacity = 1 if reason == "full" else None
    queue = _open_posted(minutes=10, capacity=capacity)
    client = Mock()
    if reason == "full":
        outcome, _, just_filled = join_queue_atomic(
            queue.id, TEAM, "U_P1", NOW + datetime.timedelta(minutes=1)
        )
        assert outcome == JoinOutcome.JOINED
        assert just_filled is True
        closed_at = NOW + datetime.timedelta(minutes=1)
    elif reason == "creator":
        close_queue(queue.id, "creator", CREATOR, NOW + datetime.timedelta(minutes=2))
        closed_at = NOW + datetime.timedelta(minutes=2)
    else:
        closed_at = NOW + datetime.timedelta(minutes=10)
        tick_ping_queues(client, closed_at)

    reping_time = closed_at + datetime.timedelta(minutes=5)
    r_outcome, _ = claim_reping(queue.id, TEAM, CREATOR, reping_time)
    assert r_outcome == RepingOutcome.ALLOWED

    client.chat_update.reset_mock()
    tick_ping_queues(client, reping_time + datetime.timedelta(minutes=5))
    tick_ping_queues(client, reping_time + datetime.timedelta(minutes=30))
    client.chat_update.assert_not_called()

    with Session(db) as session:
        snap = get_queue_snapshot(queue.id, session=session)
        assert snap.queue.close_reason == reason
        assert snap.queue.closed_at == closed_at.replace(tzinfo=None)
        assert snap.queue.repinged_at == reping_time.replace(tzinfo=None)
        assert snap.queue.repinged_by_slack_user_id == CREATOR


def test_tick_pings_due_eta_signup_once_even_after_queue_closes(db):
    queue = _open_posted(minutes=10)
    eta_at = NOW + datetime.timedelta(minutes=20)
    outcome, _, _ = join_queue_atomic(
        queue.id,
        TEAM,
        "U_LATE",
        NOW,
        eta_at=eta_at,
        eta_note="Finishing dinner",
    )
    assert outcome == JoinOutcome.JOINED

    client = Mock()
    # Before ETA: no ping.
    tick_ping_queues(client, NOW + datetime.timedelta(minutes=10))
    client.chat_postMessage.assert_not_called()

    # At ETA (even though queue expired 10m ago): pings exactly once with note.
    tick_ping_queues(client, eta_at)
    client.chat_postMessage.assert_called_once()
    post_kwargs = client.chat_postMessage.call_args.kwargs
    assert post_kwargs["channel"] == CHANNEL
    assert post_kwargs["thread_ts"] == "111.222"
    assert "<@U_LATE>" in post_kwargs["text"]
    assert "Finishing dinner" in post_kwargs["text"]

    # Subsequent tick does not double-ping.
    tick_ping_queues(client, eta_at + datetime.timedelta(minutes=5))
    client.chat_postMessage.assert_called_once()

    with Session(db) as session:
        signup = session.exec(select(PingQueueSignup)).one()
        assert signup.eta_pinged_at == eta_at.replace(tzinfo=None)


def test_tick_skips_eta_ping_for_withdrawn_signup(db):
    queue = _open_posted(minutes=10)
    eta_at = NOW + datetime.timedelta(minutes=20)
    outcome, _, _ = join_queue_atomic(
        queue.id, TEAM, "U_LATE", NOW, eta_at=eta_at, eta_note="Brb"
    )
    assert outcome == JoinOutcome.JOINED
    w_outcome, _, _ = withdraw_queue(queue.id, TEAM, "U_LATE", NOW + datetime.timedelta(minutes=2))
    assert w_outcome == WithdrawOutcome.WITHDRAWN

    client = Mock()
    tick_ping_queues(client, eta_at + datetime.timedelta(minutes=1))
    client.chat_postMessage.assert_not_called()

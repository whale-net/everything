"""Every queue message edit goes through the shared module, with a final redraw.

Behaviour on real Postgres: a button press in one process and the due-redraw
check in another never leave an older state; fill, creator close and expiry
each get a final redraw within 2 minutes even when the closing process stops
straight after commit; reopen and close again brings another; close_queue
racing the last join keeps full; a 429 on a closed queue is retried after the
wait. Also covers the 20s due-redraw schedule wiring.
"""

import datetime
import re
import threading

import pytest
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.db import (
    util as db_util,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    ping_queue_dal,
    ping_queue_edit_dal,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    JoinOutcome,
    WithdrawOutcome,
    close_queue,
    join_queue_atomic,
    list_open_queues,
    open_queue,
    set_queue_message,
    withdraw_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_edit_dal import (
    list_due_redraws,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueMessageEdit,
    PingQueueMessageEditOutcome,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_message_edits import (
    RedrawResult,
    redraw_queue_message,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    redraw_due_queue_messages,
    run_due_queue_redraws_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.schedule import (
    QUEUE_REDRAW_INTERVAL,
    queue_redraw_schedule_id,
    register_queue_redraw_schedule,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.workflow import (
    QueueRedrawWorkflow,
)
from friendly_computing_machine.tests.ping.fake_slack_edits import FakeSlackEdits
from friendly_computing_machine.tests.postgres_support import (
    pg_engine,  # noqa: F401
    run_concurrently,
)

TEAM = "T_ORDER"
CHANNEL = "C_ORDER"
CREATOR = "U_CREATOR"
TS = "1700000100.000200"
_ACCEPTED = PingQueueMessageEditOutcome.ACCEPTED.value


def test_queue_redraw_interval_is_twenty_seconds() -> None:
    assert QUEUE_REDRAW_INTERVAL == datetime.timedelta(seconds=20)


def test_queue_redraw_schedule_id_names_the_environment() -> None:
    assert queue_redraw_schedule_id("prod") == "queue-redraw-prod"
    assert queue_redraw_schedule_id("test") == "queue-redraw-test"


def test_queue_redraw_symbols_are_registered() -> None:
    assert callable(register_queue_redraw_schedule)
    assert callable(run_due_queue_redraws_activity)
    assert QueueRedrawWorkflow is not None


def _as_aware(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when.astimezone(datetime.UTC)


class _OrderThreadEngineSessionManager:
    """Resolves its engine per thread, so each thread owns an engine like a process."""

    def __init__(self, session=None):
        self.should_close = session is None
        if session is None:
            engine = getattr(_ORDER_PROCESS_ENGINE, "engine", None) or db_util.get_engine()
            session = Session(engine)
        self.session = session

    def __enter__(self):
        return self.session

    def __exit__(self, exc_type, exc_value, traceback):
        if self.should_close:
            self.session.close()


_ORDER_PROCESS_ENGINE = threading.local()


def _order_process_call(engine, call):
    def run():
        _ORDER_PROCESS_ENGINE.engine = engine
        try:
            return call()
        finally:
            _ORDER_PROCESS_ENGINE.engine = None

    return run


@pytest.fixture
def queue_order_engines(pg_engine, monkeypatch):
    """Two engines on the migrated Postgres database, one per simulated process."""
    second = create_engine(pg_engine.url, pool_pre_ping=True)
    monkeypatch.setitem(db_util.__GLOBALS, "engine", pg_engine)
    monkeypatch.setattr(
        ping_queue_edit_dal, "SessionManager", _OrderThreadEngineSessionManager
    )
    monkeypatch.setattr(
        ping_queue_dal, "SessionManager", _OrderThreadEngineSessionManager
    )
    try:
        yield pg_engine, second
    finally:
        second.dispose()


def _db_now(engine) -> datetime.datetime:
    with Session(engine) as session:
        now = session.exec(select(func.now())).one()
    return _as_aware(now)


def _post_queue(
    engine,
    now: datetime.datetime,
    *,
    capacity: int | None = None,
    minutes: int = 10,
    title: str = "Order queue",
) -> int:
    queue = open_queue(
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=minutes),
        now,
        title=title,
        capacity=capacity,
    )
    set_queue_message(queue.id, TS)
    return queue.id


def _queue_row(engine, queue_id: int) -> PingQueue:
    with Session(engine) as session:
        row = session.get(PingQueue, queue_id)
        assert row is not None
        session.expunge(row)
        return row


def _latest_edit(engine, queue_id: int) -> PingQueueMessageEdit | None:
    with Session(engine) as session:
        return session.exec(
            select(PingQueueMessageEdit)
            .where(PingQueueMessageEdit.queue_id == queue_id)
            .order_by(PingQueueMessageEdit.id.desc())
            .limit(1)
        ).first()


def _due_ids(now: datetime.datetime) -> list[int]:
    return [queue.id for queue in list_due_redraws(now)]


class _RecordingFakeSlackEdits(FakeSlackEdits):
    """Fake Slack client that records accepted texts across threads in order."""

    def __init__(self) -> None:
        super().__init__()
        self._lock = threading.Lock()
        self.accepted_texts: list[str] = []

    def chat_update(self, **kwargs):
        with self._lock:
            result = super().chat_update(**kwargs)
            self.accepted_texts.append(kwargs.get("text") or "")
            return result


def _joined_counts(texts: list[str]) -> list[int]:
    counts = []
    for text in texts:
        match = re.search(r"(\d+) joined", text)
        assert match, text
        counts.append(int(match.group(1)))
    return counts


def test_button_press_and_due_redraw_in_two_processes_never_leave_older_state(
    queue_order_engines,
) -> None:
    engine_a, engine_b = queue_order_engines
    t0 = _db_now(engine_a)
    queue_id = _post_queue(engine_a, t0, title="Two processes")
    fake = _RecordingFakeSlackEdits()
    assert redraw_queue_message(queue_id, fake, now=t0) == RedrawResult.UPDATED
    assert _joined_counts(fake.accepted_texts) == [0]

    def button_press():
        outcome, _, _ = join_queue_atomic(
            queue_id, TEAM, "U_P1", t0 + datetime.timedelta(seconds=1)
        )
        assert outcome == JoinOutcome.JOINED
        redraw_queue_message(
            queue_id,
            fake,
            wait_seconds=1,
            now=t0 + datetime.timedelta(seconds=1),
        )
        return "pressed"

    def due_check():
        redraw_due_queue_messages(fake, t0 + datetime.timedelta(seconds=1))
        return "checked"

    results = run_concurrently(
        _order_process_call(engine_a, button_press),
        _order_process_call(engine_b, due_check),
    )
    assert not [r for r in results if isinstance(r, BaseException)], results

    counts = _joined_counts(fake.accepted_texts)
    # The message never goes back to an earlier state and ends on the latest one.
    assert counts == sorted(counts), counts
    assert counts[-1] == 1
    assert "1 joined" in (fake.message_text(CHANNEL, TS) or "")

    # The due check that runs afterwards is a no-op: the message is up to date.
    redraw_due_queue_messages(fake, t0 + datetime.timedelta(seconds=20))
    assert "1 joined" in (fake.message_text(CHANNEL, TS) or "")
    row = _queue_row(engine_a, queue_id)
    latest = _latest_edit(engine_a, queue_id)
    assert latest is not None
    assert latest.outcome == _ACCEPTED
    assert latest.drawn_version == row.redraw_version


@pytest.mark.parametrize("closing", ["fill", "creator", "expiry"])
def test_closing_process_stops_after_commit_and_final_redraw_arrives_within_two_minutes(
    queue_order_engines, closing
) -> None:
    engine_a, engine_b = queue_order_engines
    t0 = _db_now(engine_a)
    capacity = 1 if closing == "fill" else None
    minutes = 1 if closing == "expiry" else 10
    queue_id = _post_queue(
        engine_a,
        t0,
        capacity=capacity,
        minutes=minutes,
        title=f"Close {closing}",
    )
    fake = FakeSlackEdits()
    assert redraw_queue_message(queue_id, fake, now=t0) == RedrawResult.UPDATED
    close_time = t0 + datetime.timedelta(minutes=1)

    def closing_process():
        if closing == "fill":
            outcome, _, just_filled = join_queue_atomic(
                queue_id, TEAM, "U_P1", close_time
            )
            assert outcome == JoinOutcome.JOINED
            assert just_filled
        elif closing == "creator":
            closed = close_queue(queue_id, "creator", CREATOR, close_time)
            assert closed is not None
        else:
            closed = close_queue(queue_id, "expired", None, close_time)
            assert closed is not None
        # The process stops straight after commit: no redraw call here.
        return True

    assert _order_process_call(engine_b, closing_process)() is True

    row = _queue_row(engine_a, queue_id)
    assert row.closed_at is not None
    assert row.redraw_version == 2
    expected_reason = {"fill": "full", "creator": "creator", "expiry": "expired"}[
        closing
    ]
    assert row.close_reason == expected_reason

    # The closing record change carries "needs a redraw" atomically, so the
    # next due check (well inside 2 minutes) draws the final state.
    due_time = close_time + datetime.timedelta(seconds=20)
    assert queue_id in _due_ids(due_time)
    redraw_due_queue_messages(fake, due_time)
    assert len(fake.calls) == 2
    final_text = fake.message_text(CHANNEL, TS) or ""
    if closing == "fill":
        assert "Full — queue closed" in final_text
    else:
        assert "Queue Closed" in final_text
    latest = _latest_edit(engine_a, queue_id)
    assert latest is not None
    assert latest.outcome == _ACCEPTED
    assert latest.drawn_version == row.redraw_version
    assert queue_id not in _due_ids(due_time + datetime.timedelta(seconds=1))


def test_reopen_and_close_again_brings_another_final_redraw(
    queue_order_engines,
) -> None:
    engine_a, _engine_b = queue_order_engines
    t0 = _db_now(engine_a)
    queue_id = _post_queue(
        engine_a, t0, capacity=1, minutes=10, title="Reopen and close again"
    )
    fake = FakeSlackEdits()

    outcome, _, just_filled = join_queue_atomic(
        queue_id, TEAM, "U_P1", t0 + datetime.timedelta(seconds=10)
    )
    assert outcome == JoinOutcome.JOINED
    assert just_filled
    redraw_due_queue_messages(fake, t0 + datetime.timedelta(seconds=20))
    assert "Full — queue closed" in (fake.message_text(CHANNEL, TS) or "")
    assert len(fake.calls) == 1

    w_outcome, _, reopened = withdraw_queue(
        queue_id, TEAM, "U_P1", t0 + datetime.timedelta(seconds=30)
    )
    assert w_outcome == WithdrawOutcome.WITHDRAWN
    assert reopened
    redraw_due_queue_messages(fake, t0 + datetime.timedelta(seconds=40))
    reopened_text = fake.message_text(CHANNEL, TS) or ""
    assert "Full — queue closed" not in reopened_text
    assert "Queue Closed" not in reopened_text
    assert len(fake.calls) == 2

    close_queue(queue_id, "creator", CREATOR, t0 + datetime.timedelta(seconds=50))
    due_time = t0 + datetime.timedelta(seconds=60)
    assert queue_id in _due_ids(due_time)
    redraw_due_queue_messages(fake, due_time)
    assert len(fake.calls) == 3
    assert "Queue Closed" in (fake.message_text(CHANNEL, TS) or "")
    assert queue_id not in _due_ids(due_time + datetime.timedelta(seconds=1))


def test_close_queue_racing_last_join_keeps_full(queue_order_engines) -> None:
    engine_a, _engine_b = queue_order_engines
    t0 = _db_now(engine_a)
    queue_id = _post_queue(
        engine_a, t0, capacity=1, minutes=1, title="Close races last join"
    )

    # The worker reads the queue as open before the last place is taken.
    assert queue_id in [queue.id for queue in list_open_queues()]
    fill_time = t0 + datetime.timedelta(seconds=30)
    outcome, _, just_filled = join_queue_atomic(queue_id, TEAM, "U_P1", fill_time)
    assert outcome == JoinOutcome.JOINED
    assert just_filled

    # The worker then tries to stamp it expired; the under-lock check keeps full.
    closed = close_queue(queue_id, "expired", None, t0 + datetime.timedelta(minutes=2))
    assert closed is not None
    assert closed.close_reason == "full"
    assert _as_aware(closed.closed_at) == fill_time


def test_close_expired_leaves_queue_alone_when_close_time_moved_out(
    queue_order_engines,
) -> None:
    engine_a, _engine_b = queue_order_engines
    t0 = _db_now(engine_a)
    queue_id = _post_queue(
        engine_a, t0, minutes=1, title="Close time extended after stale read"
    )
    with Session(engine_a) as session:
        row = session.get(PingQueue, queue_id)
        assert row is not None
        row.close_at = t0 + datetime.timedelta(minutes=10)
        session.commit()

    # Same "now" the stale worker used; under the lock close_at is still ahead.
    closed = close_queue(queue_id, "expired", None, t0 + datetime.timedelta(minutes=2))
    assert closed is not None
    assert closed.closed_at is None
    assert _queue_row(engine_a, queue_id).closed_at is None


def test_429_on_closed_queue_is_retried_after_the_wait(
    queue_order_engines,
) -> None:
    engine_a, _engine_b = queue_order_engines
    t0 = _db_now(engine_a)
    queue_id = _post_queue(engine_a, t0, title="Rate limited closed")
    close_queue(queue_id, "creator", CREATOR, t0 + datetime.timedelta(seconds=5))
    fake = FakeSlackEdits()
    fake.script("rate_limit", retry_after=120)

    redraw_due_queue_messages(fake, t0 + datetime.timedelta(seconds=10))
    assert len(fake.calls) == 1

    # A minute after the refusal is not enough while Slack's wait is running.
    wait_time = t0 + datetime.timedelta(seconds=75)
    assert queue_id not in _due_ids(wait_time)
    redraw_due_queue_messages(fake, wait_time)
    assert len(fake.calls) == 1

    retry_time = t0 + datetime.timedelta(seconds=131)
    assert queue_id in _due_ids(retry_time)
    redraw_due_queue_messages(fake, retry_time)
    assert len(fake.calls) == 2
    assert "Queue Closed" in (fake.message_text(CHANNEL, TS) or "")
    assert queue_id not in _due_ids(retry_time + datetime.timedelta(seconds=1))

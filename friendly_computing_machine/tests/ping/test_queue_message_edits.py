"""Ordered, rate-aware ping queue message edits.

Scaffold: single migration head, model fields and the shared module's public
names. Behaviour runs on real Postgres in the Implementation and Testing lanes.
"""

import datetime
import importlib.util
import logging
import os
import threading
import time
from pathlib import Path

import pytest
from alembic.operations import Operations
from alembic.runtime.migration import MigrationContext
from alembic.script import ScriptDirectory
from sqlalchemy import event, inspect
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    ping_queue_dal,
    ping_queue_edit_dal,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_edit_dal import (
    begin_edit,
    bump_redraw_version,
    finish_edit,
    list_due_redraws,
    set_workspace_wait,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueMessageEdit,
    PingQueueMessageEditOutcome,
    PingQueueSignup,
    SlackEditWait,
)
from friendly_computing_machine.src.friendly_computing_machine.ping import (
    queue_message_edits,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_message_edits import (
    RedrawResult,
    redraw_queue_message,
    run_due_queue_redraws,
)
from friendly_computing_machine.tests.ping.fake_slack_edits import FakeSlackEdits
from friendly_computing_machine.tests.postgres_support import (
    pg_engine,  # noqa: F401
    run_concurrently,
)

REVISION = "d9e1f3a5c7b2"
PARENT = "e7b2d4f6a8c1"
_VERSIONS_REL = "friendly_computing_machine/src/migrations/versions"


def _versions_dir() -> Path:
    candidates = []
    runfiles = os.environ.get("TEST_SRCDIR")
    if runfiles:
        candidates.append(
            Path(runfiles, os.environ.get("TEST_WORKSPACE", "")) / _VERSIONS_REL
        )
    candidates.extend(
        parent / _VERSIONS_REL for parent in Path(__file__).resolve().parents
    )
    for candidate in candidates:
        if candidate.is_dir():
            return candidate
    raise RuntimeError(f"could not locate {_VERSIONS_REL}")


def test_chain_has_one_head_and_correct_parent() -> None:
    script = ScriptDirectory(str(_versions_dir().parent))
    assert len(script.get_heads()) == 1
    assert script.get_revision(REVISION).down_revision == PARENT


def test_model_defaults() -> None:
    now = datetime.datetime(2027, 1, 2, 12, 0, tzinfo=datetime.UTC)
    queue = PingQueue(
        slack_team_id="T1",
        slack_channel_id="C1",
        creator_slack_user_id="U1",
        opened_at=now,
        close_at=now + datetime.timedelta(hours=1),
    )
    assert queue.redraw_version == 0
    assert queue.redraw_requested_at is None

    assert [o.value for o in PingQueueMessageEditOutcome] == [
        "running",
        "accepted",
        "refused",
        "unknown",
    ]
    edit = PingQueueMessageEdit(queue_id=1)
    assert edit.outcome == PingQueueMessageEditOutcome.RUNNING.value
    assert edit.finished_at is None
    assert edit.drawn_version is None
    assert "wait_until" in SlackEditWait.__table__.c


def test_redraw_result_values() -> None:
    assert [r.value for r in RedrawResult] == [
        "updated",
        "pending",
        "gave_up",
        "not_posted",
    ]


def test_fake_slack_edits_constructs() -> None:
    assert FakeSlackEdits().token


def _load_migration_by_suffix(suffix: str):
    matches = sorted(_versions_dir().glob(f"*{suffix}"))
    assert len(matches) == 1, f"expected 1 migration matching *{suffix}, got {matches}"
    path = matches[0]
    spec = importlib.util.spec_from_file_location(path.stem, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@pytest.fixture
def sqlite_engine():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    return engine


def _run(migration, name, engine):
    with engine.begin() as conn:
        with Operations.context(MigrationContext.configure(conn)):
            getattr(migration, name)()


def test_migration_round_trip_and_old_release_statements(sqlite_engine) -> None:
    base = _load_migration_by_suffix("_ping_queue.py")
    migration = _load_migration_by_suffix("_ping_queue_message_edits.py")
    _run(base, "upgrade", sqlite_engine)
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at) "
            "VALUES ('T1', 'C1', 'U1', '2027-01-02 12:00:00+00:00', '2027-01-02 13:00:00+00:00')"
        )

    _run(migration, "upgrade", sqlite_engine)

    columns = {
        c["name"] for c in inspect(sqlite_engine).get_columns("ping_queue", schema="fcm")
    }
    assert {"redraw_version", "redraw_requested_at"} <= columns
    with sqlite_engine.connect() as conn:
        row = conn.exec_driver_sql(
            "SELECT id, redraw_version, redraw_requested_at FROM fcm.ping_queue"
        ).one()
    assert row == (1, 0, None)
    tables = set(inspect(sqlite_engine).get_table_names(schema="fcm"))
    assert {"ping_queue_message_edit", "slack_edit_wait"} <= tables

    # The previous release's inserts and updates still work after the migration.
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at) "
            "VALUES ('T2', 'C2', 'U2', '2027-01-02 12:00:00+00:00', '2027-01-02 13:00:00+00:00')"
        )
        conn.exec_driver_sql(
            "UPDATE fcm.ping_queue SET slack_message_ts = '111.222' WHERE id = 1"
        )

    _run(migration, "downgrade", sqlite_engine)
    remaining = {
        c["name"] for c in inspect(sqlite_engine).get_columns("ping_queue", schema="fcm")
    }
    assert remaining.isdisjoint({"redraw_version", "redraw_requested_at"})


# ---------------------------------------------------------------------------
# Behaviour on real Postgres (two engines stand in for two processes)
# ---------------------------------------------------------------------------

BASE = datetime.datetime(2027, 1, 2, 12, 0, tzinfo=datetime.UTC)
TS = "1700000000.000100"
_RUNNING = PingQueueMessageEditOutcome.RUNNING.value
_ACCEPTED = PingQueueMessageEditOutcome.ACCEPTED.value
_UNKNOWN = PingQueueMessageEditOutcome.UNKNOWN.value


def _at(*, seconds: float = 0, minutes: float = 0, hours: float = 0) -> datetime.datetime:
    return BASE + datetime.timedelta(seconds=seconds, minutes=minutes, hours=hours)


def _as_utc(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when.astimezone(datetime.UTC)


class _ThreadEngineSessionManager:
    """Resolves its engine per thread, so each thread owns an engine like a process."""

    def __init__(self, session=None):
        self.should_close = session is None
        if session is None:
            engine = getattr(_PROCESS_ENGINE, "engine", None) or db_util.get_engine()
            session = Session(engine)
        self.session = session

    def __enter__(self):
        return self.session

    def __exit__(self, exc_type, exc_value, traceback):
        if self.should_close:
            self.session.close()


_PROCESS_ENGINE = threading.local()


def _process_call(engine, call):
    def run():
        _PROCESS_ENGINE.engine = engine
        try:
            return call()
        finally:
            _PROCESS_ENGINE.engine = None

    return run


@pytest.fixture
def process_engines(pg_engine, monkeypatch):
    """Two engines on the migrated Postgres database, one per simulated process."""
    second = create_engine(pg_engine.url, pool_pre_ping=True)
    monkeypatch.setitem(db_util.__GLOBALS, "engine", pg_engine)
    monkeypatch.setattr(
        ping_queue_edit_dal, "SessionManager", _ThreadEngineSessionManager
    )
    monkeypatch.setattr(ping_queue_dal, "SessionManager", _ThreadEngineSessionManager)
    try:
        yield pg_engine, second
    finally:
        second.dispose()


def _create_queued_message(
    engine,
    *,
    team_id: str = "T1",
    channel_id: str = "C1",
    message_ts: str = TS,
    title: str = "Test queue",
    now: datetime.datetime | None = None,
    close_at: datetime.datetime | None = None,
    closed: bool = False,
    closed_at: datetime.datetime | None = None,
    close_reason: str = "creator",
    changed: bool = True,
    posted: bool = True,
) -> int:
    now = now or BASE
    with Session(engine) as session:
        queue = PingQueue(
            slack_team_id=team_id,
            slack_channel_id=channel_id,
            creator_slack_user_id="UCREATOR",
            opened_at=now,
            close_at=close_at or (BASE + datetime.timedelta(hours=4)),
            slack_message_ts=message_ts if posted else None,
            title=title,
            closed_at=(closed_at or now) if closed else None,
            close_reason=close_reason if closed else None,
            redraw_version=1 if changed else 0,
            redraw_requested_at=now if changed else None,
        )
        session.add(queue)
        session.commit()
        session.refresh(queue)
        return queue.id


def _record_change(
    engine,
    queue_id: int,
    *,
    at: datetime.datetime | None = None,
    joined_user_id: str | None = None,
    closed_at: datetime.datetime | None = None,
    close_reason: str = "creator",
    reopen: bool = False,
    bumps: int = 1,
) -> None:
    """Simulates a caller's record change: bump version and requested_at together."""
    with Session(engine) as session:
        queue = session.get(PingQueue, queue_id)
        assert queue is not None
        for _ in range(bumps):
            bump_redraw_version(session, queue)
        if at is not None:
            queue.redraw_requested_at = at
        if reopen:
            queue.closed_at = None
            queue.close_reason = None
        if closed_at is not None:
            queue.closed_at = closed_at
            queue.close_reason = close_reason
        if joined_user_id is not None:
            session.add(
                PingQueueSignup(
                    queue_id=queue.id,
                    slack_team_id=queue.slack_team_id,
                    slack_user_id=joined_user_id,
                    signed_up_at=at or BASE,
                )
            )
        session.commit()


def _edits(engine, queue_id: int) -> list[PingQueueMessageEdit]:
    with Session(engine) as session:
        return list(
            session.exec(
                select(PingQueueMessageEdit)
                .where(PingQueueMessageEdit.queue_id == queue_id)
                .order_by(PingQueueMessageEdit.id)
            ).all()
        )


def _due_ids(now: datetime.datetime) -> list[int]:
    return [queue.id for queue in list_due_redraws(now)]


class _SlowFakeSlackEdits(FakeSlackEdits):
    def chat_update(self, **kwargs):
        result = super().chat_update(**kwargs)
        time.sleep(0.5)
        return result


class _MidEditChangeFake(FakeSlackEdits):
    def __init__(self, on_first_call) -> None:
        super().__init__()
        self._on_first_call = on_first_call

    def chat_update(self, **kwargs):
        result = super().chat_update(**kwargs)
        if len(self.calls) == 1:
            self._on_first_call()
        return result


def test_edit_client_uses_short_timeout_and_no_retries() -> None:
    original = queue_message_edits.WebClient(token="xoxb-test-token")
    client = queue_message_edits._edit_client(original)
    assert client is not original
    assert client.token == "xoxb-test-token"
    assert client.timeout == 10
    assert client.retry_handlers == []
    fake = FakeSlackEdits()
    assert queue_message_edits._edit_client(fake) is fake


def test_no_overlap_between_two_processes(process_engines) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(engine_a, title="No overlap")
    fake_a = _SlowFakeSlackEdits()
    fake_b = _SlowFakeSlackEdits()
    results = run_concurrently(
        _process_call(
            engine_a,
            lambda: redraw_queue_message(queue_id, fake_a, wait_seconds=0, now=BASE),
        ),
        _process_call(
            engine_b,
            lambda: redraw_queue_message(queue_id, fake_b, wait_seconds=0, now=BASE),
        ),
    )
    for result in results:
        assert not isinstance(result, BaseException), result
    assert sorted(r.value for r in results) == ["pending", "updated"]
    assert len(fake_a.calls) + len(fake_b.calls) == 1
    edits = _edits(engine_a, queue_id)
    assert [e.outcome for e in edits] == [_ACCEPTED]
    assert edits[0].drawn_version == 1


def test_edit_draws_record_read_after_claiming(process_engines, monkeypatch) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(engine_a, title="After claim")
    original_begin = queue_message_edits.begin_edit
    changed: list[int] = []

    def begin_then_change(queue_id_arg, session=None, *, now=None):
        edit = original_begin(queue_id_arg, session=session, now=now)
        if edit is not None and not changed:
            changed.append(edit.id)
            _record_change(
                engine_b, queue_id, at=now, joined_user_id="U_CLAIMED"
            )
        return edit

    monkeypatch.setattr(queue_message_edits, "begin_edit", begin_then_change)
    fake = FakeSlackEdits()
    assert redraw_queue_message(queue_id, fake, now=BASE) == RedrawResult.UPDATED
    assert changed
    assert len(fake.calls) == 1
    assert "U_CLAIMED" in (fake.message_text("C1", TS) or "")
    edits = _edits(engine_a, queue_id)
    assert [e.drawn_version for e in edits] == [2]


def test_message_never_goes_backwards_when_record_changes_mid_edit(
    process_engines,
) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(engine_a, title="Mid edit")
    changed: list[bool] = []

    def change_from_other_process() -> None:
        _record_change(
            engine_b,
            queue_id,
            at=_at(seconds=1),
            joined_user_id="U_NEW",
        )
        changed.append(True)

    fake = _MidEditChangeFake(change_from_other_process)
    assert redraw_queue_message(queue_id, fake, now=BASE) == RedrawResult.UPDATED
    assert changed
    assert len(fake.calls) == 2
    first_text = fake.calls[0].text or ""
    final_text = fake.message_text("C1", TS) or ""
    assert "U_NEW" not in first_text
    assert "U_NEW" in final_text
    assert "1 joined" in final_text
    edits = _edits(engine_a, queue_id)
    assert [e.outcome for e in edits] == [_ACCEPTED, _ACCEPTED]
    assert [e.drawn_version for e in edits] == [1, 2]


def test_unknown_edit_corrected_between_2_and_3_minutes_even_after_later_edit(
    process_engines,
) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(
        engine_a,
        title="Unknown correction",
        closed=True,
        closed_at=BASE,
        close_reason="creator",
    )
    fake = FakeSlackEdits()
    fake.script("timeout")
    assert redraw_queue_message(queue_id, fake, now=BASE) == RedrawResult.PENDING
    assert len(fake.calls) == 1
    assert _edits(engine_a, queue_id)[-1].outcome == _UNKNOWN
    assert _due_ids(_at(minutes=1)) == []

    _record_change(
        engine_b,
        queue_id,
        at=_at(seconds=30),
        joined_user_id="U_LATE",
        closed_at=_at(seconds=30),
        close_reason="creator",
    )
    fake.script("accept")
    assert (
        redraw_queue_message(queue_id, fake, now=_at(seconds=40))
        == RedrawResult.UPDATED
    )
    assert len(fake.calls) == 2
    assert "U_LATE" in (fake.message_text("C1", TS) or "")
    assert _due_ids(_at(seconds=119)) == []
    assert _due_ids(_at(minutes=2)) == [queue_id]

    fake.script("accept")
    run_due_queue_redraws(
        lambda team_id: fake if team_id == "T1" else None, _at(minutes=2)
    )
    assert len(fake.calls) == 3
    assert _due_ids(_at(minutes=2)) == []


def test_crash_after_claiming_stale_running_unblocks_and_is_corrected(
    process_engines,
) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(
        engine_a,
        title="Crash after claim",
        closed=True,
        closed_at=BASE,
        close_reason="creator",
    )
    edit = _process_call(engine_a, lambda: begin_edit(queue_id, now=BASE))()
    assert edit is not None
    assert edit.outcome == _RUNNING
    fake = FakeSlackEdits()

    blocked = _process_call(
        engine_b,
        lambda: redraw_queue_message(
            queue_id, fake, wait_seconds=0, now=_at(seconds=29)
        ),
    )()
    assert blocked == RedrawResult.PENDING
    assert fake.calls == []

    accepted = _process_call(
        engine_b,
        lambda: redraw_queue_message(
            queue_id, fake, wait_seconds=0, now=_at(seconds=31)
        ),
    )()
    assert accepted == RedrawResult.UPDATED
    assert len(fake.calls) == 1
    rows = _edits(engine_a, queue_id)
    assert [row.outcome for row in rows] == [_UNKNOWN, _ACCEPTED]
    assert rows[0].finished_at is not None

    assert _due_ids(_at(seconds=90)) == []
    assert _due_ids(_at(minutes=2)) == [queue_id]
    run_due_queue_redraws(
        lambda team_id: fake if team_id == "T1" else None, _at(minutes=2)
    )
    assert len(fake.calls) == 2
    assert _due_ids(_at(seconds=121)) == []


def test_429_retry_after_shared_across_workspace_only(process_engines) -> None:
    engine_a, _engine_b = process_engines
    queue_w1 = _create_queued_message(
        engine_a,
        team_id="T_WORK",
        channel_id="CW1",
        message_ts="ts-w1",
        title="Workspace one",
    )
    queue_w2 = _create_queued_message(
        engine_a,
        team_id="T_WORK",
        channel_id="CW2",
        message_ts="ts-w2",
        title="Workspace two",
    )
    queue_other = _create_queued_message(
        engine_a,
        team_id="T_OTHER",
        channel_id="CO1",
        message_ts="ts-o1",
        title="Other workspace",
    )
    fake_work = FakeSlackEdits()
    fake_other = FakeSlackEdits()
    fakes = {"T_WORK": fake_work, "T_OTHER": fake_other}
    fake_work.script("rate_limit", retry_after=45)

    assert redraw_queue_message(queue_w1, fake_work, now=BASE) == RedrawResult.PENDING
    assert len(fake_work.calls) == 1
    with Session(engine_a) as session:
        wait = session.get(SlackEditWait, "T_WORK")
        assert wait is not None
        assert _as_utc(wait.wait_until) == _at(seconds=45)

    # A later wait never shortens the workspace's existing wait.
    set_workspace_wait("T_WORK", _at(seconds=10))
    with Session(engine_a) as session:
        wait = session.get(SlackEditWait, "T_WORK")
        assert _as_utc(wait.wait_until) == _at(seconds=45)

    assert redraw_queue_message(queue_w2, fake_work, now=_at(seconds=30)) == RedrawResult.PENDING
    assert len(fake_work.calls) == 1
    assert _due_ids(_at(seconds=30)) == [queue_other]
    run_due_queue_redraws(lambda team_id: fakes.get(team_id), _at(seconds=30))
    assert len(fake_other.calls) == 1
    assert len(fake_work.calls) == 1
    assert _due_ids(_at(seconds=44)) == []
    due = _due_ids(_at(seconds=46))
    assert queue_w2 in due
    assert queue_w1 not in due
    assert (
        redraw_queue_message(queue_w2, fake_work, now=_at(seconds=46))
        == RedrawResult.UPDATED
    )
    assert len(fake_work.calls) == 2

    # A longer wait replaces it.
    set_workspace_wait("T_WORK", _at(seconds=120))
    with Session(engine_a) as session:
        wait = session.get(SlackEditWait, "T_WORK")
        assert _as_utc(wait.wait_until) == _at(seconds=120)


def test_closed_queue_retried_for_hour_then_one_error_and_stops(
    process_engines, caplog
) -> None:
    engine_a, _engine_b = process_engines
    queue_id = _create_queued_message(
        engine_a,
        title="Closed retry",
        closed=True,
        closed_at=BASE,
        close_reason="creator",
    )
    fake = FakeSlackEdits()
    fake.script("refuse", times=10)
    logger_name = queue_message_edits.logger.name

    with caplog.at_level(logging.WARNING, logger=logger_name):
        run_due_queue_redraws(lambda team_id: fake, _at(seconds=10))
        assert len(fake.calls) == 1
        assert queue_id not in _due_ids(_at(seconds=69))
        assert queue_id in _due_ids(_at(seconds=71))
        run_due_queue_redraws(lambda team_id: fake, _at(seconds=71))
        assert len(fake.calls) == 2
        run_due_queue_redraws(lambda team_id: fake, _at(minutes=30, seconds=1))
        assert len(fake.calls) == 3
        # After the hour the next due pass gives up without another Slack call.
        run_due_queue_redraws(lambda team_id: fake, _at(hours=1, seconds=1))
        assert len(fake.calls) == 3
        run_due_queue_redraws(lambda team_id: fake, _at(hours=1, seconds=100))
        assert len(fake.calls) == 3
        assert queue_id not in _due_ids(_at(hours=1, seconds=100))

    records = [r for r in caplog.records if r.name == logger_name]
    warnings = [r for r in records if r.levelno == logging.WARNING]
    errors = [r for r in records if r.levelno == logging.ERROR]
    assert len(warnings) == 3
    assert all(
        str(queue_id) in r.getMessage() and "reason=" in r.getMessage()
        for r in warnings
    )
    assert len(errors) == 1
    assert str(queue_id) in errors[0].getMessage()
    assert "reason" in errors[0].getMessage()

    rows = _edits(engine_a, queue_id)
    assert rows[-1].outcome == PingQueueMessageEditOutcome.REFUSED.value
    assert rows[-1].drawn_version == 1


def test_never_posted_and_old_closed_skipped_but_button_updates_old(
    process_engines,
) -> None:
    engine_a, _engine_b = process_engines
    never = _create_queued_message(
        engine_a, title="Never posted", message_ts="ts-never", posted=False
    )
    old = _create_queued_message(
        engine_a,
        title="Old closed",
        message_ts="ts-old",
        changed=False,
        closed=True,
        closed_at=BASE,
        close_reason="creator",
    )
    fake = FakeSlackEdits()
    assert _due_ids(_at(seconds=10)) == []
    run_due_queue_redraws(lambda team_id: fake, _at(seconds=10))
    assert fake.calls == []
    assert (
        redraw_queue_message(never, fake, now=_at(seconds=10))
        == RedrawResult.NOT_POSTED
    )
    assert fake.calls == []
    assert (
        redraw_queue_message(old, fake, force=True, now=_at(seconds=10))
        == RedrawResult.UPDATED
    )
    assert len(fake.calls) == 1
    assert fake.message_text("C1", "ts-old") is not None
    assert _due_ids(_at(seconds=10)) == []


def test_reopened_and_reclosed_queue_gets_new_final_redraw(
    process_engines, caplog
) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(
        engine_a,
        title="Reopen and close",
        closed=True,
        closed_at=BASE,
        close_reason="creator",
    )
    fake = FakeSlackEdits()
    fake.script("refuse", times=1)
    with caplog.at_level(logging.WARNING, logger=queue_message_edits.logger.name):
        run_due_queue_redraws(lambda team_id: fake, _at(seconds=10))
        run_due_queue_redraws(lambda team_id: fake, _at(hours=1, seconds=1))
    assert len(fake.calls) == 1
    assert queue_id not in _due_ids(_at(hours=1, seconds=2))

    # Reopen and close again later; the record changes so a new redraw is due.
    _record_change(
        engine_b,
        queue_id,
        at=_at(hours=2),
        closed_at=_at(hours=2),
        close_reason="creator",
        reopen=True,
        bumps=2,
    )
    assert _due_ids(_at(hours=2, seconds=10)) == [queue_id]
    run_due_queue_redraws(lambda team_id: fake, _at(hours=2, seconds=10))
    assert len(fake.calls) == 2
    assert _due_ids(_at(hours=2, seconds=11)) == []


def test_people_changes_come_before_countdown_refreshes(process_engines) -> None:
    engine_a, _engine_b = process_engines
    countdown_id = _create_queued_message(
        engine_a, title="Countdown", message_ts="ts-countdown"
    )
    change_id = _create_queued_message(
        engine_a, title="Change", message_ts="ts-change"
    )
    fake = FakeSlackEdits()
    assert (
        redraw_queue_message(countdown_id, fake, now=BASE) == RedrawResult.UPDATED
    )
    _record_change(engine_a, change_id, at=_at(seconds=5))
    due = list_due_redraws(_at(minutes=1, seconds=5))
    assert [queue.id for queue in due] == [change_id, countdown_id]


def test_force_redraws_unchanged_queue_and_plain_skips(process_engines) -> None:
    engine_a, _engine_b = process_engines
    queue_id = _create_queued_message(engine_a, title="Force")
    fake = FakeSlackEdits()
    assert redraw_queue_message(queue_id, fake, now=BASE) == RedrawResult.UPDATED
    assert len(fake.calls) == 1
    assert redraw_queue_message(queue_id, fake, now=BASE) == RedrawResult.UPDATED
    assert len(fake.calls) == 1
    assert (
        redraw_queue_message(queue_id, fake, force=True, now=BASE)
        == RedrawResult.UPDATED
    )
    assert len(fake.calls) == 2


def test_one_failing_queue_does_not_stop_rest(process_engines) -> None:
    engine_a, _engine_b = process_engines
    first = _create_queued_message(
        engine_a, title="Fails", message_ts="ts-fail"
    )
    second = _create_queued_message(
        engine_a, title="Succeeds", message_ts="ts-ok"
    )
    fake = FakeSlackEdits()
    fake.script("refuse", times=1)
    run_due_queue_redraws(lambda team_id: fake, _at(seconds=10))
    assert len(fake.calls) == 2
    assert fake.message_text("C1", "ts-fail") is None
    assert fake.message_text("C1", "ts-ok") is not None
    assert [q.id for q in list_due_redraws(_at(minutes=1, seconds=11))] == [
        first,
        second,
    ]


def test_bump_redraw_version_raises_version_and_stamps_requested_at(
    process_engines,
) -> None:
    engine_a, engine_b = process_engines
    queue_id = _create_queued_message(engine_a, title="Bump", changed=False)
    with Session(engine_a) as session:
        queue = session.get(PingQueue, queue_id)
        assert queue.redraw_version == 0
        assert queue.redraw_requested_at is None
        bump_redraw_version(session, queue)
        assert queue.redraw_version == 1
        assert queue.redraw_requested_at is not None
        with Session(engine_b) as other:
            assert other.get(PingQueue, queue_id).redraw_version == 0
        session.commit()
    with Session(engine_a) as session:
        queue = session.get(PingQueue, queue_id)
        bump_redraw_version(session, queue)
        session.commit()
    with Session(engine_b) as session:
        stored = session.get(PingQueue, queue_id)
        assert stored.redraw_version == 2
        assert stored.redraw_requested_at is not None


def test_list_due_deletes_edits_older_than_a_day(process_engines) -> None:
    engine_a, _engine_b = process_engines
    queue_id = _create_queued_message(engine_a, title="Retention", changed=False)
    old_edit = begin_edit(queue_id, now=BASE)
    assert old_edit is not None
    finish_edit(old_edit.id, PingQueueMessageEditOutcome.ACCEPTED, drawn_version=0, now=BASE)
    recent_edit = begin_edit(queue_id, now=_at(hours=23))
    assert recent_edit is not None
    finish_edit(
        recent_edit.id,
        PingQueueMessageEditOutcome.ACCEPTED,
        drawn_version=0,
        now=_at(hours=23),
    )
    list_due_redraws(_at(hours=25))
    remaining = [edit.id for edit in _edits(engine_a, queue_id)]
    assert old_edit.id not in remaining
    assert recent_edit.id in remaining


def test_previous_release_insert_and_update_statements_still_work(pg_engine) -> None:
    with pg_engine.begin() as connection:
        connection.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at) "
            "VALUES ('TW', 'CW', 'UW', '2027-01-02 12:00:00+00:00', "
            "'2027-01-02 13:00:00+00:00')"
        )
        row = connection.exec_driver_sql(
            "SELECT id, redraw_version, redraw_requested_at FROM fcm.ping_queue "
            "WHERE slack_team_id = 'TW'"
        ).one()
        assert row[1] == 0
        assert row[2] is None
        connection.exec_driver_sql(
            "UPDATE fcm.ping_queue SET slack_message_ts = '111.222', "
            "closed_at = '2027-01-02 12:30:00+00:00', close_reason = 'creator' "
            "WHERE slack_team_id = 'TW'"
        )
        updated = connection.exec_driver_sql(
            "SELECT slack_message_ts, close_reason, redraw_version "
            "FROM fcm.ping_queue WHERE slack_team_id = 'TW'"
        ).one()
        assert tuple(updated) == ("111.222", "creator", 0)

"""Ordered, rate-aware ping queue message edits.

Scaffold: single migration head, model fields and the shared module's public
names. Behaviour runs on real Postgres in the Implementation and Testing lanes.
"""

import datetime
import importlib.util
import os
from pathlib import Path

import pytest
from alembic.operations import Operations
from alembic.runtime.migration import MigrationContext
from alembic.script import ScriptDirectory
from sqlalchemy import event, inspect
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueMessageEdit,
    PingQueueMessageEditOutcome,
    SlackEditWait,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_message_edits import (
    RedrawResult,
)
from friendly_computing_machine.tests.ping.fake_slack_edits import FakeSlackEdits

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

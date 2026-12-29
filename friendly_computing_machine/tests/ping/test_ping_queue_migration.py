"""The ping_queue capacity/re-ping migration round-trips and preserves existing rows.

The single Alembic head is derived from the script directory rather than pinned.
Upgrade and downgrade run through Alembic's real Operations machinery against an
in-memory SQLite DB with the `fcm` schema.
"""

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

_VERSIONS_REL = "friendly_computing_machine/src/migrations/versions"
_BASE_TABLE_SUFFIX = "_ping_queue.py"
_CAPACITY_REPING_SUFFIX = "_ping_queue_capacity_reping.py"
_NEW_COLUMNS = {"capacity", "repinged_at", "repinged_by_slack_user_id"}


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


def _load_migration_by_suffix(suffix: str):
    matches = sorted(_versions_dir().glob(f"*{suffix}"))
    assert len(matches) == 1, f"expected 1 migration matching *{suffix}, got {matches}"
    path = matches[0]
    spec = importlib.util.spec_from_file_location(path.stem, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@pytest.fixture(scope="module")
def base_ping_queue_migration():
    return _load_migration_by_suffix(_BASE_TABLE_SUFFIX)


@pytest.fixture(scope="module")
def capacity_reping_migration():
    return _load_migration_by_suffix(_CAPACITY_REPING_SUFFIX)


@pytest.fixture
def engine():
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


def test_single_alembic_head_includes_capacity_reping(capacity_reping_migration):
    script = ScriptDirectory(str(_versions_dir().parent))
    heads = script.get_heads()
    assert len(heads) == 1

    head_rev = script.get_revision(heads[0])
    assert head_rev is not None

    rev = script.get_revision(capacity_reping_migration.revision)
    assert rev is not None
    assert rev.down_revision is not None
    assert script.get_revision(rev.down_revision) is not None

    # Confirm the capacity/re-ping revision is reachable from the derived head.
    ancestors = {r.revision for r in script.iterate_revisions(heads[0], "base")}
    assert capacity_reping_migration.revision in ancestors


def test_ping_queue_capacity_reping_round_trip(
    base_ping_queue_migration, capacity_reping_migration, engine
):
    _run(base_ping_queue_migration, "upgrade", engine)

    with engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at) "
            "VALUES ('T1', 'C1', 'U1', '2026-12-29 12:00:00+00:00', '2026-12-29 13:00:00+00:00')"
        )

    _run(capacity_reping_migration, "upgrade", engine)

    columns = {
        c["name"]: c for c in inspect(engine).get_columns("ping_queue", schema="fcm")
    }
    assert _NEW_COLUMNS <= set(columns)
    for col_name in _NEW_COLUMNS:
        assert columns[col_name]["nullable"] is True

    with engine.connect() as conn:
        row = conn.exec_driver_sql(
            "SELECT slack_team_id, capacity, repinged_at, repinged_by_slack_user_id "
            "FROM fcm.ping_queue WHERE slack_channel_id = 'C1'"
        ).one()
    assert row == ("T1", None, None, None)

    with engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at, "
            "capacity, repinged_at, repinged_by_slack_user_id) "
            "VALUES ('T1', 'C2', 'U2', '2026-12-29 12:00:00+00:00', '2026-12-29 13:00:00+00:00', "
            "4, '2026-12-29 13:05:00+00:00', 'U2')"
        )
    with engine.connect() as conn:
        new_row = conn.exec_driver_sql(
            "SELECT capacity, repinged_at, repinged_by_slack_user_id "
            "FROM fcm.ping_queue WHERE slack_channel_id = 'C2'"
        ).one()
    assert new_row[0] == 4
    assert new_row[1] is not None
    assert new_row[2] == "U2"

    _run(capacity_reping_migration, "downgrade", engine)

    downgraded_columns = {
        c["name"] for c in inspect(engine).get_columns("ping_queue", schema="fcm")
    }
    assert downgraded_columns.isdisjoint(_NEW_COLUMNS)

    with engine.connect() as conn:
        remaining = conn.exec_driver_sql(
            "SELECT slack_channel_id FROM fcm.ping_queue ORDER BY slack_channel_id"
        ).scalars().all()
    assert remaining == ["C1", "C2"]


def test_ping_queue_model_capacity_and_reping_columns():
    import datetime

    from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
        PingQueue,
    )

    table = PingQueue.__table__
    for col_name in _NEW_COLUMNS:
        assert col_name in table.c
        assert table.c[col_name].nullable is True
    assert table.c["repinged_at"].type.timezone is True

    now = datetime.datetime(2026, 12, 29, 12, 0, tzinfo=datetime.timezone.utc)
    queue = PingQueue(
        slack_team_id="T1",
        slack_channel_id="C1",
        creator_slack_user_id="U1",
        opened_at=now,
        close_at=now + datetime.timedelta(hours=1),
    )
    assert queue.capacity is None
    assert queue.repinged_at is None
    assert queue.repinged_by_slack_user_id is None


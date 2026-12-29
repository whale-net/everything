"""The ping_group migration chains after the slackuser profile head and round-trips.

The parent is asserted and the head is derived from the alembic script
directory. Upgrade and downgrade run through alembic's real Operations
machinery against an in-memory SQLite DB with the `fcm` schema.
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

REVISION = "6f08fbd4bbfe"
PARENT = "9b2d5f7e1c48"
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


@pytest.fixture(scope="module")
def migration():
    matches = sorted(_versions_dir().glob(f"*{REVISION}*.py"))
    assert len(matches) == 1
    spec = importlib.util.spec_from_file_location("ping_group_migration", matches[0])
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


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


def test_ping_group_migration_round_trip(migration, engine):
    script = ScriptDirectory(str(_versions_dir().parent))
    assert len(script.get_heads()) == 1
    assert script.get_revision(REVISION).down_revision == PARENT

    _run(migration, "upgrade", engine)
    inspector = inspect(engine)
    assert "ping_group" in inspector.get_table_names(schema="fcm")
    columns = {c["name"] for c in inspector.get_columns("ping_group", schema="fcm")}
    assert {
        "id",
        "name",
        "slack_team_id",
        "created_by_slack_user_id",
        "created_at",
        "deleted_at",
        "deleted_by_slack_user_id",
    } <= columns
    # SQLite reflection skips expression indexes, so read the definition directly.
    with engine.connect() as conn:
        live_name_index = conn.exec_driver_sql(
            "SELECT sql FROM fcm.sqlite_master "
            "WHERE type = 'index' AND name = 'uq_ping_group_live_name'"
        ).scalar_one()
    assert "UNIQUE" in live_name_index
    assert "deleted_at IS NULL" in live_name_index

    _run(migration, "downgrade", engine)
    assert "ping_group" not in inspect(engine).get_table_names(schema="fcm")

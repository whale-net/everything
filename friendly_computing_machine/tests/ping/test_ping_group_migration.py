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
from sqlalchemy.exc import IntegrityError
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

REVISION = "6f08fbd4bbfe"
PARENT = "9b2d5f7e1c48"
TEAM_SCOPED_INDEX_REVISION = "e6a0b3c4d5f7"
TEAM_SCOPED_INDEX_PARENT = "d5f9a2b3c4e6"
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


def _load_migration(revision: str):
    matches = sorted(_versions_dir().glob(f"*{revision}*.py"))
    assert len(matches) == 1
    spec = importlib.util.spec_from_file_location(f"migration_{revision}", matches[0])
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@pytest.fixture(scope="module")
def migration():
    return _load_migration(REVISION)


@pytest.fixture(scope="module")
def team_scoped_index_migration():
    return _load_migration(TEAM_SCOPED_INDEX_REVISION)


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


def test_ping_group_live_name_by_team_migration_round_trip(
    migration, team_scoped_index_migration, engine
):
    script = ScriptDirectory(str(_versions_dir().parent))
    heads = script.get_heads()
    assert len(heads) == 1
    head_rev = script.get_revision(heads[0])
    assert head_rev is not None
    assert script.get_revision(TEAM_SCOPED_INDEX_REVISION).down_revision == (
        TEAM_SCOPED_INDEX_PARENT
    )

    _run(migration, "upgrade", engine)
    _run(team_scoped_index_migration, "upgrade", engine)

    with engine.connect() as conn:
        live_name_index = conn.exec_driver_sql(
            "SELECT sql FROM fcm.sqlite_master "
            "WHERE type = 'index' AND name = 'uq_ping_group_live_name'"
        ).scalar_one()
    assert "UNIQUE" in live_name_index
    assert "slack_team_id" in live_name_index
    assert "lower(name)" in live_name_index
    assert "deleted_at IS NULL" in live_name_index

    with engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_group (name, slack_team_id, created_by_slack_user_id) "
            "VALUES ('crew', 'T_AAA', 'U1')"
        )
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_group (name, slack_team_id, created_by_slack_user_id) "
            "VALUES ('crew', 'T_BBB', 'U2')"
        )

    with pytest.raises(IntegrityError):
        with engine.begin() as conn:
            conn.exec_driver_sql(
                "INSERT INTO fcm.ping_group (name, slack_team_id, created_by_slack_user_id) "
                "VALUES ('CREW', 'T_AAA', 'U3')"
            )

    with engine.begin() as conn:
        conn.exec_driver_sql("DELETE FROM fcm.ping_group")

    _run(team_scoped_index_migration, "downgrade", engine)
    with engine.connect() as conn:
        downgraded_index = conn.exec_driver_sql(
            "SELECT sql FROM fcm.sqlite_master "
            "WHERE type = 'index' AND name = 'uq_ping_group_live_name'"
        ).scalar_one()
    assert "UNIQUE" in downgraded_index
    assert "slack_team_id" not in downgraded_index
    assert "lower(name)" in downgraded_index
    assert "deleted_at IS NULL" in downgraded_index

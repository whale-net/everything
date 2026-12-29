"""The slack installation migration chains from head 9f3a7c1e2b4d and round-trips."""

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

REVISION = "c4e8f1a2b3d5"
PARENT = "9f3a7c1e2b4d"
TABLES = frozenset({"slackinstallation", "slackoauthstate"})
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
    spec = importlib.util.spec_from_file_location(
        "slack_installation_migration", matches[0]
    )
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


def test_chain_has_one_head_and_correct_parent():
    script = ScriptDirectory(str(_versions_dir().parent))
    assert len(script.get_heads()) == 1
    assert script.get_revision(REVISION).down_revision == PARENT


def test_upgrade_creates_tables_and_indexes(migration, engine):
    _run(migration, "upgrade", engine)
    inspector = inspect(engine)
    assert TABLES <= set(inspector.get_table_names(schema="fcm"))

    install_cols = {
        c["name"] for c in inspector.get_columns("slackinstallation", schema="fcm")
    }
    assert {
        "id",
        "team_id",
        "enterprise_id",
        "bot_token_enc",
        "bot_user_id",
        "bot_scopes",
        "installed_at",
        "active",
    } <= install_cols

    install_indexes = {
        i["name"]: i
        for i in inspector.get_indexes("slackinstallation", schema="fcm")
    }
    assert install_indexes["ix_fcm_slackinstallation_team_id"]["unique"]

    state_cols = {
        c["name"] for c in inspector.get_columns("slackoauthstate", schema="fcm")
    }
    assert {"id", "state", "created_at", "expires_at"} <= state_cols

    state_indexes = {
        i["name"]: i for i in inspector.get_indexes("slackoauthstate", schema="fcm")
    }
    assert state_indexes["ix_fcm_slackoauthstate_state"]["unique"]


def test_downgrade_removes_tables(migration, engine):
    _run(migration, "upgrade", engine)
    _run(migration, "downgrade", engine)
    assert not (TABLES & set(inspect(engine).get_table_names(schema="fcm")))

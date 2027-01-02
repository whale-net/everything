"""Agent join/decline DAL: migration head, model fields and public names.

Scaffold: single migration head, model defaults and the shared modules'
public names. Database behaviour runs on real Postgres in the Implementation
and Testing lanes.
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
from sqlalchemy.exc import IntegrityError
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

from friendly_computing_machine.src.friendly_computing_machine.db.dal.queue_answer_dal import (
    AnswerCode,
    AnswerResult,
    agent_decline,
    agent_join,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueueSignup,
    QueueToolCall,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.answer_limits import (
    MAX_ARRIVAL_MINUTES,
    MAX_NOTE_LENGTH,
    MIN_ARRIVAL_MINUTES,
    Arrival,
    ArrivalLimit,
    ArrivalRefused,
    validate_arrival,
)

REVISION = "e2f4a6b8c0d1"
PARENT = "d9e1f3a5c7b2"
_VERSIONS_REL = "friendly_computing_machine/src/migrations/versions"
_TOOL_CALL_COLUMNS = {
    "id",
    "tool",
    "keycloak_iss",
    "keycloak_sub",
    "idempotency_key",
    "inputs_hash",
    "queue_id",
    "result",
    "created_at",
}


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


def test_chain_has_one_head_and_correct_parent() -> None:
    script = ScriptDirectory(str(_versions_dir().parent))
    assert len(script.get_heads()) == 1
    assert script.get_revision(REVISION).down_revision == PARENT


def test_limits_and_public_names() -> None:
    assert MIN_ARRIVAL_MINUTES == 1
    assert MAX_ARRIVAL_MINUTES == 180
    assert MAX_NOTE_LENGTH == 120
    assert [limit.value for limit in ArrivalLimit] == [
        "arrival_minutes",
        "note_requires_arrival",
        "note_line_break",
        "note_too_long",
    ]
    assert Arrival(minutes=15, note=None).note is None
    assert ArrivalRefused(
        code=ArrivalLimit.MINUTES, text="Enter a whole number from 1 to 180."
    ).code == ArrivalLimit.MINUTES
    assert callable(validate_arrival)
    assert callable(agent_join)
    assert callable(agent_decline)


def test_answer_codes_and_result_defaults() -> None:
    assert [code.value for code in AnswerCode] == [
        "ok",
        "queue_full",
        "queue_closed",
        "opener_takes_no_place",
        "already_joined",
        "already_declined",
        "too_late_to_leave",
        "key_reused",
        "unconfirmed",
    ]
    result = AnswerResult(code=AnswerCode.OK)
    assert result.places_left is None
    assert result.gave_up_place is False
    assert result.queue_filled is False
    assert result.queue_reopened is False


def test_model_fields() -> None:
    now = datetime.datetime(2027, 1, 2, 12, 0, tzinfo=datetime.UTC)
    signup = PingQueueSignup(
        queue_id=1,
        slack_team_id="T1",
        slack_user_id="U1",
        signed_up_at=now,
    )
    assert signup.eta_note_plain is False
    assert "eta_note_plain" in PingQueueSignup.__table__.c

    assert _TOOL_CALL_COLUMNS <= set(QueueToolCall.__table__.c.keys())
    unique = {
        tuple(sorted(constraint.columns.keys()))
        for constraint in QueueToolCall.__table__.constraints
        if constraint.name == "uq_queue_tool_call_key"
    }
    assert unique == {
        ("idempotency_key", "keycloak_iss", "keycloak_sub", "tool")
    }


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


def test_migration_round_trip_and_old_release_insert(sqlite_engine) -> None:
    base = _load_migration_by_suffix("_ping_queue.py")
    migration = _load_migration_by_suffix("_queue_answer_tool_call.py")
    _run(base, "upgrade", sqlite_engine)
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at) "
            "VALUES ('T1', 'C1', 'U1', '2027-01-02 12:00:00+00:00', '2027-01-02 13:00:00+00:00')"
        )
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue_signup "
            "(queue_id, slack_team_id, slack_user_id, signed_up_at) "
            "VALUES (1, 'T1', 'U1', '2027-01-02 12:05:00+00:00')"
        )

    _run(migration, "upgrade", sqlite_engine)

    columns = {
        c["name"]: c
        for c in inspect(sqlite_engine).get_columns(
            "ping_queue_signup", schema="fcm"
        )
    }
    assert "eta_note_plain" in columns
    assert columns["eta_note_plain"]["nullable"] is False
    with sqlite_engine.connect() as conn:
        row = conn.exec_driver_sql(
            "SELECT eta_note_plain FROM fcm.ping_queue_signup WHERE slack_user_id = 'U1'"
        ).one()
    assert row[0] == 0

    # An old release's INSERT without the new column still works.
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue_signup "
            "(queue_id, slack_team_id, slack_user_id, signed_up_at) "
            "VALUES (1, 'T1', 'U2', '2027-01-02 12:06:00+00:00')"
        )
    with sqlite_engine.connect() as conn:
        plain = conn.exec_driver_sql(
            "SELECT eta_note_plain FROM fcm.ping_queue_signup WHERE slack_user_id = 'U2'"
        ).one()[0]
    assert plain == 0

    tool_columns = {
        c["name"]
        for c in inspect(sqlite_engine).get_columns("queue_tool_call", schema="fcm")
    }
    assert _TOOL_CALL_COLUMNS <= tool_columns
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.queue_tool_call "
            "(tool, keycloak_iss, keycloak_sub, idempotency_key, inputs_hash, queue_id, result) "
            "VALUES ('join_queue', 'iss', 'sub', 'key-1', 'hash-1', 1, '{\"code\": \"ok\"}')"
        )
    with pytest.raises(IntegrityError):
        with sqlite_engine.begin() as conn:
            conn.exec_driver_sql(
                "INSERT INTO fcm.queue_tool_call "
                "(tool, keycloak_iss, keycloak_sub, idempotency_key, inputs_hash, queue_id, result) "
                "VALUES ('join_queue', 'iss', 'sub', 'key-1', 'hash-2', 1, '{}')"
            )

    _run(migration, "downgrade", sqlite_engine)
    remaining = {
        c["name"]
        for c in inspect(sqlite_engine).get_columns(
            "ping_queue_signup", schema="fcm"
        )
    }
    assert "eta_note_plain" not in remaining
    assert "queue_tool_call" not in set(
        inspect(sqlite_engine).get_table_names(schema="fcm")
    )

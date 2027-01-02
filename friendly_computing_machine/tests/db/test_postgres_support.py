"""Real-Postgres helpers: env contract, migrations to head, row locks, runner.

Database-backed tests skip unless FCM_TEST_POSTGRES_URL is set, and fail when
FCM_TEST_POSTGRES_REQUIRED=1. Row locks are only proved on a real server:
SQLite ignores SELECT ... FOR UPDATE.
"""

import threading
import time

import pytest
from alembic.script import ScriptDirectory
from sqlalchemy import text

from friendly_computing_machine.tests import postgres_support

# pytest only finds fixtures in test modules or conftest; import the one used here.
from friendly_computing_machine.tests.postgres_support import pg_engine  # noqa: F401

_LOCK_HOLD_SECONDS = 0.5


def test_postgres_env_contract_names_are_fixed():
    assert postgres_support.POSTGRES_URL_ENV == "FCM_TEST_POSTGRES_URL"
    assert postgres_support.POSTGRES_REQUIRED_ENV == "FCM_TEST_POSTGRES_REQUIRED"


def test_postgres_unset_url_skips(monkeypatch):
    monkeypatch.delenv(postgres_support.POSTGRES_URL_ENV, raising=False)
    monkeypatch.delenv(postgres_support.POSTGRES_REQUIRED_ENV, raising=False)
    with pytest.raises(pytest.skip.Exception):
        postgres_support.postgres_url_or_skip()


def test_postgres_unset_url_fails_when_required(monkeypatch):
    monkeypatch.delenv(postgres_support.POSTGRES_URL_ENV, raising=False)
    monkeypatch.setenv(postgres_support.POSTGRES_REQUIRED_ENV, "1")
    with pytest.raises(pytest.fail.Exception):
        postgres_support.postgres_url_or_skip()


def _script_head() -> str:
    script = ScriptDirectory.from_config(postgres_support._alembic_config())
    heads = script.get_heads()
    assert len(heads) == 1, f"expected a single Alembic head, got {heads}"
    return heads[0]


def _script_parent(revision: str) -> str:
    script = ScriptDirectory.from_config(postgres_support._alembic_config())
    parent = script.get_revision(revision).down_revision
    assert isinstance(parent, str), f"expected one parent for {revision}"
    return parent


def _recorded_versions(engine) -> list[str]:
    with engine.connect() as connection:
        rows = connection.execute(text("SELECT version_num FROM alembic_version"))
        return [row[0] for row in rows]


def test_postgres_empty_database_migrates_to_head(pg_engine):
    assert _recorded_versions(pg_engine) == [_script_head()]


def test_postgres_migrated_engine_stops_at_named_revision():
    with postgres_support.migrated_engine(None) as head_engine:
        head = _script_head()
        assert _recorded_versions(head_engine) == [head]

    parent = _script_parent(head)
    with postgres_support.migrated_engine(parent) as parent_engine:
        assert _recorded_versions(parent_engine) == [parent]


def test_postgres_row_lock_makes_second_for_update_wait(pg_engine):
    with pg_engine.begin() as connection:
        connection.execute(
            text(
                "CREATE TABLE pg_support_lock_probe ("
                "id integer PRIMARY KEY, hits integer NOT NULL DEFAULT 0)"
            )
        )
        connection.execute(text("INSERT INTO pg_support_lock_probe (id) VALUES (1)"))

    def bump_under_lock() -> tuple[float, float]:
        with pg_engine.begin() as connection:
            connection.execute(
                text(
                    "SELECT hits FROM pg_support_lock_probe "
                    "WHERE id = 1 FOR UPDATE"
                )
            )
            acquired = time.monotonic()
            time.sleep(_LOCK_HOLD_SECONDS)
            connection.execute(
                text("UPDATE pg_support_lock_probe SET hits = hits + 1 WHERE id = 1")
            )
            released_at = time.monotonic()
        return acquired, released_at

    first, second = postgres_support.run_concurrently(bump_under_lock, bump_under_lock)
    for result in (first, second):
        assert not isinstance(result, BaseException), result

    # The holder that got the lock second can only acquire after the first
    # holder's transaction has committed and released the row.
    earlier, later = sorted((first, second))
    assert later[0] >= earlier[1], (earlier, later)

    with pg_engine.connect() as connection:
        hits = connection.execute(
            text("SELECT hits FROM pg_support_lock_probe WHERE id = 1")
        ).scalar_one()
    assert hits == 2


def test_postgres_run_concurrently_starts_callables_together():
    a_started = threading.Event()
    b_started = threading.Event()

    def a() -> bool:
        a_started.set()
        return b_started.wait(5)

    def b() -> bool:
        b_started.set()
        return a_started.wait(5)

    assert postgres_support.run_concurrently(a, b) == [True, True]


def test_postgres_run_concurrently_keeps_order_and_captures_errors():
    def boom() -> None:
        raise ValueError("probe failure")

    results = postgres_support.run_concurrently(lambda: 1, boom, lambda: 3)
    assert results[0] == 1
    assert isinstance(results[1], ValueError)
    assert results[2] == 3


def test_postgres_run_concurrently_reports_timeout():
    release = threading.Event()
    try:
        results = postgres_support.run_concurrently(release.wait, timeout=0.2)
    finally:
        release.set()
    assert isinstance(results[0], TimeoutError)

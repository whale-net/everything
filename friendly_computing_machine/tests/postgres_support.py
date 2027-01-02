"""Real-Postgres fixtures for FCM tests.

FCM_TEST_POSTGRES_URL is a superuser URL on a throwaway Postgres server. Each
fixture creates its own database on that server and drops it afterwards.
Tests skip when the variable is unset, unless FCM_TEST_POSTGRES_REQUIRED=1,
in which case they fail instead.
"""

import contextlib
import os
import threading
import uuid
from collections.abc import Callable, Iterator
from pathlib import Path
from typing import Any

import alembic.command
import alembic.config
import pytest
from sqlalchemy import Engine, create_engine, make_url

POSTGRES_URL_ENV = "FCM_TEST_POSTGRES_URL"
POSTGRES_REQUIRED_ENV = "FCM_TEST_POSTGRES_REQUIRED"

_MIGRATIONS_REL = "friendly_computing_machine/src/migrations"
_MAINTENANCE_DATABASE = "postgres"


def postgres_url_or_skip() -> str:
    """Returns the server URL, or skips the test (fails when required)."""
    url = os.environ.get(POSTGRES_URL_ENV, "")
    if url:
        return url
    message = f"{POSTGRES_URL_ENV} is not set"
    if os.environ.get(POSTGRES_REQUIRED_ENV) == "1":
        pytest.fail(message)
    pytest.skip(message)


def _migrations_dir() -> Path:
    candidates = []
    runfiles = os.environ.get("TEST_SRCDIR")
    if runfiles:
        candidates.append(
            Path(runfiles, os.environ.get("TEST_WORKSPACE", ""), _MIGRATIONS_REL)
        )
    candidates.extend(
        parent / _MIGRATIONS_REL for parent in Path(__file__).resolve().parents
    )
    for candidate in candidates:
        if (candidate / "env.py").is_file():
            return candidate
    raise RuntimeError(f"could not locate {_MIGRATIONS_REL}/env.py")


def _alembic_config() -> alembic.config.Config:
    # Built directly: create_alembic_config writes a template into the migrations dir.
    config = alembic.config.Config()
    config.set_main_option("script_location", str(_migrations_dir()))
    config.set_main_option("version_table_schema", "public")
    return config


@contextlib.contextmanager
def migrated_engine(revision: str | None = None) -> Iterator[Engine]:
    """Yields an engine on a fresh database migrated to revision (head if None)."""
    server_url = make_url(postgres_url_or_skip())
    name = f"fcm_test_{uuid.uuid4().hex}"
    admin = create_engine(
        server_url.set(database=_MAINTENANCE_DATABASE), isolation_level="AUTOCOMMIT"
    )
    try:
        with admin.connect() as connection:
            connection.exec_driver_sql(f'CREATE DATABASE "{name}"')
        engine = create_engine(server_url.set(database=name), pool_pre_ping=True)
        try:
            config = _alembic_config()
            with engine.begin() as connection:
                config.attributes["connection"] = connection
                alembic.command.upgrade(config, revision or "head")
            yield engine
        finally:
            engine.dispose()
            with admin.connect() as connection:
                connection.exec_driver_sql(
                    f'DROP DATABASE IF EXISTS "{name}" WITH (FORCE)'
                )
    finally:
        admin.dispose()


@pytest.fixture
def pg_engine() -> Iterator[Engine]:
    """Fresh database migrated to the Alembic head."""
    with migrated_engine() as engine:
        yield engine


def run_concurrently(
    *callables: Callable[[], Any], timeout: float = 30.0
) -> list[Any]:
    """Starts callables together on separate connections; returns results or exceptions."""
    start = threading.Barrier(len(callables), timeout=timeout)
    results: list[Any] = [None] * len(callables)

    def run(index: int, call: Callable[[], Any]) -> None:
        try:
            start.wait()
            results[index] = call()
        except BaseException as exc:
            results[index] = exc

    threads = [
        threading.Thread(target=run, args=(index, call), daemon=True)
        for index, call in enumerate(callables)
    ]
    for thread in threads:
        thread.start()
    for index, thread in enumerate(threads):
        thread.join(timeout)
        if thread.is_alive():
            results[index] = TimeoutError(
                f"callable {index} still running after {timeout}s"
            )
    return results

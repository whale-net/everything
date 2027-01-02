"""Real-Postgres fixtures for FCM tests.

FCM_TEST_POSTGRES_URL is a superuser URL on a throwaway Postgres server. Each
fixture creates its own database on that server and drops it afterwards.
Tests skip when the variable is unset, unless FCM_TEST_POSTGRES_REQUIRED=1,
in which case they fail instead.
"""

from collections.abc import Callable, Iterator
from contextlib import AbstractContextManager
from typing import Any

import pytest
from sqlalchemy import Engine

POSTGRES_URL_ENV = "FCM_TEST_POSTGRES_URL"
POSTGRES_REQUIRED_ENV = "FCM_TEST_POSTGRES_REQUIRED"


def postgres_url_or_skip() -> str:
    """Returns the server URL, or skips the test (fails when required)."""
    raise NotImplementedError("scaffold: implemented by the Implementation lane")


def migrated_engine(
    revision: str | None = None,
) -> AbstractContextManager[Engine]:
    """Yields an engine on a fresh database migrated to revision (head if None)."""
    raise NotImplementedError("scaffold: implemented by the Implementation lane")


@pytest.fixture
def pg_engine() -> Iterator[Engine]:
    """Fresh database migrated to the Alembic head."""
    raise NotImplementedError("scaffold: implemented by the Implementation lane")


def run_concurrently(*callables: Callable[[], Any]) -> list[Any]:
    """Starts callables together on separate connections; returns results or exceptions."""
    raise NotImplementedError("scaffold: implemented by the Implementation lane")

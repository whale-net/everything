from types import SimpleNamespace
from typing import Optional

import pytest
from fastapi import Depends, FastAPI
from fastapi.testclient import TestClient

from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.routes import (
    QUEUE_API_PREFIX,
    acting_person,
    mount_queue_api,
)

QUEUE_API_TEST_TOKEN = "fcm-test-service-credential-7f3a"
QUEUE_API_TEST_PROBE_PATH = f"{QUEUE_API_PREFIX}/probe"
QUEUE_API_TEST_PERSON_HEADERS = {
    "X-Acting-Sub-Iss": "https://keycloak.example/realms/whagent",
    "X-Acting-Sub": "keycloak-sub-test-person-91",
    "X-Acting-Agent-Id": "agent-test-1",
    "X-Whagent-Session-Id": "session-test-1",
}


def _probe(person: object) -> dict:
    return {
        "keycloak_iss": person.keycloak_iss,  # type: ignore[attr-defined]
        "keycloak_sub": person.keycloak_sub,  # type: ignore[attr-defined]
        "agent_id": person.agent_id,  # type: ignore[attr-defined]
        "session_id": person.session_id,  # type: ignore[attr-defined]
    }


def _build_queue_api_app() -> FastAPI:
    app = FastAPI()
    mount_queue_api(app, QueueApiConfig(tool_server_token=QUEUE_API_TEST_TOKEN))

    # Test-only probe: lets the auth contract be exercised before any real
    # queue endpoint exists. It echoes the verified person so tests can see it.
    async def probe(person=Depends(acting_person)) -> dict:
        return _probe(person)

    app.add_api_route(QUEUE_API_TEST_PROBE_PATH, probe, methods=["GET", "POST"])
    return app


@pytest.fixture
def queue_api_values() -> SimpleNamespace:
    """The server token, the valid person headers and the probe path."""
    return SimpleNamespace(
        token=QUEUE_API_TEST_TOKEN,
        person_headers=dict(QUEUE_API_TEST_PERSON_HEADERS),
        probe_path=QUEUE_API_TEST_PROBE_PATH,
    )


@pytest.fixture
def queue_api_client():
    """Return a factory: queue_api_client(person_headers=..., credential=...).

    ``person_headers`` defaults to a valid person; pass ``{}`` for none.
    ``credential`` defaults to the server's token; pass ``None`` to send no
    Authorization header at all.
    """

    def _make(
        person_headers: Optional[dict] = None,
        credential: Optional[str] = QUEUE_API_TEST_TOKEN,
    ) -> TestClient:
        headers = dict(
            QUEUE_API_TEST_PERSON_HEADERS if person_headers is None else person_headers
        )
        if credential is not None:
            headers["authorization"] = f"Bearer {credential}"
        client = TestClient(_build_queue_api_app())
        client.headers.update(headers)
        return client

    return _make

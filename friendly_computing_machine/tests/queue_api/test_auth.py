import dataclasses
import logging

import pytest

from friendly_computing_machine.src.friendly_computing_machine.queue_api import (
    ActingPerson,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
    queue_api_enabled,
)

WRONG_CREDENTIAL = "fcm-wrong-credential-do-not-echo-55"


def test_acting_person_fields_are_fixed() -> None:
    assert [f.name for f in dataclasses.fields(ActingPerson)] == [
        "keycloak_iss",
        "keycloak_sub",
        "agent_id",
        "session_id",
    ]


def test_acting_person_is_frozen() -> None:
    person = ActingPerson(
        keycloak_iss="https://keycloak.example/realms/whagent",
        keycloak_sub="sub-1",
        agent_id="agent-1",
        session_id="session-1",
    )
    with pytest.raises(dataclasses.FrozenInstanceError):
        person.keycloak_sub = "other"  # type: ignore[misc]


# --- service credential -----------------------------------------------------


def test_missing_credential_is_unauthenticated(queue_api_client, queue_api_values) -> None:
    response = queue_api_client(credential=None).get(queue_api_values.probe_path)

    assert response.status_code == 401
    assert response.text == "unauthenticated"


def test_wrong_credential_is_unauthenticated(queue_api_client, queue_api_values) -> None:
    near_misses = [
        WRONG_CREDENTIAL,
        queue_api_values.token + "-extra",
        queue_api_values.token[:-1],
    ]
    for presented in near_misses:
        response = queue_api_client(credential=presented).get(queue_api_values.probe_path)

        assert response.status_code == 401, presented
        assert response.text == "unauthenticated", presented


def test_right_credential_reaches_route_with_verified_person(
    queue_api_client, queue_api_values
) -> None:
    response = queue_api_client().get(queue_api_values.probe_path)

    headers = queue_api_values.person_headers
    assert response.status_code == 200
    assert response.json() == {
        "keycloak_iss": headers["X-Acting-Sub-Iss"],
        "keycloak_sub": headers["X-Acting-Sub"],
        "agent_id": headers["X-Acting-Agent-Id"],
        "session_id": headers["X-Whagent-Session-Id"],
    }


# --- acting person headers --------------------------------------------------


def test_missing_person_headers_is_invalid_input(queue_api_client, queue_api_values) -> None:
    response = queue_api_client(person_headers={}).get(queue_api_values.probe_path)

    assert response.status_code == 400
    assert response.json() == {"code": "invalid_input"}


def test_empty_person_header_is_invalid_input(queue_api_client, queue_api_values) -> None:
    overrides = [{"X-Acting-Sub": ""}, {"X-Acting-Sub-Iss": ""}, {"X-Acting-Sub": "   "}]
    for override in overrides:
        headers = {**queue_api_values.person_headers, **override}

        response = queue_api_client(person_headers=headers).get(queue_api_values.probe_path)

        assert response.status_code == 400, override
        assert response.json() == {"code": "invalid_input"}, override


def test_person_in_body_or_query_is_never_used(queue_api_client, queue_api_values) -> None:
    other_sub = "keycloak-sub-from-body-or-query"
    iss = queue_api_values.person_headers["X-Acting-Sub-Iss"]
    client = queue_api_client(person_headers={})

    by_body = client.post(
        queue_api_values.probe_path,
        json={"sub": other_sub, "sub_iss": iss},
    )
    by_query = client.get(
        queue_api_values.probe_path,
        params={"sub": other_sub, "sub_iss": iss},
    )

    assert by_body.status_code == 400
    assert by_body.json() == {"code": "invalid_input"}
    assert by_query.status_code == 400
    assert by_query.json() == {"code": "invalid_input"}


def test_headers_win_over_body_and_query_person(queue_api_client, queue_api_values) -> None:
    client = queue_api_client()

    response = client.post(
        queue_api_values.probe_path,
        params={"sub": "keycloak-sub-from-query"},
        json={"sub": "keycloak-sub-from-body"},
    )

    assert response.status_code == 200
    assert response.json()["keycloak_sub"] == queue_api_values.person_headers["X-Acting-Sub"]


# --- responses never echo secrets or people ---------------------------------


def test_refusal_text_never_contains_credential_or_person(
    queue_api_client, queue_api_values
) -> None:
    person = queue_api_values.person_headers
    cases = [
        {"credential": None},
        {"credential": WRONG_CREDENTIAL},
        {"person_headers": {}},
        {"person_headers": {**person, "X-Acting-Sub": ""}},
    ]
    secrets = [
        queue_api_values.token,
        WRONG_CREDENTIAL,
        person["X-Acting-Sub"],
        person["X-Acting-Sub-Iss"],
    ]
    for kwargs in cases:
        response = queue_api_client(**kwargs).get(queue_api_values.probe_path)

        assert response.status_code in (400, 401), kwargs
        for secret in secrets:
            assert secret not in response.text, kwargs


def test_refusal_is_logged_once_without_credential(
    queue_api_client, queue_api_values, caplog: pytest.LogCaptureFixture
) -> None:
    with caplog.at_level(logging.DEBUG):
        queue_api_client(credential=WRONG_CREDENTIAL).get(queue_api_values.probe_path)

    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) == 1
    assert "wrong" in warnings[0].getMessage()
    for record in caplog.records:
        assert WRONG_CREDENTIAL not in record.getMessage()
        assert queue_api_values.token not in record.getMessage()


# --- startup settings -------------------------------------------------------


def test_startup_refuses_without_token_and_names_it(monkeypatch) -> None:
    monkeypatch.setenv("FCM_QUEUE_API_ENABLED", "true")
    monkeypatch.delenv("FCM_QUEUE_API_TOKEN", raising=False)

    assert queue_api_enabled() is True
    with pytest.raises(RuntimeError, match="FCM_QUEUE_API_TOKEN"):
        QueueApiConfig.from_env()


@pytest.mark.parametrize("value", ["", "   "])
def test_startup_refuses_blank_token(monkeypatch, value: str) -> None:
    monkeypatch.setenv("FCM_QUEUE_API_TOKEN", value)

    with pytest.raises(RuntimeError, match="FCM_QUEUE_API_TOKEN"):
        QueueApiConfig.from_env()


def test_startup_reads_token_from_env(monkeypatch, queue_api_values) -> None:
    monkeypatch.setenv("FCM_QUEUE_API_TOKEN", queue_api_values.token)

    assert QueueApiConfig.from_env().tool_server_token == queue_api_values.token


def test_queue_api_is_off_unless_enabled(monkeypatch) -> None:
    monkeypatch.delenv("FCM_QUEUE_API_ENABLED", raising=False)

    assert queue_api_enabled() is False

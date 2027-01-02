import dataclasses

import pytest

from friendly_computing_machine.src.friendly_computing_machine.queue_api import (
    ActingPerson,
)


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

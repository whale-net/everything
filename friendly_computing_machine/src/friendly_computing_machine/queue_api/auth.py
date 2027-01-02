"""Service-credential check and acting-person headers for the queue API."""

import dataclasses

from fastapi import Request

from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)


@dataclasses.dataclass(frozen=True)
class ActingPerson:
    """The person a queue call acts for, taken from the verified token only."""

    keycloak_iss: str
    keycloak_sub: str
    agent_id: str
    session_id: str


def require_tool_server(request: Request, config: QueueApiConfig) -> ActingPerson:
    """Refuse any call without the service credential or the person headers."""
    raise NotImplementedError("require_tool_server: implemented in the Implementation lane")

"""Service-credential check and acting-person headers for the queue API.

The tool server sends ``Authorization: Bearer <FCM_QUEUE_API_TOKEN>`` and the
acting person as ``sub_iss`` and ``sub`` headers, both taken from the verified
whagent-net token. ``agent_id`` and ``whagent_session_id`` are for logs only.
Person values are read from headers alone, never from a body or query string.
"""

import dataclasses
import hmac
import logging
from typing import Optional

from fastapi import Request

from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)

logger = logging.getLogger(__name__)

SUB_ISS_HEADER = "sub_iss"
SUB_HEADER = "sub"
AGENT_ID_HEADER = "agent_id"
SESSION_ID_HEADER = "whagent_session_id"

UNAUTHENTICATED = "unauthenticated"
INVALID_INPUT = "invalid_input"

_BEARER_PREFIX = "Bearer "


@dataclasses.dataclass(frozen=True)
class ActingPerson:
    """The person a queue call acts for, taken from the verified token only."""

    keycloak_iss: str
    keycloak_sub: str
    agent_id: str
    session_id: str


class QueueApiRefused(Exception):
    """A call refused before any queue data is read or changed."""

    def __init__(self, status_code: int, code: str) -> None:
        super().__init__(code)
        self.status_code = status_code
        self.code = code


def _credential_from(request: Request) -> Optional[str]:
    presented = request.headers.get("authorization", "")
    if not presented.startswith(_BEARER_PREFIX):
        return None
    return presented[len(_BEARER_PREFIX) :]


def require_tool_server(request: Request, config: QueueApiConfig) -> ActingPerson:
    """Refuse any call without the service credential or the person headers."""
    presented = _credential_from(request)
    if not presented:
        logger.warning("queue api refused: service credential missing")
        raise QueueApiRefused(401, UNAUTHENTICATED)
    if not hmac.compare_digest(
        presented.encode("utf-8"), config.tool_server_token.encode("utf-8")
    ):
        logger.warning("queue api refused: service credential wrong")
        raise QueueApiRefused(401, UNAUTHENTICATED)

    keycloak_iss = request.headers.get(SUB_ISS_HEADER, "").strip()
    keycloak_sub = request.headers.get(SUB_HEADER, "").strip()
    if not keycloak_iss or not keycloak_sub:
        logger.warning("queue api refused: acting person headers missing or empty")
        raise QueueApiRefused(400, INVALID_INPUT)

    return ActingPerson(
        keycloak_iss=keycloak_iss,
        keycloak_sub=keycloak_sub,
        agent_id=request.headers.get(AGENT_ID_HEADER, "").strip(),
        session_id=request.headers.get(SESSION_ID_HEADER, "").strip(),
    )

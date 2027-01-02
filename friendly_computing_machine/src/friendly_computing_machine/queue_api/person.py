"""Linked Slack identities for the acting person.

The link is looked up on every call, never cached, so a person who links
mid-session works on the next call. An unlinked person is never an empty
list and never "queue not found".
"""

import dataclasses
from typing import Optional

from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.db.dal.identity_dal import (
    list_slack_identities_for_person,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackKeycloakIdentity,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)

NOT_LINKED = "not_linked"


@dataclasses.dataclass(frozen=True)
class ToolOutcome:
    """A tool result that is not a list of identities, with its fixed code and text."""

    code: str
    text: str


def require_linked(
    person: ActingPerson,
    config: QueueApiConfig,
    session: Optional[Session] = None,
) -> list[SlackKeycloakIdentity] | ToolOutcome:
    """Return the person's linked Slack identities, or a not_linked outcome."""
    identities = list_slack_identities_for_person(
        person.keycloak_iss, person.keycloak_sub, session=session
    )
    if not identities:
        text = "Your Slack account is not linked."
        if config.link_help:
            text = f"{text} {config.link_help}"
        return ToolOutcome(code=NOT_LINKED, text=text)
    return identities

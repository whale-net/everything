"""Lists the queues a person could join.

Reads only: listing never closes overdue queues and never writes a row.
Visibility comes from ping.queue_access.check_visibility; this module does not
reimplement it.
"""

from typing import Any, Callable, Optional

from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)

# The one general sentence added when any Slack membership check failed.
SLACK_UNCHECKED_SENTENCE = (
    "Slack could not be checked, so this list may be incomplete."
)


def list_queues(
    person: ActingPerson,
    config: QueueApiConfig,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
    session: Optional[Session] = None,
    now: Any = None,
) -> dict[str, Any]:
    """Return the JSON body for GET /internal/queue/v1/queues.

    Each entry carries a queue reference, user_text-marked title, channel,
    opener, who is coming and notes, places left, minutes until close and the
    person's own answer. See the task's Requirements for every rule.
    """
    raise NotImplementedError("list_queues is implemented in the Implementation lane")

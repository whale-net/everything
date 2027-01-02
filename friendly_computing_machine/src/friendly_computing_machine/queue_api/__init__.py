"""FCM's queue API for the Go tool server.

Every route here takes its acting person only from ``require_tool_server``,
which checks the shared service credential and the person headers.
"""

from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
    require_tool_server,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.list_queues import (
    SLACK_UNCHECKED_SENTENCE,
    list_queues,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.person import (
    NOT_LINKED,
    ToolOutcome,
    require_linked,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.routes import (
    acting_person,
    mount_queue_api,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.user_text import (
    USER_TEXT_KEY,
    user_text,
)

__all__ = [
    "ActingPerson",
    "NOT_LINKED",
    "QueueApiConfig",
    "SLACK_UNCHECKED_SENTENCE",
    "ToolOutcome",
    "USER_TEXT_KEY",
    "acting_person",
    "list_queues",
    "mount_queue_api",
    "require_linked",
    "require_tool_server",
    "user_text",
]

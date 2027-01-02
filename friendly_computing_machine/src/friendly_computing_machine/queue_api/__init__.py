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
from friendly_computing_machine.src.friendly_computing_machine.queue_api.routes import (
    acting_person,
    mount_queue_api,
)

__all__ = [
    "ActingPerson",
    "QueueApiConfig",
    "acting_person",
    "mount_queue_api",
    "require_tool_server",
]

"""Block Kit builders for the ping group menu."""

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)

PING_GROUP_CREATE_ACTION = "ping_group_create"
PING_GROUP_DELETE_ACTION = "ping_group_delete"
PING_GROUP_CREATE_CALLBACK = "ping_group_create_modal"


def build_ping_group_menu(groups: list[PingGroup]) -> list[dict]:
    """Blocks listing live groups, a Create button, and a Delete button per group."""
    raise NotImplementedError

"""Block Kit builders for the ping group menu."""

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)

PING_GROUP_CREATE_ACTION = "ping_group_create"
PING_GROUP_DELETE_ACTION = "ping_group_delete"
PING_GROUP_CREATE_CALLBACK = "ping_group_create_modal"
PING_GROUP_NAME_BLOCK = "ping_group_name"
_VALUE = "value"


def _plain(text: str) -> dict:
    return {"type": "plain_text", "text": text}


def build_ping_group_menu(groups: list[PingGroup]) -> list[dict]:
    """Blocks listing live groups, a Create button, and a Delete button per group."""
    blocks: list[dict] = []
    if not groups:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": "No ping groups yet."},
            }
        )
    for group in groups:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": f"*{group.name}*"},
                "accessory": {
                    "type": "button",
                    "action_id": PING_GROUP_DELETE_ACTION,
                    "text": _plain("Delete"),
                    "style": "danger",
                    "value": str(group.id),
                },
            }
        )
    blocks.append(
        {
            "type": "actions",
            "elements": [
                {
                    "type": "button",
                    "action_id": PING_GROUP_CREATE_ACTION,
                    "text": _plain("Create group"),
                    "style": "primary",
                    "value": "create",
                }
            ],
        }
    )
    return blocks


def build_ping_group_create_modal() -> dict:
    """Name-entry modal submitted to PING_GROUP_CREATE_CALLBACK."""
    return {
        "type": "modal",
        "callback_id": PING_GROUP_CREATE_CALLBACK,
        "title": _plain("New ping group"),
        "submit": _plain("Create"),
        "close": _plain("Cancel"),
        "blocks": [
            {
                "type": "input",
                "block_id": PING_GROUP_NAME_BLOCK,
                "label": _plain("Group name"),
                "element": {
                    "type": "plain_text_input",
                    "action_id": _VALUE,
                    "max_length": 80,
                    "placeholder": _plain("e.g. raid-night"),
                },
            }
        ],
    }

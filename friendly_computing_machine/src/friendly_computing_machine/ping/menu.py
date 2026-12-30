"""Block Kit builders for the ping group menu."""

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)

PING_GROUP_CREATE_ACTION = "ping_group_create"
PING_GROUP_DELETE_ACTION = "ping_group_delete"
PING_GROUP_SELECT_ACTION = "ping_group_select"
PING_GROUP_SELECT_BLOCK = "ping_group_select_block"
PING_GROUP_CREATE_CALLBACK = "ping_group_create_modal"
PING_GROUP_MEMBERS_CALLBACK = "ping_group_members_modal"
PING_GROUP_NAME_BLOCK = "ping_group_name"
PING_MEMBERS_ACTION = "ping_group_members"
PING_JOIN_ACTION = "ping_group_join"
PING_LEAVE_ACTION = "ping_group_leave"
PING_ADD_MEMBERS_ACTION = "ping_group_add_members"
PING_REMOVE_MEMBERS_ACTION = "ping_group_remove_members"
PING_ADD_MEMBERS_BLOCK = "ping_group_add_members_block"
PING_REMOVE_MEMBERS_BLOCK = "ping_group_remove_members_block"
_VALUE = "value"


def _plain(text: str) -> dict:
    return {"type": "plain_text", "text": text}


def build_ping_group_menu(
    groups: list[PingGroup],
    selected_group: PingGroup | None = None,
    member_user_ids: list[str] | None = None,
) -> list[dict]:
    """Blocks with a group-selector dropdown, actions for the selected group, and Create."""
    blocks: list[dict] = []
    if not groups:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": "No ping groups yet."},
            }
        )
    else:
        options = [
            {"text": _plain(group.name[:75]), "value": str(group.id)}
            for group in groups
        ]
        select_element: dict = {
            "type": "static_select",
            "action_id": PING_GROUP_SELECT_ACTION,
            "placeholder": _plain("Select a ping group"),
            "options": options,
        }
        if selected_group is not None:
            for option in options:
                if option["value"] == str(selected_group.id):
                    select_element["initial_option"] = option
                    break
        blocks.append(
            {
                "type": "section",
                "block_id": PING_GROUP_SELECT_BLOCK,
                "text": {"type": "mrkdwn", "text": "*Ping group*"},
                "accessory": select_element,
            }
        )
        if selected_group is not None:
            members_text = (
                ", ".join(f"<@{user_id}>" for user_id in (member_user_ids or []))
                or "No members yet."
            )
            blocks.append({"type": "divider"})
            blocks.append(
                {
                    "type": "section",
                    "text": {
                        "type": "mrkdwn",
                        "text": f"*{selected_group.name}*\n{members_text}",
                    },
                }
            )
            blocks.append(
                {
                    "type": "actions",
                    "elements": [
                        {
                            "type": "button",
                            "action_id": PING_JOIN_ACTION,
                            "text": _plain("Join"),
                            "style": "primary",
                            "value": str(selected_group.id),
                        },
                        {
                            "type": "button",
                            "action_id": PING_LEAVE_ACTION,
                            "text": _plain("Leave"),
                            "value": str(selected_group.id),
                        },
                        {
                            "type": "button",
                            "action_id": PING_MEMBERS_ACTION,
                            "text": _plain("Edit members"),
                            "value": str(selected_group.id),
                        },
                        {
                            "type": "button",
                            "action_id": PING_GROUP_DELETE_ACTION,
                            "text": _plain("Delete"),
                            "style": "danger",
                            "value": str(selected_group.id),
                        },
                    ],
                }
            )
    blocks.append({"type": "divider"})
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


def build_ping_group_member_view(group: PingGroup, member_user_ids: list[str]) -> dict:
    """Modal for one group: its members, Join/Leave, and add/remove selects."""
    members = ", ".join(f"<@{user_id}>" for user_id in member_user_ids) or "No members yet."
    blocks: list[dict] = [
        {"type": "section", "text": {"type": "mrkdwn", "text": f"*{group.name}*"}},
        {"type": "section", "text": {"type": "mrkdwn", "text": members}},
        {
            "type": "actions",
            "elements": [
                {
                    "type": "button",
                    "action_id": PING_JOIN_ACTION,
                    "text": _plain("Join"),
                    "style": "primary",
                    "value": str(group.id),
                },
                {
                    "type": "button",
                    "action_id": PING_LEAVE_ACTION,
                    "text": _plain("Leave"),
                    "style": "danger",
                    "value": str(group.id),
                },
            ],
        },
        {
            "type": "input",
            "block_id": f"{PING_ADD_MEMBERS_BLOCK}:{group.id}",
            "optional": True,
            "label": _plain("Add members"),
            "element": {
                "type": "multi_users_select",
                "action_id": PING_ADD_MEMBERS_ACTION,
                "placeholder": _plain("Select users"),
            },
        },
    ]
    if member_user_ids:
        blocks.append(
            {
                "type": "input",
                "block_id": f"{PING_REMOVE_MEMBERS_BLOCK}:{group.id}",
                "optional": True,
                "label": _plain("Remove members"),
                "element": {
                    "type": "multi_static_select",
                    "action_id": PING_REMOVE_MEMBERS_ACTION,
                    "placeholder": _plain("Select members"),
                    "options": [
                        {"text": _plain(user_id), "value": user_id}
                        for user_id in member_user_ids
                    ],
                },
            }
        )
    return {
        "type": "modal",
        "callback_id": PING_GROUP_MEMBERS_CALLBACK,
        "title": _plain(group.name[:24]),
        "submit": _plain("Save"),
        "close": _plain("Close"),
        "blocks": blocks,
    }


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

"""`/pinggroup` slash command and its create/delete handlers."""

import datetime

from slack_bolt import Ack

from friendly_computing_machine.src.friendly_computing_machine.bot.app import app
from friendly_computing_machine.src.friendly_computing_machine.bot.slack_client import (
    SlackWebClientFCM,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    insert_slack_command,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    create_ping_group,
    list_live_ping_groups,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackCommandCreate,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.menu import (
    PING_GROUP_CREATE_ACTION,
    PING_GROUP_CREATE_CALLBACK,
    PING_GROUP_DELETE_ACTION,
    PING_GROUP_NAME_BLOCK,
    build_ping_group_create_modal,
    build_ping_group_menu,
)

PING_GROUP_COMMAND = "/pinggroup"
CREATE_REFUSED_MESSAGE = (
    "Name is empty, over 80 characters, or already used by a live ping group."
)


def _record_command(user_id: str, text: str, channel_id: str | None) -> None:
    insert_slack_command(
        SlackCommandCreate(
            caller_slack_user_id=user_id,
            command_base=PING_GROUP_COMMAND,
            command_text=text,
            slack_channel_slack_id=channel_id,
            created_at=datetime.datetime.now(),
        )
    )


def _menu_view(groups: list[PingGroup]) -> dict:
    return {
        "type": "modal",
        "title": {"type": "plain_text", "text": "Ping groups"},
        "close": {"type": "plain_text", "text": "Close"},
        "blocks": build_ping_group_menu(groups),
    }


@app.command(PING_GROUP_COMMAND)
def handle_ping_group_command(ack: Ack, command, client: SlackWebClientFCM):
    ack()
    user_id = command["user_id"]
    _record_command(user_id, command.get("text", ""), command["channel_id"])
    groups = list_live_ping_groups(command["team_id"])
    client.views_open(trigger_id=command["trigger_id"], view=_menu_view(groups))


@app.action(PING_GROUP_CREATE_ACTION)
def handle_ping_group_create_open(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    client.views_push(
        trigger_id=body["trigger_id"], view=build_ping_group_create_modal()
    )


@app.view(PING_GROUP_CREATE_CALLBACK)
def handle_ping_group_create_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    team_id = body["team"]["id"]
    user_id = body["user"]["id"]
    name = view["state"]["values"][PING_GROUP_NAME_BLOCK]["value"]["value"] or ""
    group = create_ping_group(team_id, name, user_id)
    if group is None:
        ack(response_action="errors", errors={PING_GROUP_NAME_BLOCK: CREATE_REFUSED_MESSAGE})
        return
    ack()
    _record_command(user_id, f"create {group.name}", None)
    client.views_update(
        view_id=view["root_view_id"],
        view=_menu_view(list_live_ping_groups(team_id)),
    )


@app.action(PING_GROUP_DELETE_ACTION)
def handle_ping_group_delete(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    team_id = body["team"]["id"]
    user_id = body["user"]["id"]
    group_id = int(body["actions"][0]["value"])
    soft_delete_ping_group(group_id, team_id, user_id)
    _record_command(user_id, f"delete {group_id}", None)
    client.views_update(
        view_id=body["view"]["id"],
        hash=body["view"]["hash"],
        view=_menu_view(list_live_ping_groups(team_id)),
    )

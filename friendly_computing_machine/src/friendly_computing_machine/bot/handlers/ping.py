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
    add_member,
    create_ping_group,
    list_live_members,
    list_live_ping_groups,
    remove_member,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackCommandCreate,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.menu import (
    PING_ADD_MEMBERS_ACTION,
    PING_ADD_MEMBERS_BLOCK,
    PING_GROUP_CREATE_ACTION,
    PING_GROUP_CREATE_CALLBACK,
    PING_GROUP_DELETE_ACTION,
    PING_GROUP_MEMBERS_CALLBACK,
    PING_GROUP_NAME_BLOCK,
    PING_GROUP_SELECT_ACTION,
    PING_JOIN_ACTION,
    PING_LEAVE_ACTION,
    PING_MEMBERS_ACTION,
    PING_REMOVE_MEMBERS_ACTION,
    PING_REMOVE_MEMBERS_BLOCK,
    build_ping_group_create_modal,
    build_ping_group_member_view,
    build_ping_group_menu,
)

PING_GROUP_COMMAND = "/pinggroup"
CREATE_REFUSED_MESSAGE = (
    "Name is empty, over 80 characters, or already used by a live ping group."
)


def _record_command(
    user_id: str, text: str, channel_id: str | None, team_id: str = ""
) -> None:
    insert_slack_command(
        SlackCommandCreate(
            caller_slack_user_id=user_id,
            slack_team_slack_id=team_id,
            command_base=PING_GROUP_COMMAND,
            command_text=text,
            slack_channel_slack_id=channel_id,
            created_at=datetime.datetime.now(),
        )
    )


def _menu_view(
    groups: list[PingGroup],
    selected_group: PingGroup | None = None,
    member_user_ids: list[str] | None = None,
) -> dict:
    view = {
        "type": "modal",
        "title": {"type": "plain_text", "text": "Ping groups"},
        "close": {"type": "plain_text", "text": "Close"},
        "blocks": build_ping_group_menu(groups, selected_group, member_user_ids),
    }
    if selected_group is not None:
        view["private_metadata"] = str(selected_group.id)
    return view


def _rerender_menu_for_group(body, client: SlackWebClientFCM, group_id: int, team_id: str):
    groups = list_live_ping_groups(team_id)
    selected = next((g for g in groups if g.id == group_id), None)
    members = (
        [user_id for _, user_id in list_live_members(selected.id)]
        if selected is not None
        else None
    )
    client.views_update(
        view_id=body["view"]["id"],
        hash=body["view"]["hash"],
        view=_menu_view(groups, selected, members),
    )


def _group_id_from_action(action: dict) -> int:
    value = action.get("value")
    if value:
        return int(value)
    return int(str(action.get("block_id", "")).rsplit(":", 1)[-1])


def _member_view_for(group_id: int, team_id: str) -> dict:
    group = next(
        (g for g in list_live_ping_groups(team_id) if g.id == group_id), None
    )
    if group is None:
        return _menu_view(list_live_ping_groups(team_id))
    members = [user_id for _, user_id in list_live_members(group_id)]
    view = build_ping_group_member_view(group, members)
    view["private_metadata"] = str(group_id)
    return view


def _rerender_member_view(body, client: SlackWebClientFCM, group_id: int, team_id: str):
    client.views_update(
        view_id=body["view"]["id"],
        hash=body["view"]["hash"],
        view=_member_view_for(group_id, team_id),
    )


@app.command(PING_GROUP_COMMAND)
def handle_ping_group_command(ack: Ack, command, client: SlackWebClientFCM):
    ack()
    user_id = command["user_id"]
    _record_command(
        user_id, command.get("text", ""), command["channel_id"], command.get("team_id", "")
    )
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


@app.action(PING_GROUP_SELECT_ACTION)
def handle_ping_group_select(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    team_id = body["team"]["id"]
    selected_option = body["actions"][0].get("selected_option") or {}
    raw_value = selected_option.get("value")
    if not raw_value:
        return
    _rerender_menu_for_group(body, client, int(raw_value), team_id)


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


@app.action(PING_MEMBERS_ACTION)
def handle_ping_group_members_open(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    team_id = body["team"]["id"]
    group_id = _group_id_from_action(body["actions"][0])
    client.views_push(
        trigger_id=body["trigger_id"], view=_member_view_for(group_id, team_id)
    )


def _rerender_after_membership_change(body, client: SlackWebClientFCM, group_id: int, team_id: str):
    if body.get("view", {}).get("callback_id") == PING_GROUP_MEMBERS_CALLBACK:
        _rerender_member_view(body, client, group_id, team_id)
    else:
        _rerender_menu_for_group(body, client, group_id, team_id)


@app.action(PING_JOIN_ACTION)
def handle_ping_group_join(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    team_id = body["team"]["id"]
    user_id = body["user"]["id"]
    group_id = _group_id_from_action(body["actions"][0])
    add_member(group_id, team_id, user_id, user_id)
    _record_command(user_id, f"join {group_id}", None)
    _rerender_after_membership_change(body, client, group_id, team_id)


@app.action(PING_LEAVE_ACTION)
def handle_ping_group_leave(ack: Ack, body, client: SlackWebClientFCM):
    ack()
    team_id = body["team"]["id"]
    user_id = body["user"]["id"]
    group_id = _group_id_from_action(body["actions"][0])
    remove_member(group_id, team_id, user_id, user_id)
    _record_command(user_id, f"leave {group_id}", None)
    _rerender_after_membership_change(body, client, group_id, team_id)


@app.view(PING_GROUP_MEMBERS_CALLBACK)
def handle_ping_group_members_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    team_id = body["team"]["id"]
    user_id = body["user"]["id"]
    group_id = int(view["private_metadata"])
    values = view["state"]["values"]
    add_ids = (
        values.get(f"{PING_ADD_MEMBERS_BLOCK}:{group_id}", {})
        .get(PING_ADD_MEMBERS_ACTION, {})
        .get("selected_users")
    ) or []
    remove_ids = [
        o["value"]
        for o in (
            values.get(f"{PING_REMOVE_MEMBERS_BLOCK}:{group_id}", {})
            .get(PING_REMOVE_MEMBERS_ACTION, {})
            .get("selected_options")
        )
        or []
    ]
    for member_id in add_ids:
        add_member(group_id, team_id, member_id, user_id)
    for member_id in remove_ids:
        remove_member(group_id, team_id, member_id, user_id)
    if add_ids:
        _record_command(user_id, f"add-members {group_id}", None)
    if remove_ids:
        _record_command(user_id, f"remove-members {group_id}", None)
    ack(
        response_action="update",
        view=_member_view_for(group_id, team_id),
    )

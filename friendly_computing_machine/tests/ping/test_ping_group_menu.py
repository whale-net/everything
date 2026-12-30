"""Ping group menu: rendered groups and the create/delete handlers.

The bolt App singleton is replaced with a passthrough fake before the handler
module is imported, so each handler is a plain callable. The DAL runs against
an in-memory SQLite DB.
"""

from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

from friendly_computing_machine.src.friendly_computing_machine.bot import app as app_mod


class _FakeApp:
    """Stand-in for slack_bolt App: every decorator is a passthrough."""

    def __getattr__(self, _name):
        def _maybe(*a, **k):
            if len(a) == 1 and not k and callable(a[0]):
                return a[0]

            def deco(fn):
                return fn

            return deco

        return _maybe


app_mod._app_instance = _FakeApp()

from friendly_computing_machine.src.friendly_computing_machine.bot.handlers import (  # noqa: E402
    ping as ping_handlers,
)
from friendly_computing_machine.src.friendly_computing_machine.db import (  # noqa: E402
    util as db_util,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (  # noqa: E402
    create_ping_group,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import (  # noqa: E402
    Base,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (  # noqa: E402
    PingGroup,
    PingGroupMember,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (  # noqa: E402
    SlackCommand,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.menu import (  # noqa: E402
    PING_GROUP_DELETE_ACTION,
    PING_GROUP_MEMBERS_CALLBACK,
    PING_GROUP_NAME_BLOCK,
    PING_GROUP_SELECT_ACTION,
    PING_JOIN_ACTION,
    PING_LEAVE_ACTION,
    PING_MEMBERS_ACTION,
    build_ping_group_member_view,
)

TEAM = "T_PING"
USER = "U_ALICE"
CHANNEL = "C_GENERAL"


@pytest.fixture
def db(monkeypatch):
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine, tables=[PingGroup.__table__, PingGroupMember.__table__, SlackCommand.__table__]
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _section_texts(blocks: list[dict]) -> list[str]:
    return [
        b["text"]["text"]
        for b in blocks
        if b.get("type") == "section" and "text" in b
    ]


def _delete_button_values(blocks: list[dict]) -> list[str]:
    return [
        b["accessory"]["value"]
        for b in blocks
        if b.get("type") == "section" and "accessory" in b
    ]


def _select_options(blocks: list[dict]) -> list[dict]:
    for b in blocks:
        accessory = b.get("accessory") or {}
        if accessory.get("type") == "static_select" and accessory.get("action_id") == PING_GROUP_SELECT_ACTION:
            return accessory.get("options", [])
    return []


def _action_ids(blocks: list[dict]) -> list[str]:
    return [
        el["action_id"]
        for b in blocks
        if b.get("type") == "actions"
        for el in b.get("elements", [])
    ]


def _command():
    return {
        "user_id": USER,
        "team_id": TEAM,
        "channel_id": CHANNEL,
        "text": "",
        "trigger_id": "T1",
    }


def test_menu_lists_only_live_groups(db):
    keep = create_ping_group(TEAM, "keep-me", USER)
    gone = create_ping_group(TEAM, "drop-me", USER)
    soft_delete_ping_group(gone.id, TEAM, USER)

    client = Mock()
    ping_handlers.handle_ping_group_command(Mock(), _command(), client)

    view = client.views_open.call_args.kwargs["view"]
    options = _select_options(view["blocks"])
    assert [(o["text"]["text"], o["value"]) for o in options] == [("keep-me", str(keep.id))]


def test_select_action_shows_group_actions(db):
    group = create_ping_group(TEAM, "raid-night", USER)
    body = {
        "team": {"id": TEAM},
        "user": {"id": USER},
        "actions": [{"selected_option": {"value": str(group.id)}}],
        "view": {"id": "V_MENU", "hash": "h1"},
    }
    ack = Mock()
    client = Mock()

    ping_handlers.handle_ping_group_select(ack, body, client)

    ack.assert_called_once()
    view = client.views_update.call_args.kwargs["view"]
    assert any("*raid-night*" in t for t in _section_texts(view["blocks"]))
    ids = _action_ids(view["blocks"])
    assert PING_JOIN_ACTION in ids
    assert PING_LEAVE_ACTION in ids
    assert PING_MEMBERS_ACTION in ids
    assert PING_GROUP_DELETE_ACTION in ids


@pytest.mark.parametrize("member_ids", [[], ["U_BOB"]], ids=["no-members", "with-members"])
def test_member_view_is_valid_modal(db, member_ids):
    group = create_ping_group(TEAM, "raid-night", USER)
    view = build_ping_group_member_view(group, member_ids)

    assert view["type"] == "modal"
    assert view["callback_id"] == PING_GROUP_MEMBERS_CALLBACK
    assert view["submit"]["text"] == "Save"
    assert view["close"]["text"] == "Close"
    assert len(view["title"]["text"]) <= 24
    input_blocks = [b for b in view["blocks"] if b["type"] == "input"]
    assert input_blocks
    assert all(b["optional"] is True for b in input_blocks)
    assert all(b["block_id"].endswith(f":{group.id}") for b in input_blocks)


def test_create_duplicate_shows_ephemeral_error(db):
    create_ping_group(TEAM, "raid-night", USER)
    body = {"team": {"id": TEAM}, "user": {"id": USER}}
    view = {
        "root_view_id": "V_ROOT",
        "state": {
            "values": {
                PING_GROUP_NAME_BLOCK: {"value": {"value": "RAID-NIGHT"}},
            }
        },
    }
    ack = Mock()
    client = Mock()

    ping_handlers.handle_ping_group_create_submit(ack, body, view, client)

    ack.assert_called_once()
    kwargs = ack.call_args.kwargs
    assert kwargs["response_action"] == "errors"
    assert PING_GROUP_NAME_BLOCK in kwargs["errors"]
    client.views_update.assert_not_called()


def test_delete_action_removes_group_from_menu(db):
    group = create_ping_group(TEAM, "raid-night", USER)
    create_ping_group(TEAM, "tanks", USER)
    body = {
        "team": {"id": TEAM},
        "user": {"id": USER},
        "actions": [{"value": str(group.id)}],
        "view": {"id": "V_MENU", "hash": "h1"},
    }
    ack = Mock()
    client = Mock()

    ping_handlers.handle_ping_group_delete(ack, body, client)

    ack.assert_called_once()
    view = client.views_update.call_args.kwargs["view"]
    options = _select_options(view["blocks"])
    assert [o["text"]["text"] for o in options] == ["tanks"]
    assert str(group.id) not in [o["value"] for o in options]

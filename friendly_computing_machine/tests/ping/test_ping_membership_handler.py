"""Ping membership handlers: ack first, mutate, re-render the member view."""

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
    add_member,
    create_ping_group,
    list_live_members,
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
    PING_ADD_MEMBERS_BLOCK,
    PING_REMOVE_MEMBERS_BLOCK,
)

TEAM = "T_PING"
ALICE = "U_ALICE"
BOB = "U_BOB"


@pytest.fixture
def db(monkeypatch):
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine,
        tables=[PingGroup.__table__, PingGroupMember.__table__, SlackCommand.__table__],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _body(action):
    return {
        "team": {"id": TEAM},
        "user": {"id": ALICE},
        "actions": [action],
        "view": {"id": "V_MEMBER", "hash": "h1"},
        "trigger_id": "T1",
    }


def test_join_action_acks_and_rerenders(db):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    ack = Mock()
    client = Mock()

    ping_handlers.handle_ping_group_join(ack, _body({"value": str(group.id)}), client)

    ack.assert_called_once_with()
    assert list_live_members(group.id) == [(TEAM, ALICE)]
    view = client.views_update.call_args.kwargs["view"]
    assert ALICE in str(view["blocks"])


def test_add_user_action_adds_other_workspace_user(db):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    ack = Mock()
    client = Mock()
    action = {
        "block_id": f"{PING_ADD_MEMBERS_BLOCK}:{group.id}",
        "selected_users": [BOB],
    }

    ping_handlers.handle_ping_group_add_members(ack, _body(action), client)

    ack.assert_called_once_with()
    assert list_live_members(group.id) == [(TEAM, BOB)]
    view = client.views_update.call_args.kwargs["view"]
    assert BOB in str(view["blocks"])


def test_remove_user_action_removes_other_user(db):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    add_member(group.id, TEAM, BOB, ALICE)
    ack = Mock()
    client = Mock()
    action = {
        "block_id": f"{PING_REMOVE_MEMBERS_BLOCK}:{group.id}",
        "selected_options": [{"value": BOB}],
    }

    ping_handlers.handle_ping_group_remove_members(ack, _body(action), client)

    ack.assert_called_once_with()
    assert list_live_members(group.id) == []
    client.views_update.assert_called_once()

"""Ping membership handlers: ack first, mutate, re-render the member view."""

from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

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
    PING_ADD_MEMBERS_ACTION,
    PING_ADD_MEMBERS_BLOCK,
    PING_GROUP_MEMBERS_CALLBACK,
    PING_REMOVE_MEMBERS_ACTION,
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
        "view": {
            "id": "V_MEMBER",
            "hash": "h1",
            "callback_id": PING_GROUP_MEMBERS_CALLBACK,
        },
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


def _submit_body():
    return {"team": {"id": TEAM}, "user": {"id": ALICE}}


def _submit_view(group_id, add_values=None, remove_values=None):
    values = {}
    if add_values is not None:
        values[f"{PING_ADD_MEMBERS_BLOCK}:{group_id}"] = {
            PING_ADD_MEMBERS_ACTION: {"type": "multi_users_select", "selected_users": add_values}
        }
    if remove_values is not None:
        values[f"{PING_REMOVE_MEMBERS_BLOCK}:{group_id}"] = {
            PING_REMOVE_MEMBERS_ACTION: {
                "type": "multi_static_select",
                "selected_options": [{"value": v} for v in remove_values],
            }
        }
    return {"private_metadata": str(group_id), "state": {"values": values}}


def test_members_view_has_submit_and_callback(db):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    add_member(group.id, TEAM, BOB, ALICE)
    client = Mock()
    body = {
        "team": {"id": TEAM},
        "user": {"id": ALICE},
        "actions": [{"value": str(group.id)}],
        "trigger_id": "T1",
    }

    ping_handlers.handle_ping_group_members_open(Mock(), body, client)

    view = client.views_push.call_args.kwargs["view"]
    assert view["callback_id"] == PING_GROUP_MEMBERS_CALLBACK
    assert view["submit"]["text"] == "Save"
    assert view["private_metadata"] == str(group.id)


def test_members_submit_adds_selected_users(db):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    ack = Mock()

    ping_handlers.handle_ping_group_members_submit(
        ack, _submit_body(), _submit_view(group.id, add_values=[BOB]), Mock()
    )

    assert list_live_members(group.id) == [(TEAM, BOB)]
    ack.assert_called_once()
    kwargs = ack.call_args.kwargs
    assert kwargs["response_action"] == "update"
    assert BOB in str(kwargs["view"]["blocks"])


def test_members_submit_removes_selected_users_stamped(db):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    add_member(group.id, TEAM, BOB, ALICE)
    ack = Mock()

    ping_handlers.handle_ping_group_members_submit(
        ack, _submit_body(), _submit_view(group.id, remove_values=[BOB]), Mock()
    )

    assert list_live_members(group.id) == []
    ack.assert_called_once()
    assert ack.call_args.kwargs["response_action"] == "update"
    with Session(db) as session:
        rows = session.exec(
            select(PingGroupMember).where(PingGroupMember.slack_user_id == BOB)
        ).all()
    assert len(rows) == 1
    assert rows[0].removed_at is not None
    assert rows[0].removed_by_slack_user_id == ALICE


@pytest.mark.parametrize(
    "view",
    [
        _submit_view(0),
        _submit_view(0, add_values=[], remove_values=[]),
    ],
    ids=["no-input-values", "empty-selections"],
)
def test_members_submit_empty_is_noop(db, view):
    group = create_ping_group(TEAM, "raid-night", ALICE)
    add_member(group.id, TEAM, BOB, ALICE)
    view["private_metadata"] = str(group.id)
    ack = Mock()

    ping_handlers.handle_ping_group_members_submit(ack, _submit_body(), view, Mock())

    assert list_live_members(group.id) == [(TEAM, BOB)]
    ack.assert_called_once()
    kwargs = ack.call_args.kwargs
    assert kwargs["response_action"] == "update"
    assert "errors" not in kwargs

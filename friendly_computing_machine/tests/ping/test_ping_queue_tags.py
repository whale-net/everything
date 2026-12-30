"""Ping queue tags: live groups stored by id, deleted groups refused."""

import datetime
import json
from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.bot import app as app_mod


class _FakeApp:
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
    queue as queue_handlers,
)
from friendly_computing_machine.src.friendly_computing_machine.db import (  # noqa: E402
    util as db_util,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (  # noqa: E402
    add_member,
    create_ping_group,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (  # noqa: E402
    list_mentions,
    list_tags,
    open_queue,
    tag_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingGroupMember,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_publish import (
    publish_queue,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)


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
        tables=[
            PingGroup.__table__,
            PingGroupMember.__table__,
            PingQueue.__table__,
            PingQueueDecline.__table__,
            PingQueueLateInterest.__table__,
            PingQueueSignup.__table__,
            PingQueueTag.__table__,
            PingQueueMention.__table__,
        ],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _group(name):
    return create_ping_group(TEAM, name, CREATOR)


def _group_with_members(name, user_ids):
    group = _group(name)
    for user_id in user_ids:
        assert add_member(group.id, TEAM, user_id, CREATOR)
    return group


def _queue():
    return open_queue(TEAM, CHANNEL, CREATOR, datetime.timedelta(minutes=10), NOW)


def _tag_count(db):
    with Session(db) as session:
        return session.exec(select(func.count()).select_from(PingQueueTag)).one()


def test_tag_selected_live_groups(db):
    first = _group("raiders")
    second = _group("healers")
    queue = _queue()

    tagged = tag_groups(queue.id, [first.id, second.id], CREATOR, NOW)

    assert tagged == [first.id, second.id]
    tags = list_tags(queue.id)
    assert [t.ping_group_id for t in tags] == [first.id, second.id]


def test_tag_none_allowed(db):
    queue = _queue()

    assert tag_groups(queue.id, [], CREATOR, NOW) == []
    assert list_tags(queue.id) == []
    assert _tag_count(db) == 0


def test_tag_deleted_group_refused(db):
    live = _group("raiders")
    deleted = _group("gone")
    assert soft_delete_ping_group(deleted.id, TEAM, CREATOR)
    queue = _queue()

    with pytest.raises(ValueError):
        tag_groups(queue.id, [live.id, deleted.id], CREATOR, NOW)

    assert list_tags(queue.id) == []
    assert _tag_count(db) == 0

    client = Mock()
    with pytest.raises(ValueError):
        publish_queue(
            client,
            TEAM,
            CHANNEL,
            CREATOR,
            datetime.timedelta(minutes=10),
            NOW,
            group_ids=(deleted.id,),
        )
    client.chat_postMessage.assert_not_called()


def test_tag_stores_group_id_not_name(db):
    group = _group("raiders")
    queue = _queue()

    tag_groups(queue.id, [group.id], CREATOR, NOW)

    (tag,) = list_tags(queue.id)
    assert tag.ping_group_id == group.id
    assert not hasattr(tag, "name")
    assert tag.tagged_by_slack_user_id == CREATOR
    assert tag.tagged_at.replace(tzinfo=None) == NOW.replace(tzinfo=None)


def _modal_client(member_ids=()):
    client = Mock()
    client.chat_postMessage.return_value = {"channel": CHANNEL, "ts": "111.222"}
    client.conversations_members.return_value = {
        "members": list(member_ids),
        "response_metadata": {"next_cursor": ""},
    }
    return client


def _open_modal():
    ack, respond, client = Mock(), Mock(), _modal_client()
    command = {
        "user_id": CREATOR,
        "team_id": TEAM,
        "channel_id": CHANNEL,
        "text": "",
        "trigger_id": "T1",
    }
    queue_handlers.handle_queue_command(ack, respond, command, client)
    return client.views_open.call_args.kwargs["view"]


def _group_block(view):
    for block in view["blocks"]:
        if block.get("block_id") == queue_handlers.PING_QUEUE_GROUPS_BLOCK:
            return block
    return None


def _submit(view, selected, client):
    values = {queue_handlers.PING_QUEUE_TITLE_BLOCK: {"value": {"value": None}}}
    if selected is not None:
        values[queue_handlers.PING_QUEUE_GROUPS_BLOCK] = {
            "value": {"selected_options": [{"value": str(g)} for g in selected]}
        }
    submit_view = {
        "private_metadata": view["private_metadata"],
        "state": {"values": values},
    }
    ack = Mock()
    body = {"user": {"id": CREATOR}, "team": {"id": TEAM}}
    queue_handlers.handle_queue_tag_submit(ack, body, submit_view, client)
    return ack


def _queues(db):
    with Session(db) as session:
        return list(session.exec(select(PingQueue)).all())


def test_tag_modal_is_multi_select_of_live_groups(db):
    first = _group("raiders")
    second = _group("healers")

    block = _group_block(_open_modal())

    assert block["element"]["type"] == "multi_static_select"
    assert block["optional"] is True
    assert [(o["text"]["text"], o["value"]) for o in block["element"]["options"]] == [
        ("raiders", str(first.id)),
        ("healers", str(second.id)),
    ]


def test_tag_modal_caps_options_at_slack_limit(db):
    groups = [_group(f"group-{i:03d}") for i in range(101)]

    options = _group_block(_open_modal())["element"]["options"]

    assert len(options) == 100
    assert [o["value"] for o in options] == [str(g.id) for g in groups[:100]]


def test_deleted_group_not_offered(db):
    live = _group("raiders")
    gone = _group("gone")
    assert soft_delete_ping_group(gone.id, TEAM, CREATOR)

    options = _group_block(_open_modal())["element"]["options"]

    assert [o["value"] for o in options] == [str(live.id)]


def test_submit_tags_each_selected_group(db):
    first = _group_with_members("raiders", ["U_A"])
    second = _group_with_members("healers", ["U_B"])
    view = _open_modal()
    client = _modal_client(member_ids=["U_A", "U_B"])

    ack = _submit(view, [first.id, second.id], client)

    ack.assert_called_once_with()
    (queue,) = _queues(db)
    assert [t.ping_group_id for t in list_tags(queue.id)] == [first.id, second.id]
    assert sorted((m.slack_user_id, m.ping_group_id) for m in list_mentions(queue.id)) == [
        ("U_A", first.id),
        ("U_B", second.id),
    ]
    post = client.chat_postMessage.call_args.kwargs
    post_text = post["text"] + " " + " ".join(
        b.get("text", {}).get("text", "") for b in post["blocks"] if isinstance(b, dict)
    )
    assert "<@U_A>" in post_text
    assert "<@U_B>" in post_text


@pytest.mark.parametrize("selected", [None, []], ids=["block-omitted", "none-selected"])
def test_submit_with_no_groups_is_allowed(db, selected):
    view = _open_modal()
    client = _modal_client()

    ack = _submit(view, selected, client)

    ack.assert_called_once_with()
    client.chat_postMessage.assert_called_once()
    (queue,) = _queues(db)
    assert list_tags(queue.id) == []

"""Ping queue mentions: reached pinged in post, unreached listed, never DM'd."""

import datetime

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    add_member,
    create_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    list_mentions,
    list_tags,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingGroupMember,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueMessageEdit,
    PingQueueSignup,
    PingQueueTag,
    SlackEditWait,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_publish import (
    publish_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    tick_ping_queues,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
NOW = datetime.datetime(2026, 12, 28, 12, 0, tzinfo=datetime.UTC)


class FakeSlackClient:
    """Records posts/updates/opens; serves channel members paginated."""

    def __init__(self, member_pages=()):
        self.member_pages = list(member_pages)
        self.posts = []
        self.updates = []
        self.conversations_open_calls = []
        self.conversations_members_calls = []

    def conversations_members(self, channel=None, cursor=None):
        self.conversations_members_calls.append({"channel": channel, "cursor": cursor})
        index = 0 if cursor is None else int(cursor)
        members = self.member_pages[index] if index < len(self.member_pages) else []
        next_cursor = str(index + 1) if index + 1 < len(self.member_pages) else ""
        return {"members": members, "response_metadata": {"next_cursor": next_cursor}}

    def chat_postMessage(self, channel=None, text=None, blocks=None, **kwargs):
        self.posts.append({"channel": channel, "text": text, "blocks": blocks, **kwargs})
        return {"channel": channel, "ts": "111.222"}

    def chat_update(self, channel=None, ts=None, text=None, blocks=None, **kwargs):
        self.updates.append({"channel": channel, "ts": ts, "text": text, "blocks": blocks, **kwargs})
        return {"ok": True}

    def conversations_open(self, **kwargs):
        self.conversations_open_calls.append(kwargs)
        return {"channel": {"id": "D_DM"}}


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
            PingQueueMessageEdit.__table__,
            SlackEditWait.__table__,
        ],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _group(name, user_ids=()):
    group = create_ping_group(TEAM, name, CREATOR)
    for user_id in user_ids:
        assert add_member(group.id, TEAM, user_id, CREATOR)
    return group


def _publish(client, group_ids):
    return publish_queue(
        client, TEAM, CHANNEL, CREATOR, datetime.timedelta(minutes=10), NOW, group_ids=group_ids
    )


def _post_text(client):
    post = client.posts[-1]
    blocks = post["blocks"] or []
    return post["text"] + " " + " ".join(
        b.get("text", {}).get("text", "") for b in blocks if isinstance(b, dict)
    )


def test_reached_member_mentioned_and_recorded(db):
    group = _group("raiders", ["U_IN"])
    client = FakeSlackClient(member_pages=[["U_OTHER"], ["U_IN"]])

    queue = _publish(client, (group.id,))

    assert "<@U_IN>" in _post_text(client)
    assert [c["cursor"] for c in client.conversations_members_calls] == [None, "1"]
    mentions = list_mentions(queue.id)
    assert [(m.slack_user_id, m.reached, m.ping_group_id) for m in mentions] == [
        ("U_IN", True, group.id)
    ]
    assert [t.ping_group_id for t in list_tags(queue.id)] == [group.id]


def test_unreached_member_listed_no_dm(db):
    group = _group("raiders", ["U_OUT"])
    client = FakeSlackClient(member_pages=[["U_SOMEONE_ELSE"]])

    queue = _publish(client, (group.id,))

    text = _post_text(client)
    assert "Not reached" in text
    assert "<@U_OUT>" in text
    assert [(m.slack_user_id, m.reached) for m in list_mentions(queue.id)] == [("U_OUT", False)]
    assert client.conversations_open_calls == []
    assert [p["channel"] for p in client.posts] == [CHANNEL]


def test_member_in_two_groups_mentioned_once(db):
    first = _group("raiders", ["U_BOTH"])
    second = _group("healers", ["U_BOTH"])
    client = FakeSlackClient(member_pages=[["U_BOTH"]])

    queue = _publish(client, (first.id, second.id))

    # _post_text concatenates the fallback text and the blocks, so one
    # mention in the posted message appears once in each.
    assert client.posts[-1]["text"].count("<@U_BOTH>") == 1
    blocks = client.posts[-1]["blocks"] or []
    block_text = " ".join(
        b.get("text", {}).get("text", "") for b in blocks if isinstance(b, dict)
    )
    assert block_text.count("<@U_BOTH>") == 1
    mentions = list_mentions(queue.id)
    assert [(m.slack_user_id, m.reached) for m in mentions] == [("U_BOTH", True)]
    assert [t.ping_group_id for t in list_tags(queue.id)] == [first.id, second.id]


def test_group_without_live_members_adds_nothing(db):
    group = _group("empty")
    client = FakeSlackClient(member_pages=[["U_IN"]])

    queue = _publish(client, (group.id,))

    assert len(client.posts) == 1
    assert list_mentions(queue.id) == []
    assert [t.ping_group_id for t in list_tags(queue.id)] == [group.id]
    assert client.conversations_members_calls == []


def test_tick_rerender_adds_no_mentions(db):
    group = _group("raiders", ["U_IN", "U_OUT"])
    client = FakeSlackClient(member_pages=[["U_IN"]])
    queue = _publish(client, (group.id,))
    before = [(m.id, m.slack_user_id, m.reached) for m in list_mentions(queue.id)]
    assert len(client.posts) == 1
    client.conversations_members_calls.clear()

    tick_ping_queues(client, NOW + datetime.timedelta(minutes=1))

    assert len(client.posts) == 1
    assert len(client.updates) == 1
    assert client.conversations_members_calls == []
    assert [(m.id, m.slack_user_id, m.reached) for m in list_mentions(queue.id)] == before

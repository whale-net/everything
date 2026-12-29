"""Ping queue tags: live groups stored by id, deleted groups refused."""

import datetime
from unittest.mock import Mock

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    create_ping_group,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    list_tags,
    open_queue,
    tag_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingGroupMember,
    PingQueue,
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
            PingQueueSignup.__table__,
            PingQueueTag.__table__,
            PingQueueMention.__table__,
        ],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _group(name):
    return create_ping_group(TEAM, name, CREATOR)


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

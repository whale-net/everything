"""Ping queue handlers: tag menu flow, duration refusals, join, creator close.

The bolt App singleton is replaced with a passthrough fake before the handler
module is imported, so each handler is a plain callable. The DAL runs against
an in-memory SQLite DB reached through the engine singleton.
"""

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
from friendly_computing_machine.src.friendly_computing_machine.models.base import (  # noqa: E402
    Base,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (  # noqa: E402
    PingGroup,
    PingGroupMember,
    PingQueue,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_publish import (  # noqa: E402
    publish_queue,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
OTHER = "U_BOB"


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


def _client():
    client = Mock()
    client.chat_postMessage.return_value = {"channel": CHANNEL, "ts": "111.222"}
    return client


def _command(text=""):
    return {
        "user_id": CREATOR,
        "team_id": TEAM,
        "channel_id": CHANNEL,
        "text": text,
        "trigger_id": "T1",
    }


def _queue_rows(db):
    with Session(db) as session:
        return list(session.exec(select(PingQueue)).all())


def _signup_count(db) -> int:
    with Session(db) as session:
        return session.exec(select(func.count()).select_from(PingQueueSignup)).one()


def _block_text(blocks) -> str:
    return " ".join(
        b.get("text", {}).get("text", "") for b in blocks if isinstance(b, dict)
    )


def _posted_queue(db):
    client = _client()
    queue = publish_queue(
        client,
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=10),
        datetime.datetime.now(datetime.UTC),
    )
    return queue


def test_queue_command_opens_tag_menu_then_posts_default_ten_minutes(db):
    ack, respond, client = Mock(), Mock(), _client()
    queue_handlers.handle_queue_command(ack, respond, _command(""), client)

    ack.assert_called_once()
    client.chat_postMessage.assert_not_called()
    assert _queue_rows(db) == []
    view = client.views_open.call_args.kwargs["view"]
    assert view["callback_id"] == queue_handlers.PING_QUEUE_TAG_CALLBACK
    metadata = json.loads(view["private_metadata"])
    assert metadata["duration_minutes"] == 10
    assert metadata["channel_id"] == CHANNEL

    submit_view = {
        "private_metadata": view["private_metadata"],
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_TITLE_BLOCK: {"value": {"value": "Raid night"}},
                queue_handlers.PING_QUEUE_GROUPS_BLOCK: {
                    "value": {"selected_options": []}
                },
            }
        },
    }
    body = {"user": {"id": CREATOR}, "team": {"id": TEAM}}
    ack2 = Mock()
    queue_handlers.handle_queue_tag_submit(ack2, body, submit_view, client)

    ack2.assert_called_once()
    client.chat_postMessage.assert_called_once()
    post_kwargs = client.chat_postMessage.call_args.kwargs
    assert post_kwargs["channel"] == CHANNEL
    assert "10 minutes remain" in _block_text(post_kwargs["blocks"])

    rows = _queue_rows(db)
    assert len(rows) == 1
    assert rows[0].slack_message_ts == "111.222"
    assert rows[0].title == "Raid night"
    assert rows[0].close_at - rows[0].opened_at == datetime.timedelta(minutes=10)


def test_queue_duration_bounds_refused(db):
    for text in ("0m", "121m", "soon"):
        ack, respond, client = Mock(), Mock(), _client()
        queue_handlers.handle_queue_command(ack, respond, _command(text), client)
        ack.assert_called_once()
        respond.assert_called_once()
        assert respond.call_args.kwargs["response_type"] == "ephemeral"
        client.views_open.assert_not_called()
        client.chat_postMessage.assert_not_called()
    assert _queue_rows(db) == []


def test_usage_reply_states_format_range_default():
    ack, respond, client = Mock(), Mock(), _client()
    queue_handlers.handle_queue_command(ack, respond, _command("soon"), client)
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    text = respond.call_args.kwargs["text"]
    assert text == queue_handlers.USAGE
    assert "/queue 30m" in text
    assert "1-120 minutes" in text
    assert "default is 10 minutes" in text


def test_join_action_acks_and_rerenders(db):
    queue = _posted_queue(db)
    ack, client = Mock(), Mock()
    body = {
        "user": {"id": OTHER},
        "team": {"id": TEAM},
        "actions": [{"value": str(queue.id)}],
    }
    queue_handlers.handle_queue_join(ack, body, client)

    ack.assert_called_once()
    client.chat_update.assert_called_once()
    assert client.chat_update.call_args.kwargs["ts"] == "111.222"
    assert _signup_count(db) == 1


def test_close_action_non_creator_refused_queue_unchanged(db):
    queue = _posted_queue(db)
    ack, respond, client = Mock(), Mock(), Mock()
    body = {
        "user": {"id": OTHER},
        "team": {"id": TEAM},
        "actions": [{"value": str(queue.id)}],
    }
    queue_handlers.handle_queue_close(ack, body, respond, client)

    ack.assert_called_once()
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    client.chat_update.assert_not_called()
    rows = _queue_rows(db)
    assert rows[0].closed_at is None
    assert rows[0].close_reason is None


def test_close_action_creator_closes(db):
    queue = _posted_queue(db)
    ack, respond, client = Mock(), Mock(), Mock()
    body = {
        "user": {"id": CREATOR},
        "team": {"id": TEAM},
        "actions": [{"value": str(queue.id)}],
    }
    queue_handlers.handle_queue_close(ack, body, respond, client)

    ack.assert_called_once()
    respond.assert_not_called()
    client.chat_update.assert_called_once()
    assert "Closed" in _block_text(client.chat_update.call_args.kwargs["blocks"])
    rows = _queue_rows(db)
    assert rows[0].closed_at is not None
    assert rows[0].close_reason == "creator"


def test_tag_submit_passes_selected_group_ids(monkeypatch):
    publish = Mock()
    monkeypatch.setattr(queue_handlers, "publish_queue", publish)
    ack, client = Mock(), Mock()
    view = {
        "private_metadata": json.dumps(
            {"channel_id": CHANNEL, "team_id": TEAM, "duration_minutes": 10}
        ),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_GROUPS_BLOCK: {
                    "value": {"selected_options": [{"value": "3"}, {"value": "5"}]}
                }
            }
        },
    }
    body = {"user": {"id": CREATOR}, "team": {"id": TEAM}}

    queue_handlers.handle_queue_tag_submit(ack, body, view, client)

    ack.assert_called_once_with()
    publish.assert_called_once()
    assert publish.call_args.args[1:4] == (TEAM, CHANNEL, CREATOR)
    assert publish.call_args.kwargs["group_ids"] == (3, 5)

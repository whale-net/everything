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
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueMessageEdit,
    PingQueueSignup,
    PingQueueTag,
    SlackEditWait,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (  # noqa: E402
    REPING_MAX_DELAY,
    REPING_MIN_DELAY,
    WITHDRAW_GRACE,
    close_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_publish import (  # noqa: E402
    publish_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (  # noqa: E402
    PING_QUEUE_JOIN_ACTION,
    PING_QUEUE_JOIN_OPTION_ACTION,
    PING_QUEUE_LATE_INTEREST_ACTION,
    PING_QUEUE_REPING_ACTION,
)

TEAM = "T_PING"
CHANNEL = "C_GENERAL"
CREATOR = "U_CREATOR"
OTHER = "U_BOB"
THIRD = "U_CAROL"
FOURTH = "U_DAVE"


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


def _action_ids(blocks) -> list[str]:
    ids = []
    for block in blocks:
        if isinstance(block, dict) and block.get("type") == "actions":
            for el in block.get("elements", []):
                if isinstance(el, dict) and "action_id" in el:
                    ids.append(el["action_id"])
    return ids


def _action_body(user_id, queue_id):
    return {
        "user": {"id": user_id},
        "team": {"id": TEAM},
        "actions": [{"value": str(queue_id)}],
    }


def _posted_queue(db, capacity=None, now=None):
    client = _client()
    queue = publish_queue(
        client,
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=10),
        now or datetime.datetime.now(datetime.UTC),
        capacity=capacity,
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
    dur_block = next(
        b
        for b in view["blocks"]
        if b.get("block_id") == queue_handlers.PING_QUEUE_DURATION_BLOCK
    )
    assert dur_block["element"]["initial_value"] == "10"
    metadata = json.loads(view["private_metadata"])
    assert metadata["duration_minutes"] == 10
    assert metadata["channel_id"] == CHANNEL

    submit_view = {
        "private_metadata": view["private_metadata"],
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_TITLE_BLOCK: {"value": {"value": "Raid night"}},
                queue_handlers.PING_QUEUE_DURATION_BLOCK: {"value": {"value": ""}},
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


def test_queue_command_refuses_duration_and_invalid_args(db):
    for text in ("30m", "0m", "121m", "+4 20m", "soon"):
        ack, respond, client = Mock(), Mock(), _client()
        queue_handlers.handle_queue_command(ack, respond, _command(text), client)
        ack.assert_called_once()
        respond.assert_called_once()
        assert respond.call_args.kwargs["response_type"] == "ephemeral"
        client.views_open.assert_not_called()
        client.chat_postMessage.assert_not_called()
    assert _queue_rows(db) == []


def test_modal_submit_sets_duration_and_rejects_invalid(monkeypatch):
    publish = Mock()
    monkeypatch.setattr(queue_handlers, "publish_queue", publish)

    ack, client = Mock(), Mock()
    valid_view = {
        "private_metadata": json.dumps(
            {"channel_id": CHANNEL, "team_id": TEAM, "duration_minutes": 10}
        ),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_DURATION_BLOCK: {"value": {"value": "30"}},
            }
        },
    }
    queue_handlers.handle_queue_tag_submit(
        ack, {"user": {"id": CREATOR}, "team": {"id": TEAM}}, valid_view, client
    )
    ack.assert_called_once_with()
    assert publish.call_args.args[4] == datetime.timedelta(minutes=30)

    publish.reset_mock()
    for bad in ("0", "121", "-5", "30m", "abc"):
        ack, client = Mock(), Mock()
        bad_view = {
            "private_metadata": json.dumps(
                {"channel_id": CHANNEL, "team_id": TEAM, "duration_minutes": 10}
            ),
            "state": {
                "values": {
                    queue_handlers.PING_QUEUE_DURATION_BLOCK: {"value": {"value": bad}},
                }
            },
        }
        queue_handlers.handle_queue_tag_submit(
            ack, {"user": {"id": CREATOR}, "team": {"id": TEAM}}, bad_view, client
        )
        ack.assert_called_once()
        assert ack.call_args.kwargs["response_action"] == "errors"
        assert queue_handlers.PING_QUEUE_DURATION_BLOCK in ack.call_args.kwargs["errors"]
    publish.assert_not_called()


def test_usage_reply_states_modal_duration_range_default():
    ack, respond, client = Mock(), Mock(), _client()
    queue_handlers.handle_queue_command(ack, respond, _command("soon"), client)
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    text = respond.call_args.kwargs["text"]
    assert text == queue_handlers.USAGE
    assert "pop-up menu" in text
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
    monkeypatch.setattr(queue_handlers, "find_recent_group_pings", lambda *a, **k: [])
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


@pytest.mark.parametrize(
    "text,expected",
    [
        ("", (10, None)),
        ("   ", (10, None)),
        ("+4", (10, 4)),
        ("+1", (10, 1)),
        ("30m", None),
        ("1m", None),
        ("120m", None),
        ("+4 30m", None),
        ("30m +4", None),
        ("0m", None),
        ("121m", None),
        ("+0", None),
        ("+-2", None),
        ("-2", None),
        ("+4 +5", None),
        ("10m 20m", None),
        ("soon", None),
        ("+4 soon", None),
    ],
)
def test_parse_queue_args(text, expected):
    assert queue_handlers.parse_queue_args(text) == expected


def test_parse_queue_duration_minutes_wrapper():
    assert queue_handlers.parse_queue_duration_minutes("+4") == 10
    assert queue_handlers.parse_queue_duration_minutes("+4 25m") is None
    assert queue_handlers.parse_queue_duration_minutes("+0") is None


def test_usage_documents_capacity_option():
    text = queue_handlers.USAGE
    assert "+<P>" in text
    assert "/queue +4" in text


def test_queue_command_prefills_capacity_and_submit_persists_duration_and_capacity(db):
    ack, respond, client = Mock(), Mock(), _client()
    queue_handlers.handle_queue_command(ack, respond, _command("+4"), client)

    ack.assert_called_once()
    view = client.views_open.call_args.kwargs["view"]
    metadata = json.loads(view["private_metadata"])
    assert metadata["duration_minutes"] == 10
    assert metadata["capacity"] == 4
    dur_block = next(
        b
        for b in view["blocks"]
        if b.get("block_id") == queue_handlers.PING_QUEUE_DURATION_BLOCK
    )
    assert dur_block["element"]["initial_value"] == "10"
    cap_block = next(
        b for b in view["blocks"] if b.get("block_id") == queue_handlers.PING_QUEUE_CAPACITY_BLOCK
    )
    assert cap_block["element"]["initial_value"] == "4"

    submit_view = {
        "private_metadata": view["private_metadata"],
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_TITLE_BLOCK: {"value": {"value": "Comp"}},
                queue_handlers.PING_QUEUE_DURATION_BLOCK: {"value": {"value": "20"}},
                queue_handlers.PING_QUEUE_CAPACITY_BLOCK: {"value": {"value": "3"}},
                queue_handlers.PING_QUEUE_GROUPS_BLOCK: {"value": {"selected_options": []}},
            }
        },
    }
    ack2 = Mock()
    queue_handlers.handle_queue_tag_submit(
        ack2, {"user": {"id": CREATOR}, "team": {"id": TEAM}}, submit_view, client
    )

    ack2.assert_called_once_with()
    rows = _queue_rows(db)
    assert len(rows) == 1
    assert rows[0].capacity == 3
    assert rows[0].close_at - rows[0].opened_at == datetime.timedelta(minutes=20)


def test_modal_submit_rejects_invalid_capacity(monkeypatch):
    publish = Mock()
    monkeypatch.setattr(queue_handlers, "publish_queue", publish)
    for bad in ("0", "-3", "abc"):
        ack, client = Mock(), Mock()
        view = {
            "private_metadata": json.dumps(
                {"channel_id": CHANNEL, "team_id": TEAM, "duration_minutes": 10}
            ),
            "state": {
                "values": {
                    queue_handlers.PING_QUEUE_CAPACITY_BLOCK: {"value": {"value": bad}},
                }
            },
        }
        queue_handlers.handle_queue_tag_submit(
            ack, {"user": {"id": CREATOR}, "team": {"id": TEAM}}, view, client
        )
        ack.assert_called_once()
        assert ack.call_args.kwargs["response_action"] == "errors"
        assert queue_handlers.PING_QUEUE_CAPACITY_BLOCK in ack.call_args.kwargs["errors"]
    publish.assert_not_called()


def test_join_capacity_full_thread_alert_and_refusals(db, monkeypatch):
    now = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=2, now=now)
    monkeypatch.setattr(queue_handlers, "_now", lambda: now)

    # Creator cannot take one of the +N spots.
    ack_c, respond_c, client_c = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_join(
        ack_c, _action_body(CREATOR, queue.id), client_c, respond=respond_c
    )
    ack_c.assert_called_once()
    respond_c.assert_called_once()
    assert respond_c.call_args.kwargs["response_type"] == "ephemeral"
    assert "creator" in respond_c.call_args.kwargs["text"].lower()
    client_c.chat_update.assert_not_called()
    client_c.chat_postMessage.assert_not_called()

    # First player joins -> updates message, no full thread alert yet.
    ack1, respond1, client1 = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_join(
        ack1, _action_body(OTHER, queue.id), client1, respond=respond1
    )
    client1.chat_update.assert_called_once()
    client1.chat_postMessage.assert_not_called()
    respond1.assert_not_called()

    # Second player fills the queue -> updates message and posts thread reply mentioning creator.
    ack2, respond2, client2 = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_join(
        ack2, _action_body(THIRD, queue.id), client2, respond=respond2
    )
    client2.chat_update.assert_called_once()
    client2.chat_postMessage.assert_called_once()
    reply_kwargs = client2.chat_postMessage.call_args.kwargs
    assert reply_kwargs["channel"] == CHANNEL
    assert reply_kwargs["thread_ts"] == "111.222"
    assert f"<@{CREATOR}>" in reply_kwargs["text"]
    respond2.assert_not_called()

    # Subsequent join gets FULL / NOT_OPEN ephemeral refusal.
    ack3, respond3, client3 = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_join(
        ack3, _action_body(FOURTH, queue.id), client3, respond=respond3
    )
    respond3.assert_called_once()
    assert respond3.call_args.kwargs["response_type"] == "ephemeral"
    assert any(
        word in respond3.call_args.kwargs["text"].lower()
        for word in ("full", "no longer open")
    )
    client3.chat_update.assert_not_called()
    client3.chat_postMessage.assert_not_called()


def test_leave_within_grace_withdraws_and_reopens_full_queue(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=1, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)

    # Single spot filled -> queue auto-closes as full.
    client_join = Mock()
    queue_handlers.handle_queue_join(
        Mock(), _action_body(OTHER, queue.id), client_join, respond=Mock()
    )
    assert _queue_rows(db)[0].closed_at is not None

    # Leave 2 minutes later (within grace and before expiry) -> reopens queue.
    monkeypatch.setattr(
        queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=2)
    )
    ack, respond, client = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_leave(ack, _action_body(OTHER, queue.id), respond, client)

    ack.assert_called_once()
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    assert "open again" in respond.call_args.kwargs["text"].lower()
    client.chat_update.assert_called_once()
    blocks = client.chat_update.call_args.kwargs["blocks"]
    assert PING_QUEUE_JOIN_ACTION in _action_ids(blocks)
    assert _queue_rows(db)[0].closed_at is None


def test_leave_after_grace_and_non_member_refused(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=2, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)

    queue_handlers.handle_queue_join(
        Mock(), _action_body(OTHER, queue.id), Mock(), respond=Mock()
    )

    # User who never joined gets ephemeral refusal.
    ack_nm, respond_nm, client_nm = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_leave(
        ack_nm, _action_body(THIRD, queue.id), respond_nm, client_nm
    )
    respond_nm.assert_called_once()
    assert respond_nm.call_args.kwargs["response_type"] == "ephemeral"
    assert "not signed up" in respond_nm.call_args.kwargs["text"].lower()
    client_nm.chat_update.assert_not_called()

    # After 15m grace window, leaving is refused ephemerally.
    monkeypatch.setattr(
        queue_handlers,
        "_now",
        lambda: t0 + WITHDRAW_GRACE + datetime.timedelta(seconds=1),
    )
    ack, respond, client = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_leave(ack, _action_body(OTHER, queue.id), respond, client)
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    assert "15 minutes" in respond.call_args.kwargs["text"]
    client.chat_update.assert_not_called()


def test_reping_window_creator_only_and_single_use(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)

    queue_handlers.handle_queue_join(
        Mock(), _action_body(OTHER, queue.id), Mock(), respond=Mock()
    )
    queue_handlers.handle_queue_join(
        Mock(), _action_body(THIRD, queue.id), Mock(), respond=Mock()
    )
    closed_at = t0 + datetime.timedelta(minutes=1)
    close_queue(queue.id, "creator", CREATOR, closed_at)

    # Too soon (< 5m after close).
    monkeypatch.setattr(
        queue_handlers,
        "_now",
        lambda: closed_at + REPING_MIN_DELAY - datetime.timedelta(seconds=1),
    )
    ack_ts, respond_ts, client_ts = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_reping(
        ack_ts, _action_body(CREATOR, queue.id), respond_ts, client_ts
    )
    respond_ts.assert_called_once()
    assert respond_ts.call_args.kwargs["response_type"] == "ephemeral"
    assert "too soon" in respond_ts.call_args.kwargs["text"].lower()
    client_ts.chat_postMessage.assert_not_called()

    # Non-creator inside window refused.
    monkeypatch.setattr(
        queue_handlers,
        "_now",
        lambda: closed_at + REPING_MIN_DELAY + datetime.timedelta(minutes=1),
    )
    ack_nc, respond_nc, client_nc = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_reping(
        ack_nc, _action_body(OTHER, queue.id), respond_nc, client_nc
    )
    respond_nc.assert_called_once()
    assert respond_nc.call_args.kwargs["response_type"] == "ephemeral"
    assert "creator" in respond_nc.call_args.kwargs["text"].lower()
    client_nc.chat_postMessage.assert_not_called()

    # Creator inside 5m-2h window posts thread reply mentioning all accepted signups and removes button.
    ack_ok, respond_ok, client_ok = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_reping(
        ack_ok, _action_body(CREATOR, queue.id), respond_ok, client_ok
    )
    respond_ok.assert_not_called()
    client_ok.chat_postMessage.assert_called_once()
    reply_kwargs = client_ok.chat_postMessage.call_args.kwargs
    assert reply_kwargs["channel"] == CHANNEL
    assert reply_kwargs["thread_ts"] == "111.222"
    assert f"<@{OTHER}>" in reply_kwargs["text"]
    assert f"<@{THIRD}>" in reply_kwargs["text"]
    client_ok.chat_update.assert_called_once()
    assert PING_QUEUE_REPING_ACTION not in _action_ids(
        client_ok.chat_update.call_args.kwargs["blocks"]
    )

    # Second re-ping refused ephemerally.
    ack_dup, respond_dup, client_dup = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_reping(
        ack_dup, _action_body(CREATOR, queue.id), respond_dup, client_dup
    )
    respond_dup.assert_called_once()
    assert respond_dup.call_args.kwargs["response_type"] == "ephemeral"
    assert "already" in respond_dup.call_args.kwargs["text"].lower()
    client_dup.chat_postMessage.assert_not_called()


def test_reping_too_late_refused(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    close_queue(queue.id, "creator", CREATOR, t0)
    monkeypatch.setattr(
        queue_handlers,
        "_now",
        lambda: t0 + REPING_MAX_DELAY + datetime.timedelta(seconds=1),
    )

    ack, respond, client = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_reping(
        ack, _action_body(CREATOR, queue.id), respond, client
    )
    ack.assert_called_once()
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    assert "window" in respond.call_args.kwargs["text"].lower()
    client.chat_postMessage.assert_not_called()


def test_join_with_option_button_opens_modal_and_saves_eta(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)

    # Open queue message includes Join with option button.
    client_open = _client()
    queue_handlers.redraw_queue_message(queue.id, client_open, now=t0)
    assert PING_QUEUE_JOIN_OPTION_ACTION in _action_ids(
        client_open.chat_update.call_args.kwargs["blocks"]
    )

    # Pressing Join with option opens modal.
    ack, client = Mock(), _client()
    body = {
        "user": {"id": OTHER},
        "team": {"id": TEAM},
        "trigger_id": "TRIG_1",
        "actions": [{"value": str(queue.id)}],
    }
    queue_handlers.handle_queue_join_option(ack, body, client)
    ack.assert_called_once()
    view = client.views_open.call_args.kwargs["view"]
    assert view["callback_id"] == queue_handlers.PING_QUEUE_JOIN_OPTION_CALLBACK

    # Submitting valid ETA records signup and renders ETA + rationale in roster.
    submit_view = {
        "private_metadata": view["private_metadata"],
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_ETA_MINUTES_BLOCK: {"value": {"value": "20"}},
                queue_handlers.PING_QUEUE_ETA_NOTE_BLOCK: {
                    "value": {"value": "Finishing dinner"}
                },
            }
        },
    }
    ack2 = Mock()
    queue_handlers.handle_queue_join_option_submit(
        ack2, {"user": {"id": OTHER}, "team": {"id": TEAM}}, submit_view, client
    )
    ack2.assert_called_once_with()
    client.chat_update.assert_called_once()
    roster_text = _block_text(client.chat_update.call_args.kwargs["blocks"])
    assert "needs 20m" in roster_text
    assert "Finishing dinner" in roster_text

    with Session(db) as session:
        signup = session.exec(select(PingQueueSignup)).one()
        assert signup.slack_user_id == OTHER
        assert signup.eta_at.replace(tzinfo=datetime.UTC) == t0 + datetime.timedelta(
            minutes=20
        )
        assert signup.eta_note == "Finishing dinner"
        assert signup.eta_pinged_at is None


def test_join_with_option_rejects_invalid_minutes(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)

    for bad in ("", "0", "181", "-5", "20m", "soon"):
        ack, client = Mock(), Mock()
        view = {
            "private_metadata": json.dumps({"queue_id": queue.id, "team_id": TEAM}),
            "state": {
                "values": {
                    queue_handlers.PING_QUEUE_ETA_MINUTES_BLOCK: {
                        "value": {"value": bad}
                    },
                }
            },
        }
        queue_handlers.handle_queue_join_option_submit(
            ack, {"user": {"id": OTHER}, "team": {"id": TEAM}}, view, client
        )
        ack.assert_called_once()
        assert ack.call_args.kwargs["response_action"] == "errors"
        assert (
            queue_handlers.PING_QUEUE_ETA_MINUTES_BLOCK
            in ack.call_args.kwargs["errors"]
        )
        client.chat_update.assert_not_called()
    assert _signup_count(db) == 0


def test_join_after_expiry_closes_refreshes_and_notifies_user(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=15))

    ack, respond, client = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_join(
        ack, _action_body(OTHER, queue.id), client, respond=respond
    )
    ack.assert_called_once()
    assert _signup_count(db) == 0
    client.chat_update.assert_called_once()
    updated_blocks = client.chat_update.call_args.kwargs["blocks"]
    assert "Queue Closed" in _block_text(updated_blocks)
    assert PING_QUEUE_LATE_INTEREST_ACTION in _action_ids(updated_blocks)
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    assert "closed" in respond.call_args.kwargs["text"].lower()
    assert "late reply, interested" in respond.call_args.kwargs["text"].lower()


def test_join_option_after_closed_skips_modal_and_notifies_user(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    close_queue(queue.id, "creator", CREATOR, t0 + datetime.timedelta(minutes=2))
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=3))

    ack, respond, client = Mock(), Mock(), Mock()
    body = _action_body(OTHER, queue.id)
    body["trigger_id"] = "TRIG_CLOSED"
    queue_handlers.handle_queue_join_option(ack, body, client, respond=respond)
    ack.assert_called_once()
    client.views_open.assert_not_called()
    respond.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    assert "closed" in respond.call_args.kwargs["text"].lower()


def test_join_fallback_to_post_ephemeral_when_respond_fails(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    close_queue(queue.id, "creator", CREATOR, t0 + datetime.timedelta(minutes=2))
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=3))

    ack, client = Mock(), Mock()
    respond = Mock(side_effect=RuntimeError("response_url expired"))
    queue_handlers.handle_queue_join(
        ack, _action_body(OTHER, queue.id), client, respond=respond
    )
    client.chat_postEphemeral.assert_called_once()
    kwargs = client.chat_postEphemeral.call_args.kwargs
    assert kwargs["channel"] == CHANNEL
    assert kwargs["user"] == OTHER
    assert "closed" in kwargs["text"].lower()


def test_late_interest_records_once_and_does_not_block_or_join(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=2, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=1))

    # Refused while queue is still open.
    ack_open, respond_open, client_open = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_late_interest(
        ack_open, _action_body(OTHER, queue.id), client_open, respond=respond_open
    )
    respond_open.assert_called_once()
    assert "still open" in respond_open.call_args.kwargs["text"].lower()
    client_open.chat_update.assert_not_called()

    close_queue(queue.id, "creator", CREATOR, t0 + datetime.timedelta(minutes=2))
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=5))

    # First click records non-blocking interest and updates the message.
    ack1, respond1, client1 = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_late_interest(
        ack1, _action_body(OTHER, queue.id), client1, respond=respond1
    )
    ack1.assert_called_once()
    assert _signup_count(db) == 0
    client1.chat_update.assert_called_once()
    updated_text = _block_text(client1.chat_update.call_args.kwargs["blocks"])
    assert "Late interest" in updated_text
    assert f"<@{OTHER}>" in updated_text
    respond1.assert_called_once()
    assert "non-blocking" in respond1.call_args.kwargs["text"].lower()

    # Duplicate click is idempotent.
    ack2, respond2, client2 = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_late_interest(
        ack2, _action_body(OTHER, queue.id), client2, respond=respond2
    )
    client2.chat_update.assert_not_called()
    respond2.assert_called_once()
    assert "already listed" in respond2.call_args.kwargs["text"].lower()
    with Session(db) as session:
        rows = list(session.exec(select(PingQueueLateInterest)).all())
        assert len(rows) == 1
        assert rows[0].slack_user_id == OTHER


def test_join_with_option_updates_existing_eta_without_losing_spot(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=1, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)

    # Initial join fills the queue.
    ack1, client1 = Mock(), _client()
    queue_handlers.handle_queue_join(ack1, _action_body(OTHER, queue.id), client1)
    assert _signup_count(db) == 1

    # Submitting Join with option updates the existing signup's ETA even though queue is full.
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=2))
    ack2, client2 = Mock(), _client()
    view = {
        "private_metadata": json.dumps({"queue_id": queue.id, "team_id": TEAM}),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_ETA_MINUTES_BLOCK: {"value": {"value": "15"}},
                queue_handlers.PING_QUEUE_ETA_NOTE_BLOCK: {"value": {"value": "Grabbing water"}},
            }
        },
    }
    queue_handlers.handle_queue_join_option_submit(
        ack2, {"user": {"id": OTHER}, "team": {"id": TEAM}}, view, client2
    )
    ack2.assert_called_once_with()
    client2.chat_update.assert_called_once()
    assert _signup_count(db) == 1
    with Session(db) as session:
        signup = session.exec(select(PingQueueSignup)).one()
        assert signup.eta_at.replace(tzinfo=datetime.UTC) == t0 + datetime.timedelta(minutes=17)
        assert signup.eta_note == "Grabbing water"
        assert signup.eta_pinged_at is None


def test_join_with_option_submit_after_expiry_refreshes_stale_message(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=15))

    ack, client = Mock(), _client()
    view = {
        "private_metadata": json.dumps({"queue_id": queue.id, "team_id": TEAM}),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_ETA_MINUTES_BLOCK: {"value": {"value": "10"}},
            }
        },
    }
    queue_handlers.handle_queue_join_option_submit(
        ack, {"user": {"id": OTHER}, "team": {"id": TEAM}}, view, client
    )
    assert _signup_count(db) == 0
    ack.assert_called_once()
    assert ack.call_args.kwargs["response_action"] == "errors"
    client.chat_update.assert_called_once()
    assert "Queue Closed" in _block_text(client.chat_update.call_args.kwargs["blocks"])


def test_decline_button_records_once_and_refuses_when_closed(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=2, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=1))

    ack1, respond1, client1 = Mock(), Mock(), _client()
    queue_handlers.handle_queue_decline(
        ack1, _action_body(OTHER, queue.id), client1, respond=respond1
    )
    ack1.assert_called_once()
    assert _signup_count(db) == 0
    client1.chat_update.assert_called_once()
    assert "Can't make it" in _block_text(client1.chat_update.call_args.kwargs["blocks"])
    respond1.assert_called_once()

    # Duplicate click is idempotent.
    ack2, respond2, client2 = Mock(), Mock(), _client()
    queue_handlers.handle_queue_decline(
        ack2, _action_body(OTHER, queue.id), client2, respond=respond2
    )
    client2.chat_update.assert_not_called()
    assert "already listed" in respond2.call_args.kwargs["text"].lower()

    # Once closed, decline is refused.
    close_queue(queue.id, "creator", CREATOR, t0 + datetime.timedelta(minutes=2))
    ack3, respond3, client3 = Mock(), Mock(), _client()
    queue_handlers.handle_queue_decline(
        ack3, _action_body(THIRD, queue.id), client3, respond=respond3
    )
    client3.chat_update.assert_not_called()
    assert "closed" in respond3.call_args.kwargs["text"].lower()


def test_join_and_decline_are_mutually_exclusive(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=2, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=1))

    # Decline first, then join -> decline is cleared and user is in Players only.
    client_d = _client()
    queue_handlers.handle_queue_decline(
        Mock(), _action_body(OTHER, queue.id), client_d, respond=Mock()
    )
    client_j = _client()
    queue_handlers.handle_queue_join(
        Mock(), _action_body(OTHER, queue.id), client_j, respond=Mock()
    )
    snap_after_join = queue_handlers.get_queue_snapshot(queue.id)
    assert snap_after_join.joined_user_ids == [OTHER]
    assert snap_after_join.declines == []
    assert "Can't make it" not in _block_text(client_j.chat_update.call_args.kwargs["blocks"])

    # Decline again after joining -> signup is withdrawn and user is in Can't make it only.
    client_d2 = _client()
    queue_handlers.handle_queue_decline(
        Mock(), _action_body(OTHER, queue.id), client_d2, respond=Mock()
    )
    snap_after_decline = queue_handlers.get_queue_snapshot(queue.id)
    assert snap_after_decline.joined_user_ids == []
    assert [d.slack_user_id for d in snap_after_decline.declines] == [OTHER]
    assert "Can't make it" in _block_text(client_d2.chat_update.call_args.kwargs["blocks"])


def test_tag_submit_pushes_confirmation_when_group_pinged_within_hour(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    with Session(db) as session:
        group = PingGroup(
            name="deadlocker", slack_team_id=TEAM, created_by_slack_user_id=CREATOR
        )
        session.add(group)
        session.commit()
        session.refresh(group)
        group_id = group.id

    client = _client()
    client.chat_getPermalink.return_value = {
        "ok": True,
        "permalink": "https://example.slack.com/archives/C_GENERAL/p111222",
    }
    publish_queue(
        client,
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=10),
        t0,
        group_ids=(group_id,),
    )

    monkeypatch.setattr(
        queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=17)
    )
    published = []
    monkeypatch.setattr(
        queue_handlers, "publish_queue", lambda *a, **k: published.append((a, k))
    )

    ack = Mock()
    view = {
        "private_metadata": json.dumps(
            {
                "channel_id": CHANNEL,
                "team_id": TEAM,
                "duration_minutes": 15,
                "capacity": None,
            }
        ),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_TITLE_BLOCK: {"value": {"value": "DEADLOCK"}},
                queue_handlers.PING_QUEUE_CAPACITY_BLOCK: {"value": {"value": "4"}},
                queue_handlers.PING_QUEUE_GROUPS_BLOCK: {
                    "value": {"selected_options": [{"value": str(group_id)}]}
                },
            }
        },
    }
    queue_handlers.handle_queue_tag_submit(
        ack, {"user": {"id": OTHER}, "team": {"id": TEAM}}, view, client
    )
    assert published == []
    ack.assert_called_once()
    assert ack.call_args.kwargs["response_action"] == "push"
    confirm_view = ack.call_args.kwargs["view"]
    assert confirm_view["callback_id"] == queue_handlers.PING_QUEUE_RECENT_CONFIRM_CALLBACK
    text = _block_text(confirm_view["blocks"])
    assert f"<@{CREATOR}> has already pinged *deadlocker* 17 minutes ago." in text
    assert "still open" in text
    assert "0 joined" in text
    assert "<https://example.slack.com/archives/C_GENERAL/p111222|View message>" in text

    # Confirming publishes with the original form values and clears the modal stack.
    ack_confirm = Mock()
    queue_handlers.handle_queue_recent_confirm_submit(
        ack_confirm,
        {"user": {"id": OTHER}, "team": {"id": TEAM}},
        confirm_view,
        client,
    )
    ack_confirm.assert_called_once_with(response_action="clear")
    assert len(published) == 1
    args, kwargs = published[0]
    assert args[1:5] == (TEAM, CHANNEL, OTHER, datetime.timedelta(minutes=15))
    assert kwargs == {
        "group_ids": (group_id,),
        "title": "DEADLOCK",
        "capacity": 4,
    }


def test_tag_submit_skips_confirmation_after_sixty_minutes(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    with Session(db) as session:
        group = PingGroup(
            name="deadlocker", slack_team_id=TEAM, created_by_slack_user_id=CREATOR
        )
        session.add(group)
        session.commit()
        session.refresh(group)
        group_id = group.id

    client = _client()
    publish_queue(
        client,
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=10),
        t0,
        group_ids=(group_id,),
    )

    monkeypatch.setattr(
        queue_handlers, "_now", lambda: t0 + datetime.timedelta(minutes=61)
    )
    published = []
    monkeypatch.setattr(
        queue_handlers, "publish_queue", lambda *a, **k: published.append((a, k))
    )

    ack = Mock()
    view = {
        "private_metadata": json.dumps(
            {
                "channel_id": CHANNEL,
                "team_id": TEAM,
                "duration_minutes": 10,
                "capacity": None,
            }
        ),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_GROUPS_BLOCK: {
                    "value": {"selected_options": [{"value": str(group_id)}]}
                },
            }
        },
    }
    queue_handlers.handle_queue_tag_submit(
        ack, {"user": {"id": OTHER}, "team": {"id": TEAM}}, view, client
    )
    ack.assert_called_once_with()
    assert len(published) == 1



def test_join_redraw_failure_still_saves_and_posts_full_thread_message(
    db, monkeypatch
):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=1, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)
    ack, respond, client = Mock(), Mock(), Mock()
    client.chat_update.side_effect = RuntimeError("slack unavailable")

    queue_handlers.handle_queue_join(
        ack, _action_body(OTHER, queue.id), client, respond=respond
    )

    ack.assert_called_once()
    respond.assert_not_called()
    client.chat_postMessage.assert_called_once()
    assert _signup_count(db) == 1
    rows = _queue_rows(db)
    assert rows[0].closed_at is not None
    assert rows[0].close_reason == "full"


def test_join_option_submit_acks_before_the_redraw_edit(db, monkeypatch):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    monkeypatch.setattr(queue_handlers, "_now", lambda: t0)
    order = []
    ack = Mock()
    ack.side_effect = lambda *a, **k: order.append("ack")
    client = Mock()

    def record_update(**kwargs):
        order.append("edit")
        return {"ok": True}

    client.chat_update.side_effect = record_update
    view = {
        "private_metadata": json.dumps({"queue_id": queue.id, "team_id": TEAM}),
        "state": {
            "values": {
                queue_handlers.PING_QUEUE_ETA_MINUTES_BLOCK: {
                    "value": {"value": "20"}
                },
            }
        },
    }
    queue_handlers.handle_queue_join_option_submit(
        ack, {"user": {"id": OTHER}, "team": {"id": TEAM}}, view, client
    )

    assert order == ["ack", "edit"]
    assert _signup_count(db) == 1


def test_button_on_queue_closed_before_release_still_updates_its_message(
    db, monkeypatch
):
    t0 = datetime.datetime(2026, 5, 1, 12, 0, tzinfo=datetime.UTC)
    queue = _posted_queue(db, capacity=None, now=t0)
    # A queue closed before this release has no redraw markers stamped.
    with Session(db) as session:
        row = session.get(PingQueue, queue.id)
        assert row is not None
        row.closed_at = t0 + datetime.timedelta(minutes=2)
        row.close_reason = "creator"
        row.redraw_version = 0
        row.redraw_requested_at = None
        session.commit()

    later = t0 + datetime.timedelta(minutes=5)
    monkeypatch.setattr(queue_handlers, "_now", lambda: later)
    ack, respond, client = Mock(), Mock(), Mock()
    queue_handlers.handle_queue_late_interest(
        ack, _action_body(OTHER, queue.id), client, respond=respond
    )

    ack.assert_called_once()
    assert respond.call_args.kwargs["response_type"] == "ephemeral"
    client.chat_update.assert_called_once()
    assert "<@U_BOB>" in _block_text(client.chat_update.call_args.kwargs["blocks"])

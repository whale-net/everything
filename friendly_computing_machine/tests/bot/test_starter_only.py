"""Starter-only gate for messages in an active whagent thread.

One test per behaviour case in the task body, plus the mention-vs-message
notice count, the mid-turn combine, and the log-line/notice contents.
SQLite-backed so the round-up run record and the channel agent link are read
through the real DAL, not stubs.
"""

import datetime
import logging
from unittest.mock import Mock

import pytest
from sqlalchemy import event as sqlalchemy_event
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
    events,
    whagent,
)
from friendly_computing_machine.src.friendly_computing_machine.db import (  # noqa: E402
    util as db_util,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import (  # noqa: E402
    Base,
)
from friendly_computing_machine.src.friendly_computing_machine.models.scheduled_poll import (  # noqa: E402
    ScheduledPollRun,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (  # noqa: E402
    SlackChannel,
    SlackChannelAgentLink,
    SlackKeycloakIdentity,
    SlackThreadSession,
    SlackThreadSessionStatusEnum,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.whagent.workflow import (  # noqa: E402
    IDLE_TIMEOUT,
    TurnQueue,
)

TEAM = "T_STARTER"
CHANNEL = "C_STARTER"
THREAD_TS = "1700000000.000100"
STARTER = "U_STARTER"
OTHER = "U_OTHER"
AGENT_A = "agent-a"
AGENT_B = "agent-b"
SECRET_TEXT = "the secret onion recipe"


@pytest.fixture
def starter_only_db(monkeypatch):
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @sqlalchemy_event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine,
        tables=[
            SlackChannel.__table__,
            SlackChannelAgentLink.__table__,
            SlackThreadSession.__table__,
            SlackKeycloakIdentity.__table__,
            ScheduledPollRun.__table__,
        ],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine
    engine.dispose()


@pytest.fixture
def starter_only_env(monkeypatch):
    """Patch the non-DB dependencies of the mention and message paths."""
    signal = Mock(name="signal_workflow")
    start = Mock(name="start_workflow")
    prompt = Mock(name="prompt_identity_link")
    get_identity = Mock(name="get_keycloak_identity", return_value=Mock())
    get_agent = Mock(name="get_agent_id_for_channel", return_value=AGENT_A)
    client = Mock(name="client")

    monkeypatch.setattr(whagent, "signal_workflow", signal)
    monkeypatch.setattr(whagent, "start_workflow", start)
    monkeypatch.setattr(whagent, "prompt_identity_link", prompt)
    monkeypatch.setattr(whagent, "get_keycloak_identity", get_identity)
    monkeypatch.setattr(whagent, "get_agent_id_for_channel", get_agent)
    monkeypatch.setattr(whagent, "get_app_env", Mock(return_value="test"))
    monkeypatch.setattr(
        whagent, "get_temporal_queue_name", Mock(return_value="fcm-test-main")
    )
    monkeypatch.setattr(
        whagent, "get_whagent_client", Mock(return_value=Mock(ui_public_url="u"))
    )
    monkeypatch.setattr(
        whagent, "get_bot_config", Mock(return_value=Mock(BOT_SLACK_USER_IDS=set()))
    )
    return {
        "client": client,
        "signal": signal,
        "start": start,
        "prompt": prompt,
        "get_identity": get_identity,
        "get_agent": get_agent,
    }


def _channel(session, slack_id=CHANNEL, agent=AGENT_A, starter_only=True, enabled=True):
    channel = SlackChannel(
        slack_id=slack_id,
        slack_team_slack_id=TEAM,
        name=f"name-{slack_id}",
        channel_type="public_channel",
    )
    session.add(channel)
    session.commit()
    session.refresh(channel)
    if agent is not None:
        session.add(
            SlackChannelAgentLink(
                slack_channel_id=channel.id,
                whagent_agent_id=agent,
                enabled=enabled,
                starter_only=starter_only,
            )
        )
        session.commit()
    return channel


def _thread(session, channel, starter=STARTER, agent=AGENT_A, thread_ts=THREAD_TS):
    row = SlackThreadSession(
        slack_channel_id=channel.id,
        thread_ts=thread_ts,
        whagent_session_id="sess-1",
        starter_slack_user_id=starter,
        whagent_agent_id=agent,
        status=SlackThreadSessionStatusEnum.ACTIVE,
    )
    session.add(row)
    session.commit()
    session.refresh(row)
    return row


def _roundup_run(session, channel_slack_id=CHANNEL, thread_ts=THREAD_TS, poll_id=None):
    session.add(
        ScheduledPollRun(
            run_identity=f"run-{thread_ts}-{poll_id}",
            slack_channel_slack_id=channel_slack_id,
            run_at=datetime.datetime.now(datetime.UTC),
            slack_message_ts=thread_ts,
            poll_id=poll_id,
        )
    )
    session.commit()


def _message_event(user, text=SECRET_TEXT, mention=False, thread_ts=THREAD_TS):
    body = f"<@BOT> {text}" if mention else text
    return {
        "type": "message",
        "channel": CHANNEL,
        "user": user,
        "ts": "1700000001.000200",
        "thread_ts": thread_ts,
        "text": body,
        "team": TEAM,
    }


def _mention_event(user, text="<@BOT> hi", in_thread=True):
    event = {
        "type": "app_mention",
        "channel": CHANNEL,
        "ts": THREAD_TS,
        "user": user,
        "team": TEAM,
        "text": text,
    }
    if in_thread:
        event["thread_ts"] = THREAD_TS
    return event


def _relay(env, event):
    return whagent.relay_thread_reply(event, env["client"])


def _kept_logs(caplog):
    return [r for r in caplog.records if "starter-only kept thread message" in r.message]


# 1. Music round-up threads


def test_music_roundup_reply_reaches_nothing(starter_only_db, starter_only_env, caplog):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel, starter=None, agent=None)
        _roundup_run(session)

    with caplog.at_level(logging.INFO, logger=whagent.__name__):
        relayed = _relay(starter_only_env, _message_event(STARTER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    starter_only_env["client"].chat_postEphemeral.assert_not_called()
    assert _kept_logs(caplog) == [], "round-up threads leave no starter-only log line"


def test_music_roundup_decision_has_no_notice_or_reason(starter_only_db):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        row = _thread(session, channel, starter=None, agent=None)
        _roundup_run(session)

        decision = whagent.decide_thread_message(
            channel_slack_id=CHANNEL,
            thread_ts=THREAD_TS,
            slack_user_id=STARTER,
            thread_session=row,
        )

    assert decision.pass_on is False
    assert decision.notice is None
    assert decision.log_reason is None


def test_roundup_needs_poll_id_null_and_same_channel(starter_only_db):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel, starter=None, agent=None)
        # a scheduled run whose post became a poll is not a round-up post
        _roundup_run(session, poll_id=7)
        assert not whagent.is_music_roundup_thread(CHANNEL, THREAD_TS)
        # a round-up post in another channel is not this thread's
        _roundup_run(session, channel_slack_id="C_ELSEWHERE", poll_id=None)
        assert not whagent.is_music_roundup_thread(CHANNEL, THREAD_TS)
        _roundup_run(session)
        assert whagent.is_music_roundup_thread(CHANNEL, THREAD_TS)


def test_music_roundup_mention_keeps_today_result(starter_only_db, starter_only_env):
    """Unlinked mention in an active round-up thread still gets the link prompt."""
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel, starter=None, agent=None)
        _roundup_run(session)
    starter_only_env["get_identity"].return_value = None

    whagent.handle_whagent_app_mention(
        _mention_event(OTHER),
        Mock(),
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )

    starter_only_env["prompt"].assert_called_once()
    starter_only_env["start"].assert_not_called()
    starter_only_env["signal"].assert_not_called()


def test_music_roundup_mention_in_channel_with_no_agent_says_so(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session, agent=None)
        _thread(session, channel, starter=None, agent=None)
        _roundup_run(session)
    starter_only_env["get_agent"].return_value = None
    say = Mock()

    whagent.handle_whagent_app_mention(
        _mention_event(OTHER),
        say,
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )

    say.assert_called_once()
    assert say.call_args.kwargs["text"] == (
        "No whagent-net agent is configured for this channel."
    )
    starter_only_env["start"].assert_not_called()


def test_music_roundup_mention_from_linked_user_does_nothing(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel, starter=None, agent=None)
        _roundup_run(session)
    say = Mock()

    whagent.handle_whagent_app_mention(
        _mention_event(OTHER),
        say,
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )

    say.assert_not_called()
    starter_only_env["prompt"].assert_not_called()
    starter_only_env["start"].assert_not_called()
    starter_only_env["client"].chat_postEphemeral.assert_not_called()


# 2. Starter not recorded


def test_starter_not_recorded_blocks_everyone_even_when_switched_off(
    starter_only_db, starter_only_env, caplog
):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=False)
        _thread(session, channel, starter=None, agent=AGENT_A)

    with caplog.at_level(logging.INFO, logger=whagent.__name__):
        relayed = _relay(starter_only_env, _message_event(STARTER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    kwargs = starter_only_env["client"].chat_postEphemeral.call_args.kwargs
    assert kwargs["text"] == whagent.STARTER_NOT_RECORDED_NOTICE
    assert kwargs["thread_ts"] == THREAD_TS
    assert kwargs["user"] == STARTER
    logs = _kept_logs(caplog)
    assert len(logs) == 1
    assert "reason=starter_not_recorded" in logs[0].message


# 3. The recorded starter


def test_starter_reply_without_mention_is_passed_on(starter_only_db, starter_only_env):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)

    relayed = _relay(starter_only_env, _message_event(STARTER))

    assert relayed is True
    starter_only_env["signal"].assert_called_once()
    assert starter_only_env["signal"].call_args.args[2] == SECRET_TEXT
    starter_only_env["client"].chat_postEphemeral.assert_not_called()


def test_starter_reply_with_mention_is_passed_on_mention_stripped(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)

    relayed = _relay(starter_only_env, _message_event(STARTER, mention=True))

    assert relayed is True
    starter_only_env["signal"].assert_called_once()
    assert starter_only_env["signal"].call_args.args[2] == SECRET_TEXT
    starter_only_env["client"].chat_postEphemeral.assert_not_called()


# 4. Other people


def test_other_person_kept_back_when_starter_only_on(
    starter_only_db, starter_only_env, caplog
):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=True)
        _thread(session, channel)

    with caplog.at_level(logging.INFO, logger=whagent.__name__):
        relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    kwargs = starter_only_env["client"].chat_postEphemeral.call_args.kwargs
    assert kwargs["text"] == whagent.NOT_STARTER_NOTICE
    assert kwargs["user"] == OTHER
    assert kwargs["thread_ts"] == THREAD_TS
    logs = _kept_logs(caplog)
    assert len(logs) == 1
    assert "reason=not_starter" in logs[0].message


def test_other_person_passed_on_when_switch_off_and_same_agent(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=False)
        _thread(session, channel, agent=AGENT_A)

    relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is True
    starter_only_env["signal"].assert_called_once()
    assert starter_only_env["signal"].call_args.args[2] == SECRET_TEXT
    starter_only_env["client"].chat_postEphemeral.assert_not_called()


def test_switch_off_does_not_cover_thread_started_with_another_agent(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=False, agent=AGENT_A)
        _thread(session, channel, agent=AGENT_B)

    relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    assert (
        starter_only_env["client"].chat_postEphemeral.call_args.kwargs["text"]
        == whagent.NOT_STARTER_NOTICE
    )


def test_thread_with_no_recorded_agent_stays_starter_only(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=False)
        _thread(session, channel, agent=None)

    relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    assert (
        starter_only_env["client"].chat_postEphemeral.call_args.kwargs["text"]
        == whagent.NOT_STARTER_NOTICE
    )


def test_channel_with_no_enabled_link_keeps_starter_only(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=False, enabled=False)
        _thread(session, channel)

    relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    assert (
        starter_only_env["client"].chat_postEphemeral.call_args.kwargs["text"]
        == whagent.NOT_STARTER_NOTICE
    )


def test_switch_read_fresh_every_message(starter_only_db, starter_only_env):
    with Session(starter_only_db) as session:
        channel = _channel(session, starter_only=True)
        _thread(session, channel)

    assert _relay(starter_only_env, _message_event(OTHER)) is False

    with Session(starter_only_db) as session:
        row = session.exec(select(SlackChannelAgentLink)).one()
        row.starter_only = False
        session.add(row)
        session.commit()

    starter_only_env["signal"].reset_mock()
    assert _relay(starter_only_env, _message_event(OTHER)) is True
    starter_only_env["signal"].assert_called_once()


# Notice delivery


def test_notice_failure_logs_warning_and_still_blocks(
    starter_only_db, starter_only_env, caplog
):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)
    starter_only_env["client"].chat_postEphemeral.side_effect = RuntimeError("slack down")

    with caplog.at_level(logging.INFO, logger=whagent.__name__):
        relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert any("starter-only notice" in r.message for r in warnings)


def test_kept_back_log_line_has_ids_and_reason_but_no_text(
    starter_only_db, starter_only_env, caplog
):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)

    with caplog.at_level(logging.INFO, logger=whagent.__name__):
        _relay(starter_only_env, _message_event(OTHER))

    logs = _kept_logs(caplog)
    assert len(logs) == 1
    record = logs[0]
    assert record.levelno == logging.INFO
    assert record.levelno not in (logging.WARNING, logging.ERROR)
    message = record.getMessage()
    assert CHANNEL in message
    assert THREAD_TS in message
    assert OTHER in message
    assert "not_starter" in message
    assert SECRET_TEXT not in message
    assert SECRET_TEXT not in caplog.text


# Mention + message: one notice only


def test_mention_in_active_thread_produces_exactly_one_notice(
    starter_only_db, starter_only_env
):
    """Slack sends both events; only the message path sends the notice."""
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)
    starter_only_env["get_identity"].return_value = None

    whagent.handle_whagent_app_mention(
        _mention_event(OTHER),
        Mock(),
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )
    _relay(starter_only_env, _message_event(OTHER, mention=True))

    starter_only_env["client"].chat_postEphemeral.assert_called_once()
    kwargs = starter_only_env["client"].chat_postEphemeral.call_args.kwargs
    assert kwargs["text"] == whagent.NOT_STARTER_NOTICE
    assert kwargs["user"] == OTHER
    # an unlinked person in an active thread gets the notice, not the link prompt
    starter_only_env["prompt"].assert_not_called()
    starter_only_env["start"].assert_not_called()
    starter_only_env["signal"].assert_not_called()


def test_mention_before_message_order_still_one_notice(
    starter_only_db, starter_only_env
):
    """The message event arriving first must not let the mention add a second."""
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)
    starter_only_env["get_identity"].return_value = None

    _relay(starter_only_env, _message_event(OTHER, mention=True))
    whagent.handle_whagent_app_mention(
        _mention_event(OTHER),
        Mock(),
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )

    starter_only_env["client"].chat_postEphemeral.assert_called_once()


# Mid-turn combine


def test_kept_back_message_never_joins_the_next_combined_turn(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)

    queue = TurnQueue()
    queue.turn_in_flight = True

    _relay(starter_only_env, _message_event(OTHER, text="please delete prod"))
    _relay(starter_only_env, _message_event(STARTER, text="carry on"))

    # only the starter's message was signalled, so only it can be combined
    starter_only_env["signal"].assert_called_once()
    queue.queue_message(starter_only_env["signal"].call_args.args[2])
    queue.turn_in_flight = False
    combined = queue.drain()

    assert combined == "carry on"
    assert "please delete prod" not in combined


# Unchanged behaviour (requirement 5b5ae691)


def test_message_in_thread_with_no_session_is_ignored(starter_only_db, starter_only_env):
    """Shitposter threads and outside-thread replies are not this handler's."""
    with Session(starter_only_db) as session:
        _channel(session)

    relayed = _relay(starter_only_env, _message_event(OTHER))

    assert relayed is False
    starter_only_env["signal"].assert_not_called()
    starter_only_env["client"].chat_postEphemeral.assert_not_called()


def test_outside_active_thread_unlinked_mention_still_gets_link_prompt(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        _channel(session)
    starter_only_env["get_identity"].return_value = None

    whagent.handle_whagent_app_mention(
        _mention_event(OTHER, in_thread=False),
        Mock(),
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )

    starter_only_env["prompt"].assert_called_once()
    starter_only_env["start"].assert_not_called()


def test_outside_active_thread_channel_with_no_agent_still_says_so(
    starter_only_db, starter_only_env
):
    with Session(starter_only_db) as session:
        _channel(session, agent=None)
    starter_only_env["get_agent"].return_value = None
    say = Mock()

    whagent.handle_whagent_app_mention(
        _mention_event(OTHER, in_thread=False),
        say,
        client=starter_only_env["client"],
        body={"team_id": TEAM},
    )

    assert say.call_args.kwargs["text"] == (
        "No whagent-net agent is configured for this channel."
    )
    starter_only_env["start"].assert_not_called()


def test_kept_back_message_is_still_stored(
    starter_only_db, starter_only_env, monkeypatch
):
    """handle_message keeps going after the relay holds a message back."""
    with Session(starter_only_db) as session:
        channel = _channel(session)
        _thread(session, channel)

    stored = Mock(name="upsert_message")
    monkeypatch.setattr(events, "upsert_message", stored)
    monkeypatch.setattr(events, "is_channel_opted_in", Mock(return_value=True))
    monkeypatch.setattr(events, "riff_thread_reply", Mock(return_value=False))
    monkeypatch.setattr(
        events, "get_bot_config", Mock(return_value=Mock(music_poll_infos=[]))
    )

    events.handle_message(_message_event(OTHER), Mock(), client=starter_only_env["client"])

    starter_only_env["signal"].assert_not_called()
    stored.assert_called_once()


def test_idle_limit_is_unchanged():
    assert IDLE_TIMEOUT == datetime.timedelta(minutes=30)

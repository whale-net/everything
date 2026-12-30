"""Unit tests verifying background workers and utilities resolve Slack clients by team_id (FR7)."""

import asyncio
import datetime
import logging
from types import SimpleNamespace
from unittest.mock import MagicMock

import pytest

import friendly_computing_machine.src.friendly_computing_machine.bot.app as bot_app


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


bot_app._app_instance = _FakeApp()

import friendly_computing_machine.src.friendly_computing_machine.bot.task.musicpoll as musicpoll_mod  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.bot.util as bot_util  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.db.music_poll_activity as music_poll_activity  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity as ping_queue_activity  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.shitposter.activity as shitposter_activity  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.slack.activity as slack_activity  # noqa: E402


# ---------------------------------------------------------------------------
# temporal/slack/activity.py: backfill_slack_user_info_activity
# ---------------------------------------------------------------------------


def test_backfill_user_info_multi_team_skips_inactive_with_warning(
    monkeypatch, caplog
):
    seen_teams = []
    client_active = MagicMock()
    client_active.users_profile_get.return_value = SimpleNamespace(
        status_code=200,
        get=lambda key: {"display_name": "Alice", "real_name": "Alice A"}
        if key == "profile"
        else None,
    )

    monkeypatch.setattr(
        slack_activity,
        "select_distinct_slack_team_slack_id_from_slack_message",
        lambda: {"T_ACTIVE", "T_INACTIVE"},
    )
    monkeypatch.setattr(
        slack_activity,
        "get_user_teams_from_messages",
        lambda slack_team_slack_id=None: [
            ("U1", slack_team_slack_id),
        ],
    )

    def fake_get_client(team_id=None):
        seen_teams.append(team_id)
        return client_active if team_id == "T_ACTIVE" else None

    monkeypatch.setattr(slack_activity, "get_slack_web_client", fake_get_client)

    with caplog.at_level(logging.WARNING):
        creates = asyncio.run(slack_activity.backfill_slack_user_info_activity())

    assert seen_teams == ["T_ACTIVE", "T_INACTIVE"]
    assert len(creates) == 1
    assert creates[0].slack_team_slack_id == "T_ACTIVE"
    assert creates[0].slack_id == "U1"
    assert any(
        r.levelno == logging.WARNING and "T_INACTIVE" in r.message
        for r in caplog.records
    )


def test_backfill_user_info_explicit_inactive_team_warns_and_returns_empty(
    monkeypatch, caplog
):
    seen_teams = []

    def fake_get_client(team_id=None):
        seen_teams.append(team_id)
        return None

    monkeypatch.setattr(slack_activity, "get_slack_web_client", fake_get_client)

    with caplog.at_level(logging.WARNING):
        creates = asyncio.run(
            slack_activity.backfill_slack_user_info_activity(team_id="T_REVOKED")
        )

    assert seen_teams == ["T_REVOKED"]
    assert creates == []
    assert any(
        r.levelno == logging.WARNING and "T_REVOKED" in r.message
        for r in caplog.records
    )


# ---------------------------------------------------------------------------
# temporal/ping_queue/activity.py: tick_ping_queues / tick_ping_queues_activity
# ---------------------------------------------------------------------------


def test_tick_ping_queues_resolves_per_team_and_skips_inactive(monkeypatch, caplog):
    now = datetime.datetime(2026, 12, 29, 12, 0, tzinfo=datetime.UTC)
    future = now + datetime.timedelta(hours=1)
    q_active = SimpleNamespace(
        id=1,
        slack_team_id="T_ACTIVE",
        slack_channel_id="C1",
        slack_message_ts="100.1",
        close_at=future,
    )
    q_inactive = SimpleNamespace(
        id=2,
        slack_team_id="T_INACTIVE",
        slack_channel_id="C2",
        slack_message_ts="200.2",
        close_at=future,
    )
    snapshots = {
        1: SimpleNamespace(queue=q_active),
        2: SimpleNamespace(queue=q_inactive),
    }

    monkeypatch.setattr(
        ping_queue_activity, "list_open_queues", lambda session=None: [q_active, q_inactive]
    )
    monkeypatch.setattr(
        ping_queue_activity, "list_due_eta_signups", lambda now, session=None: []
    )
    monkeypatch.setattr(
        ping_queue_activity,
        "get_queue_snapshot",
        lambda qid, session=None: snapshots[qid],
    )
    monkeypatch.setattr(ping_queue_activity, "render_queue_text", lambda s, n: "text")
    monkeypatch.setattr(ping_queue_activity, "render_queue_blocks", lambda s, n: [])

    seen_teams = []
    client_active = MagicMock()

    def fake_get_client(team_id=None):
        seen_teams.append(team_id)
        return client_active if team_id == "T_ACTIVE" else None

    monkeypatch.setattr(ping_queue_activity, "get_slack_web_client", fake_get_client)

    with caplog.at_level(logging.WARNING):
        asyncio.run(ping_queue_activity.tick_ping_queues_activity(now))

    assert seen_teams == ["T_ACTIVE", "T_INACTIVE"]
    client_active.chat_update.assert_called_once_with(
        channel="C1",
        ts="100.1",
        text="text",
        blocks=[],
    )
    assert any(
        r.levelno == logging.WARNING and "T_INACTIVE" in r.message
        for r in caplog.records
    )


# ---------------------------------------------------------------------------
# temporal/db/music_poll_activity.py: post_scheduled_poll_activity
# ---------------------------------------------------------------------------


def _fake_session_manager(run, channel):
    class _Session:
        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def get(self, _model, _pk):
            return run

        def exec(self, _stmt):
            return SimpleNamespace(first=lambda: channel)

    return _Session


def test_post_scheduled_poll_missing_channel_team_warns_and_returns_error(
    monkeypatch, caplog
):
    run = SimpleNamespace(slack_message_ts=None, poll_id=None)
    monkeypatch.setattr(
        music_poll_activity, "SessionManager", _fake_session_manager(run, None)
    )
    get_client = MagicMock()
    monkeypatch.setattr(music_poll_activity, "get_slack_web_client", get_client)

    with caplog.at_level(logging.WARNING):
        outcome = asyncio.run(
            music_poll_activity.post_scheduled_poll_activity(
                scheduled_poll_run_id=42,
                slack_channel_slack_id="C_ORPHAN",
                options=[],
            )
        )

    assert outcome.poll_id is None
    assert outcome.slack_message_ts is None
    assert outcome.error == "no team_id for channel C_ORPHAN"
    get_client.assert_not_called()
    assert any(
        r.levelno == logging.WARNING and "C_ORPHAN" in r.message
        for r in caplog.records
    )


def test_post_scheduled_poll_inactive_team_warns_and_returns_error(
    monkeypatch, caplog
):
    run = SimpleNamespace(slack_message_ts=None, poll_id=None)
    channel = SimpleNamespace(slack_id="C_POLL", slack_team_slack_id="T_INACTIVE")
    monkeypatch.setattr(
        music_poll_activity, "SessionManager", _fake_session_manager(run, channel)
    )
    seen_teams = []

    def fake_get_client(team_id=None):
        seen_teams.append(team_id)
        return None

    monkeypatch.setattr(music_poll_activity, "get_slack_web_client", fake_get_client)

    with caplog.at_level(logging.WARNING):
        outcome = asyncio.run(
            music_poll_activity.post_scheduled_poll_activity(
                scheduled_poll_run_id=42,
                slack_channel_slack_id="C_POLL",
                options=[],
            )
        )

    assert seen_teams == ["T_INACTIVE"]
    assert outcome.poll_id is None
    assert outcome.slack_message_ts is None
    assert outcome.error == "inactive installation for team T_INACTIVE"
    assert any(
        r.levelno == logging.WARNING and "T_INACTIVE" in r.message
        for r in caplog.records
    )


# ---------------------------------------------------------------------------
# temporal/shitposter/activity.py: send_ephemeral_notice_activity
# ---------------------------------------------------------------------------


def test_send_ephemeral_notice_resolves_team_id_and_posts(monkeypatch):
    params = shitposter_activity.NoticeParams(
        channel_slack_id="C_SHITPOST",
        slack_user_id="U1",
        text="hi",
        thread_ts="123.456",
    )
    monkeypatch.setattr(
        shitposter_activity, "_resolve_channel_team_id", lambda cid: "T_WS1"
    )
    seen_teams = []
    client = MagicMock()

    def fake_get_client(team_id=None):
        seen_teams.append(team_id)
        return client

    monkeypatch.setattr(shitposter_activity, "get_slack_web_client", fake_get_client)

    asyncio.run(shitposter_activity.send_ephemeral_notice_activity(params))

    assert seen_teams == ["T_WS1"]
    client.chat_postEphemeral.assert_called_once_with(
        channel="C_SHITPOST",
        user="U1",
        text="hi",
        thread_ts="123.456",
    )


def test_send_ephemeral_notice_skips_inactive_or_missing_team_with_warning(
    monkeypatch, caplog
):
    params = shitposter_activity.NoticeParams(
        channel_slack_id="C_SHITPOST",
        slack_user_id="U1",
        text="hi",
    )
    monkeypatch.setattr(
        shitposter_activity, "_resolve_channel_team_id", lambda cid: None
    )
    get_client = MagicMock()
    monkeypatch.setattr(shitposter_activity, "get_slack_web_client", get_client)

    with caplog.at_level(logging.WARNING):
        asyncio.run(shitposter_activity.send_ephemeral_notice_activity(params))

    get_client.assert_not_called()
    assert any(
        r.levelno == logging.WARNING and "C_SHITPOST" in r.message
        for r in caplog.records
    )

    caplog.clear()
    monkeypatch.setattr(
        shitposter_activity, "_resolve_channel_team_id", lambda cid: "T_OFF"
    )
    seen_teams = []
    monkeypatch.setattr(
        shitposter_activity,
        "get_slack_web_client",
        lambda team_id=None: (seen_teams.append(team_id), None)[1],
    )

    with caplog.at_level(logging.WARNING):
        asyncio.run(shitposter_activity.send_ephemeral_notice_activity(params))

    assert seen_teams == ["T_OFF"]
    assert any(
        r.levelno == logging.WARNING and "T_OFF" in r.message
        for r in caplog.records
    )


# ---------------------------------------------------------------------------
# bot/task/musicpoll.py: MusicPollPostPoll & MusicPollArchiveMessages
# ---------------------------------------------------------------------------


def test_music_poll_post_poll_passes_team_id_and_skips_inactive(monkeypatch, caplog):
    poll_active = SimpleNamespace(
        slack_channel=SimpleNamespace(slack_id="C_ACT", slack_team_slack_id="T_ACT"),
        music_poll=SimpleNamespace(to_instance=lambda msg_id: ("inst", msg_id)),
    )
    poll_inactive = SimpleNamespace(
        slack_channel=SimpleNamespace(slack_id="C_OFF", slack_team_slack_id="T_OFF"),
        music_poll=SimpleNamespace(to_instance=lambda msg_id: ("inst", msg_id)),
    )
    bot_config = SimpleNamespace(music_poll_infos=[poll_active, poll_inactive])

    sent = []
    inserted = []

    def fake_send(channel, message=None, team_id=None):
        sent.append((channel, team_id))
        return SimpleNamespace(id=77) if team_id == "T_ACT" else None

    monkeypatch.setattr(
        musicpoll_mod, "get_bot_config", lambda should_ignore_cache=False: bot_config
    )
    monkeypatch.setattr(musicpoll_mod, "slack_send_message", fake_send)
    monkeypatch.setattr(
        musicpoll_mod, "insert_music_poll_instance", lambda inst: inserted.append(inst)
    )
    monkeypatch.setattr(
        musicpoll_mod, "backfill_music_poll_instance_next_id", lambda: None
    )

    task = object.__new__(musicpoll_mod.MusicPollPostPoll)
    with caplog.at_level(logging.WARNING):
        task._run()

    assert sent == [("C_ACT", "T_ACT"), ("C_OFF", "T_OFF")]
    assert inserted == [("inst", 77)]
    assert any(
        r.levelno == logging.WARNING and "T_OFF" in r.message
        for r in caplog.records
    )


def test_music_poll_archive_messages_resolves_team_id_and_skips_inactive(
    monkeypatch, caplog
):
    poll_active = SimpleNamespace(
        slack_channel=SimpleNamespace(slack_id="C_ACT", slack_team_slack_id="T_ACT")
    )
    bot_config = SimpleNamespace(music_poll_infos=[poll_active])

    monkeypatch.setattr(musicpoll_mod, "delete_slack_message_duplicates", lambda: None)
    monkeypatch.setattr(
        musicpoll_mod, "get_bot_config", lambda should_ignore_cache=False: bot_config
    )
    monkeypatch.setattr(
        musicpoll_mod,
        "list_opted_in_channel_slack_ids",
        lambda: {"C_ACT", "C_FALLBACK_OFF", "C_MISSING"},
    )
    monkeypatch.setattr(
        musicpoll_mod,
        "get_slack_channel",
        lambda slack_channel_slack_id=None: (
            SimpleNamespace(slack_team_slack_id="T_OFF")
            if slack_channel_slack_id == "C_FALLBACK_OFF"
            else None
        ),
    )

    seen_teams = []
    client_active = MagicMock()
    monkeypatch.setattr(
        musicpoll_mod,
        "get_slack_web_client",
        lambda team_id=None: (
            seen_teams.append(team_id),
            client_active if team_id == "T_ACT" else None,
        )[1],
    )

    archived = []
    monkeypatch.setattr(
        musicpoll_mod.MusicPollArchiveMessages,
        "_archive_slack_channel",
        staticmethod(lambda ch, cli, *args, **kwargs: archived.append((ch, cli, kwargs.get("team_slack_id")))),
    )
    monkeypatch.setattr(
        musicpoll_mod, "backfill_slack_messages_slack_channel_id", lambda: None
    )
    monkeypatch.setattr(
        musicpoll_mod, "backfill_slack_messages_slack_user_id", lambda: None
    )
    monkeypatch.setattr(
        musicpoll_mod, "backfill_slack_messages_slack_team_id", lambda: None
    )

    task = object.__new__(musicpoll_mod.MusicPollArchiveMessages)
    with caplog.at_level(logging.WARNING):
        task._run()

    assert set(seen_teams) == {"T_ACT", "T_OFF"}
    assert archived == [("C_ACT", client_active, "T_ACT")]
    assert any(
        r.levelno == logging.WARNING and "T_OFF" in r.message
        for r in caplog.records
    )
    assert any(
        r.levelno == logging.WARNING and "C_MISSING" in r.message
        for r in caplog.records
    )


# ---------------------------------------------------------------------------
# bot/util.py: slack_send_message, slack_post_thread_message, slack_update_message, slack_bot_who_am_i
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "fn_call",
    [
        lambda: bot_util.slack_send_message("C_UTIL", message="hi"),
        lambda: bot_util.slack_post_thread_message("C_UTIL", "hi"),
        lambda: bot_util.slack_update_message("C_UTIL", "123.456", "hi"),
    ],
)
def test_bot_util_resolves_team_from_channel_and_skips_inactive(
    monkeypatch, caplog, fn_call
):
    monkeypatch.setattr(
        bot_util,
        "get_slack_channel",
        lambda slack_channel_slack_id=None: SimpleNamespace(
            slack_team_slack_id="T_CHAN"
        )
        if slack_channel_slack_id == "C_UTIL"
        else None,
    )
    seen_teams = []
    monkeypatch.setattr(
        bot_util,
        "get_slack_web_client",
        lambda team_id=None: (seen_teams.append(team_id), None)[1],
    )

    with caplog.at_level(logging.WARNING):
        result = fn_call()

    assert result is None
    assert seen_teams == ["T_CHAN"]
    assert any(
        r.levelno == logging.WARNING and "T_CHAN" in r.message
        for r in caplog.records
    )


def test_bot_util_explicit_team_id_and_who_am_i(monkeypatch, caplog):
    seen_teams = []
    get_channel = MagicMock()
    monkeypatch.setattr(bot_util, "get_slack_channel", get_channel)
    monkeypatch.setattr(
        bot_util,
        "get_slack_web_client",
        lambda team_id=None: (seen_teams.append(team_id), None)[1],
    )

    with caplog.at_level(logging.WARNING):
        assert bot_util.slack_post_thread_message("C1", "hi", team_id="T_EXP") is None
        assert bot_util.slack_bot_who_am_i(team_id="T_WHO") is None

    get_channel.assert_not_called()
    assert seen_teams == ["T_EXP", "T_WHO"]
    assert any(
        r.levelno == logging.WARNING and "T_EXP" in r.message
        for r in caplog.records
    )
    assert any(
        r.levelno == logging.WARNING and "T_WHO" in r.message
        for r in caplog.records
    )

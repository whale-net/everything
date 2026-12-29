"""Unit tests for per-workspace Slack client resolution, caching, eviction, and env fallback."""

import asyncio
import datetime
import logging
from types import SimpleNamespace
from unittest.mock import MagicMock

import pytest
from cryptography.fernet import Fernet
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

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

import friendly_computing_machine.src.friendly_computing_machine.bot.handlers.riff as riff_mod  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.bot.task.musicpoll as musicpoll_mod  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.db.util as db_util  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.slack.activity as slack_activity  # noqa: E402
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    TOKEN_ENCRYPTION_KEY_ENV,
    encrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    deactivate_slack_installation,
    upsert_slack_installation,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.slack_installation import (
    SlackInstallation,
    SlackOAuthState,
)


@pytest.fixture
def fernet_key(monkeypatch) -> bytes:
    key = Fernet.generate_key()
    monkeypatch.setenv(TOKEN_ENCRYPTION_KEY_ENV, key.decode("utf-8"))
    return key


@pytest.fixture
def db_engine(monkeypatch):
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine, tables=[SlackInstallation.__table__, SlackOAuthState.__table__]
    )
    monkeypatch.setattr(db_util, "get_engine", lambda: engine)
    return engine


@pytest.fixture(autouse=True)
def clean_client_state(monkeypatch):
    """Isolate module-level cache, legacy globals, and SLACK_BOT_TOKEN across tests."""
    with bot_app._slack_client_cache_lock:
        bot_app._slack_client_by_team.clear()
    bot_app.__GLOBALS.clear()
    monkeypatch.delenv("SLACK_BOT_TOKEN", raising=False)
    yield
    with bot_app._slack_client_cache_lock:
        bot_app._slack_client_by_team.clear()
    bot_app.__GLOBALS.clear()


def _install_team(
    team_id: str,
    token: str,
    fernet_key: bytes,
    *,
    active: bool = True,
) -> SlackInstallation:
    enc = encrypt_token(token, key=fernet_key)
    row = upsert_slack_installation(
        team_id=team_id,
        bot_token_enc=enc,
        bot_user_id=f"U_{team_id}",
        bot_scopes="chat:write,commands",
    )
    if not active:
        deactivate_slack_installation(team_id)
    return row


def test_resolves_active_installation_and_isolates_workspaces(
    db_engine, fernet_key, caplog
):
    token_a = "xoxb-secret-team-a-token"
    token_b = "xoxb-secret-team-b-token"
    row_a = _install_team("T_AAA", token_a, fernet_key)
    row_b = _install_team("T_BBB", token_b, fernet_key)

    with caplog.at_level(logging.DEBUG):
        client_a = bot_app.get_slack_web_client("T_AAA")
        client_b = bot_app.get_slack_web_client("T_BBB")

    assert client_a is not None
    assert client_b is not None
    assert client_a is not client_b
    assert client_a.token == token_a
    assert client_b.token == token_b

    logs = caplog.text
    assert token_a not in logs
    assert token_b not in logs
    assert row_a.bot_token_enc not in logs
    assert row_b.bot_token_enc not in logs


def test_caches_client_within_ttl_and_refreshes_after_expiry(
    db_engine, fernet_key, monkeypatch
):
    _install_team("T_CACHE", "xoxb-token-v1", fernet_key)

    lookup_calls = 0
    real_get = bot_app.get_slack_installation

    def counting_get(team_id: str, active_only: bool = True):
        nonlocal lookup_calls
        lookup_calls += 1
        return real_get(team_id, active_only=active_only)

    monkeypatch.setattr(bot_app, "get_slack_installation", counting_get)

    first = bot_app.get_slack_web_client("T_CACHE")
    second = bot_app.get_slack_web_client("T_CACHE")

    assert first is second
    assert first.token == "xoxb-token-v1"
    assert lookup_calls == 1

    # Rotate token in DB; cached client stays until TTL expires.
    _install_team("T_CACHE", "xoxb-token-v2", fernet_key)
    still_cached = bot_app.get_slack_web_client("T_CACHE")
    assert still_cached is first
    assert still_cached.token == "xoxb-token-v1"
    assert lookup_calls == 1

    # Expire cache entry directly by backdating its timestamp.
    with bot_app._slack_client_cache_lock:
        cached_client, _ = bot_app._slack_client_by_team["T_CACHE"]
        expired_at = datetime.datetime.now() - bot_app.SLACK_CLIENT_CACHE_TTL - datetime.timedelta(seconds=1)
        bot_app._slack_client_by_team["T_CACHE"] = (cached_client, expired_at)

    refreshed = bot_app.get_slack_web_client("T_CACHE")
    assert refreshed is not first
    assert refreshed.token == "xoxb-token-v2"
    assert lookup_calls == 2


def test_evict_drops_only_target_team_cache(db_engine, fernet_key):
    _install_team("T_ONE", "xoxb-one-v1", fernet_key)
    _install_team("T_TWO", "xoxb-two-v1", fernet_key)

    one_v1 = bot_app.get_slack_web_client("T_ONE")
    two_v1 = bot_app.get_slack_web_client("T_TWO")

    _install_team("T_ONE", "xoxb-one-v2", fernet_key)
    _install_team("T_TWO", "xoxb-two-v2", fernet_key)

    bot_app.evict_slack_web_client("T_ONE")
    bot_app.evict_slack_web_client("T_NOT_CACHED")  # no-op

    one_v2 = bot_app.get_slack_web_client("T_ONE")
    two_still_v1 = bot_app.get_slack_web_client("T_TWO")

    assert one_v2 is not one_v1
    assert one_v2.token == "xoxb-one-v2"
    assert two_still_v1 is two_v1
    assert two_still_v1.token == "xoxb-two-v1"


def test_inactive_installation_returns_none_without_env_fallback(
    db_engine, fernet_key, monkeypatch, caplog
):
    fallback_secret = "xoxb-global-env-fallback-should-not-be-used"
    monkeypatch.setenv("SLACK_BOT_TOKEN", fallback_secret)
    bot_app.init_web_client("xoxb-init-fallback-should-not-be-used")
    _install_team("T_INACTIVE", "xoxb-deactivated-token", fernet_key, active=False)

    with caplog.at_level(logging.INFO):
        client = bot_app.get_slack_web_client("T_INACTIVE")

    assert client is None
    assert not any(r.levelno == logging.WARNING for r in caplog.records)
    assert fallback_secret not in caplog.text
    assert "xoxb-deactivated-token" not in caplog.text

    # Reactivating + evicting makes the workspace resolve again.
    _install_team("T_INACTIVE", "xoxb-reactivated-token", fernet_key, active=True)
    assert bot_app.get_slack_web_client("T_INACTIVE") is None  # still cached
    bot_app.evict_slack_web_client("T_INACTIVE")
    reactivated = bot_app.get_slack_web_client("T_INACTIVE")
    assert reactivated is not None
    assert reactivated.token == "xoxb-reactivated-token"


def test_missing_installation_falls_back_to_env_token_with_warning(
    db_engine, monkeypatch, caplog
):
    env_token = "xoxb-env-fallback-secret-123"
    monkeypatch.setenv("SLACK_BOT_TOKEN", env_token)

    with caplog.at_level(logging.WARNING):
        client = bot_app.get_slack_web_client("T_MISSING_WITH_ENV")

    assert client is not None
    assert client.token == env_token
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) == 1
    assert "T_MISSING_WITH_ENV" in warnings[0].getMessage()
    assert env_token not in caplog.text


def test_missing_installation_falls_back_to_init_web_client_token_with_warning(
    db_engine, caplog
):
    init_token = "xoxb-init-fallback-secret-456"
    bot_app.init_web_client(init_token)

    with caplog.at_level(logging.WARNING):
        client = bot_app.get_slack_web_client("T_MISSING_WITH_INIT")

    assert client is not None
    assert client.token == init_token
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) == 1
    assert init_token not in caplog.text


def test_missing_installation_without_fallback_returns_none(db_engine):
    assert bot_app.get_slack_web_client("T_NO_ROW_NO_ENV") is None


def test_empty_team_id_returns_none_without_db_lookup(monkeypatch):
    def fail_lookup(*_args, **_kwargs):
        raise AssertionError("get_slack_installation should not be called for empty team_id")

    monkeypatch.setattr(bot_app, "get_slack_installation", fail_lookup)
    assert bot_app.get_slack_web_client("") is None


def test_legacy_no_team_id_behavior(monkeypatch, caplog):
    with pytest.raises(RuntimeError, match="client not init"):
        bot_app.get_slack_web_client()

    env_token = "xoxb-legacy-env-token"
    monkeypatch.setenv("SLACK_BOT_TOKEN", env_token)
    with caplog.at_level(logging.WARNING):
        fallback_client = bot_app.get_slack_web_client()
    assert fallback_client.token == env_token
    assert any(r.levelno == logging.WARNING for r in caplog.records)
    assert env_token not in caplog.text

    bot_app.init_web_client("xoxb-legacy-init-token")
    init_client = bot_app.get_slack_web_client()
    assert init_client.token == "xoxb-legacy-init-token"


def test_musicpoll_archive_uses_explicit_team_slack_id(monkeypatch):
    captured = []

    fake_client = SimpleNamespace(team_id="T_WRONG_CLIENT_TEAM")

    def fake_from_json(msg, slack_channel_slack_id, team_slack_id):
        captured.append(team_slack_id)
        return SimpleNamespace(id=1, slack_id=msg["ts"], ts=msg["ts"], text=msg["text"])

    monkeypatch.setattr(
        musicpoll_mod.SlackMessageCreate,
        "from_slack_message_json",
        staticmethod(fake_from_json),
    )
    monkeypatch.setattr(
        musicpoll_mod,
        "upsert_message",
        lambda _create: SimpleNamespace(id=1),
    )

    # First call returns one message, next call returns empty to terminate recursion.
    calls = {"n": 0}

    def fetch_once(*args, **kwargs):
        calls["n"] += 1
        if calls["n"] == 1:
            return [{"ts": "100.0", "text": "hi"}]
        return []

    monkeypatch.setattr(
        musicpoll_mod.MusicPollArchiveMessages,
        "_fetch_slack_messages",
        staticmethod(fetch_once),
    )

    musicpoll_mod.MusicPollArchiveMessages._archive_slack_channel(
        "C123",
        fake_client,
        max_ts_offset=0.0,
        team_slack_id="T_EXPLICIT",
    )

    assert captured == ["T_EXPLICIT"]


def test_backfill_slack_user_info_activity_uses_explicit_team_id(monkeypatch):
    fake_client = MagicMock()
    fake_client.team_id = "T_SHOULD_NOT_USE"
    fake_client.team_info.side_effect = AssertionError(
        "team_info() should not be called when team_id is passed"
    )
    seen_teams = []

    monkeypatch.setattr(
        slack_activity,
        "get_slack_web_client",
        lambda team_id=None: fake_client if team_id == "T_EXPLICIT" else None,
    )
    monkeypatch.setattr(
        slack_activity,
        "get_user_teams_from_messages",
        lambda slack_team_slack_id: (seen_teams.append(slack_team_slack_id) or []),
    )

    result = asyncio.run(
        slack_activity.backfill_slack_user_info_activity(team_id="T_EXPLICIT")
    )
    assert result == []
    assert seen_teams == ["T_EXPLICIT"]

    # When client is None (inactive workspace), returns [] cleanly.
    result_inactive = asyncio.run(
        slack_activity.backfill_slack_user_info_activity(team_id="T_INACTIVE")
    )
    assert result_inactive == []


def test_riff_thread_reply_returns_true_when_client_inactive(monkeypatch, caplog):
    seen_team_ids = []

    monkeypatch.setattr(
        riff_mod,
        "get_slack_channel",
        lambda slack_channel_slack_id: SimpleNamespace(id=1),
    )
    monkeypatch.setattr(
        riff_mod,
        "get_post_by_channel_ts",
        lambda _channel_id, _ts: SimpleNamespace(id=99, thread_owner_slack_user_id="U1", trigger="scheduled"),
    )
    monkeypatch.setattr(
        riff_mod,
        "shitposter_gate",
        lambda _channel_id: SimpleNamespace(allowed=True),
    )

    def fake_get_client(team_id=None):
        seen_team_ids.append(team_id)
        return None

    monkeypatch.setattr(riff_mod, "get_slack_web_client", fake_get_client)

    event = {
        "team": "T_INACTIVE_RIFF",
        "channel": "C123",
        "thread_ts": "100.0",
        "ts": "101.0",
        "user": "U2",
        "text": "hello",
    }

    with caplog.at_level(logging.WARNING):
        handled = riff_mod.riff_thread_reply(event)

    assert handled is True
    assert seen_team_ids == ["T_INACTIVE_RIFF"]
    assert "T_INACTIVE_RIFF" in caplog.text

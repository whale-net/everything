"""Tests for Bolt authorize callback, uninstall/revocation handlers, and transport boundary."""

import logging

import pytest
from cryptography.fernet import Fernet
from slack_bolt.error import BoltError
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import create_engine

import friendly_computing_machine.src.friendly_computing_machine.bot.app as bot_app


class _RecordingFakeApp:
    """Stand-in for slack_bolt App that records registered event handlers."""

    def __init__(self):
        self.event_handlers: dict[str, list] = {}

    def event(self, event_name, **_kwargs):
        def deco(fn):
            self.event_handlers.setdefault(event_name, []).append(fn)
            return fn

        return deco

    def __getattr__(self, _name):
        def _maybe(*a, **k):
            if len(a) == 1 and not k and callable(a[0]):
                return a[0]

            def deco(fn):
                return fn

            return deco

        return _maybe


_fake_app = _RecordingFakeApp()
bot_app._app_instance = _fake_app

import friendly_computing_machine.src.friendly_computing_machine.bot.handlers.events as events_mod  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.db.util as db_util  # noqa: E402
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    TOKEN_ENCRYPTION_KEY_ENV,
    encrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    deactivate_slack_installation,
    get_slack_installation,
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
    enterprise_id: str | None = None,
    active: bool = True,
) -> SlackInstallation:
    enc = encrypt_token(token, key=fernet_key)
    row = upsert_slack_installation(
        team_id=team_id,
        enterprise_id=enterprise_id,
        bot_token_enc=enc,
        bot_user_id=f"U_{team_id}",
        bot_scopes="chat:write,commands",
    )
    if not active:
        deactivate_slack_installation(team_id)
    return row


def test_authorize_workspace_returns_decrypted_active_installation(
    db_engine, fernet_key, caplog
):
    secret_a = "xoxb-auth-secret-team-a"
    secret_b = "xoxb-auth-secret-team-b"
    row_a = _install_team("T_AUTH_A", secret_a, fernet_key, enterprise_id="E_ENT")
    _install_team("T_AUTH_B", secret_b, fernet_key)

    with caplog.at_level(logging.DEBUG):
        res_a = bot_app.authorize_workspace(team_id="T_AUTH_A")
        res_b = bot_app.authorize_workspace(team_id="T_AUTH_B")

    assert res_a.team_id == "T_AUTH_A"
    assert res_a.enterprise_id == "E_ENT"
    assert res_a.bot_user_id == "U_T_AUTH_A"
    assert res_a.bot_id == "U_T_AUTH_A"
    assert res_a.bot_token == secret_a

    assert res_b.team_id == "T_AUTH_B"
    assert res_b.bot_token == secret_b

    assert secret_a not in caplog.text
    assert secret_b not in caplog.text
    assert row_a.bot_token_enc not in caplog.text


def test_authorize_workspace_rejects_inactive_without_env_fallback(
    db_engine, fernet_key, monkeypatch, caplog
):
    fallback_token = "xoxb-fallback-must-not-be-used"
    monkeypatch.setenv("SLACK_BOT_TOKEN", fallback_token)
    bot_app.init_web_client("xoxb-init-must-not-be-used")
    _install_team("T_INACTIVE_AUTH", "xoxb-revoked", fernet_key, active=False)

    with caplog.at_level(logging.INFO):
        with pytest.raises(BoltError, match="inactive.*T_INACTIVE_AUTH"):
            bot_app.authorize_workspace(team_id="T_INACTIVE_AUTH")

    assert not any(r.levelno == logging.WARNING for r in caplog.records)
    assert fallback_token not in caplog.text
    assert "xoxb-revoked" not in caplog.text


def test_authorize_workspace_missing_row_falls_back_to_env_with_warning(
    db_engine, monkeypatch, caplog
):
    env_token = "xoxb-env-fallback-auth"
    monkeypatch.setenv("SLACK_BOT_TOKEN", env_token)

    with caplog.at_level(logging.WARNING):
        res = bot_app.authorize_workspace(enterprise_id="E1", team_id="T_MISS_ENV")

    assert res.team_id == "T_MISS_ENV"
    assert res.enterprise_id == "E1"
    assert res.bot_token == env_token
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) == 1
    assert "T_MISS_ENV" in warnings[0].getMessage()
    assert env_token not in caplog.text


def test_authorize_workspace_missing_row_falls_back_to_init_token_with_warning(
    db_engine, caplog
):
    init_token = "xoxb-init-fallback-auth"
    bot_app.init_web_client(init_token)

    with caplog.at_level(logging.WARNING):
        res = bot_app.authorize_workspace(team_id="T_MISS_INIT")

    assert res.team_id == "T_MISS_INIT"
    assert res.bot_token == init_token
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) == 1
    assert init_token not in caplog.text


def test_authorize_workspace_missing_row_no_fallback_raises_bolt_error(db_engine):
    with pytest.raises(BoltError, match="T_NO_ROW"):
        bot_app.authorize_workspace(team_id="T_NO_ROW")


def test_get_slack_app_uses_authorize_callback(monkeypatch):
    captured_kwargs = {}

    class _SpyApp:
        def __init__(self, **kwargs):
            captured_kwargs.update(kwargs)

    saved = bot_app._app_instance
    try:
        bot_app._app_instance = None
        monkeypatch.setattr(bot_app, "App", _SpyApp)
        app = bot_app.get_slack_app()
        assert isinstance(app, _SpyApp)
        assert captured_kwargs.get("authorize") is bot_app.authorize_workspace
        assert "client" not in captured_kwargs
        assert "token" not in captured_kwargs
    finally:
        bot_app._app_instance = saved


def test_event_handlers_are_registered():
    assert events_mod.handle_app_uninstalled in _fake_app.event_handlers.get(
        "app_uninstalled", []
    )
    assert events_mod.handle_tokens_revoked in _fake_app.event_handlers.get(
        "tokens_revoked", []
    )


def test_app_uninstalled_deactivates_row_and_evicts_only_target_team(
    db_engine, fernet_key, monkeypatch
):
    monkeypatch.setenv("SLACK_BOT_TOKEN", "xoxb-fallback-after-uninstall")
    _install_team("T_UNINSTALL", "xoxb-uninstall-tok", fernet_key)
    _install_team("T_STAY", "xoxb-stay-tok", fernet_key)

    # Warm client cache for both teams.
    assert bot_app.get_slack_web_client("T_UNINSTALL").token == "xoxb-uninstall-tok"
    stay_client = bot_app.get_slack_web_client("T_STAY")
    assert stay_client.token == "xoxb-stay-tok"

    # Slack delivers team_id on the outer body envelope for app_uninstalled.
    events_mod.handle_app_uninstalled(
        event={"type": "app_uninstalled"},
        body={"team_id": "T_UNINSTALL"},
    )

    row = get_slack_installation("T_UNINSTALL", active_only=False)
    assert row is not None
    assert row.active is False
    assert get_slack_installation("T_STAY", active_only=True) is not None

    # Evicted and inactive: no env fallback for client or Bolt authorize.
    assert bot_app.get_slack_web_client("T_UNINSTALL") is None
    with pytest.raises(BoltError, match="inactive.*T_UNINSTALL"):
        bot_app.authorize_workspace(team_id="T_UNINSTALL")

    # Other workspace remains cached and unaffected.
    assert bot_app.get_slack_web_client("T_STAY") is stay_client


def test_app_uninstalled_missing_row_logs_warning_and_evicts_cache(
    db_engine, monkeypatch, caplog
):
    monkeypatch.setenv("SLACK_BOT_TOKEN", "xoxb-cached-fallback")
    assert bot_app.get_slack_web_client("T_GHOST") is not None

    with caplog.at_level(logging.WARNING):
        events_mod.handle_app_uninstalled(event={"team_id": "T_GHOST"})

    assert "T_GHOST" not in bot_app._slack_client_by_team
    assert any(
        r.levelno == logging.WARNING and "T_GHOST" in r.getMessage()
        for r in caplog.records
    )


def test_app_uninstalled_missing_team_id_logs_warning(caplog):
    with caplog.at_level(logging.WARNING):
        events_mod.handle_app_uninstalled(event={"type": "app_uninstalled"}, body={})

    assert any(r.levelno == logging.WARNING for r in caplog.records)


def test_tokens_revoked_bot_token_deactivates_and_evicts(db_engine, fernet_key):
    _install_team("T_BOT_REV", "xoxb-bot-revoked", fernet_key)
    assert bot_app.get_slack_web_client("T_BOT_REV") is not None

    events_mod.handle_tokens_revoked(
        event={"type": "tokens_revoked", "tokens": {"bot": ["U_T_BOT_REV"], "oauth": []}},
        body={"team_id": "T_BOT_REV"},
    )

    row = get_slack_installation("T_BOT_REV", active_only=False)
    assert row is not None
    assert row.active is False
    assert bot_app.get_slack_web_client("T_BOT_REV") is None


def test_tokens_revoked_empty_tokens_payload_deactivates_and_evicts(
    db_engine, fernet_key
):
    _install_team("T_EMPTY_REV", "xoxb-empty-revoked", fernet_key)
    assert bot_app.get_slack_web_client("T_EMPTY_REV") is not None

    events_mod.handle_tokens_revoked(
        event={"type": "tokens_revoked"},
        body={"team_id": "T_EMPTY_REV"},
    )

    row = get_slack_installation("T_EMPTY_REV", active_only=False)
    assert row is not None
    assert row.active is False
    assert bot_app.get_slack_web_client("T_EMPTY_REV") is None


def test_tokens_revoked_user_oauth_only_keeps_bot_active(db_engine, fernet_key):
    _install_team("T_USER_REV", "xoxb-still-valid", fernet_key)
    cached = bot_app.get_slack_web_client("T_USER_REV")
    assert cached is not None

    events_mod.handle_tokens_revoked(
        event={"type": "tokens_revoked", "tokens": {"oauth": ["U_USER1"], "bot": []}},
        body={"team_id": "T_USER_REV"},
    )

    row = get_slack_installation("T_USER_REV", active_only=True)
    assert row is not None
    assert row.active is True
    assert bot_app.get_slack_web_client("T_USER_REV") is cached


def test_tokens_revoked_missing_team_id_logs_warning(caplog):
    with caplog.at_level(logging.WARNING):
        events_mod.handle_tokens_revoked(event={"type": "tokens_revoked"}, body={})

    assert any(r.levelno == logging.WARNING for r in caplog.records)

"""Unit tests for Slack multi-workspace OAuth routes in the web app (FR5)."""

import contextlib
import datetime
import importlib
import logging
from urllib.parse import parse_qs, urlparse

import pytest
from cryptography.fernet import Fernet
from fastapi.testclient import TestClient
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

import friendly_computing_machine.src.friendly_computing_machine.db.util as db_util
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    decrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.slack_installation import (
    SlackInstallation,
    SlackOAuthState,
)
web_app = importlib.import_module(
    "friendly_computing_machine.src.friendly_computing_machine.web.app"
)
from friendly_computing_machine.src.friendly_computing_machine.web.app import (
    SLACK_AUTHORIZE_URL,
    create_app,
)
from friendly_computing_machine.src.friendly_computing_machine.web.config import WebConfig

CLIENT_ID = "123456.789012"
CLIENT_SECRET = "slack-client-secret-SHOULD-NOT-LOG"
BOT_TOKEN = "xoxb-super-secret-bot-token-SHOULD-NOT-PERSIST-OR-LOG"
SCOPES = "chat:write,commands"
PUBLIC_URL = "https://fcm-web.example.com"


def _make_config(fernet_key: str, **overrides) -> WebConfig:
    defaults = dict(
        public_url=PUBLIC_URL,
        oidc_issuer_url="https://keycloak.example/realms/whagent",
        oidc_client_id="fcm-web-client",
        oidc_client_secret="oidc-secret",
        session_secret="test-session-secret",
        slack_client_id=CLIENT_ID,
        slack_client_secret=CLIENT_SECRET,
        slack_oauth_scopes=SCOPES,
        slack_oauth_redirect_uri="",
        slack_token_encryption_key=fernet_key,
    )
    defaults.update(overrides)
    return WebConfig(**defaults)


def _oauth_ok_payload(
    team_id: str = "T_WORKSPACE",
    team_name: str = "Acme Workspace",
    bot_token: str = BOT_TOKEN,
    bot_user_id: str = "U_BOT",
    scope: str = SCOPES,
    enterprise_id: str | None = None,
) -> dict:
    payload = {
        "ok": True,
        "access_token": bot_token,
        "bot_user_id": bot_user_id,
        "scope": scope,
        "team": {"id": team_id, "name": team_name},
        "authed_user": {"id": "U_INSTALLER"},
    }
    if enterprise_id is not None:
        payload["enterprise"] = {"id": enterprise_id}
    return payload


@pytest.fixture
def fernet_key() -> str:
    return Fernet.generate_key().decode("utf-8")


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


def _build_client(db_engine, config: WebConfig, **kwargs) -> TestClient:
    def _provider():
        return contextlib.nullcontext(Session(db_engine))

    app = create_app(config, session_provider=_provider, **kwargs)
    return TestClient(app)


def _get_installations(db_engine) -> list[SlackInstallation]:
    with Session(db_engine) as session:
        return list(session.exec(select(SlackInstallation)).all())


def _get_states(db_engine) -> list[SlackOAuthState]:
    with Session(db_engine) as session:
        return list(session.exec(select(SlackOAuthState)).all())


def test_config_redirect_uri_defaults_and_override(fernet_key):
    default_cfg = _make_config(fernet_key, slack_oauth_redirect_uri="")
    assert (
        default_cfg.effective_slack_redirect_uri
        == f"{PUBLIC_URL}/slack/oauth_redirect"
    )
    assert default_cfg.slack_oauth_configured is True

    explicit_uri = "https://oauth.custom.example/callback"
    explicit_cfg = _make_config(fernet_key, slack_oauth_redirect_uri=explicit_uri)
    assert explicit_cfg.effective_slack_redirect_uri == explicit_uri
    assert explicit_cfg.slack_oauth_configured is True

    missing_cfg = _make_config(fernet_key, slack_client_secret="")
    assert missing_cfg.slack_oauth_configured is False


def test_install_redirects_to_slack_and_persists_state(db_engine, fernet_key):
    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    resp = tc.get("/slack/install", follow_redirects=False)

    assert resp.status_code == 302
    location = resp.headers["location"]
    assert location.startswith(SLACK_AUTHORIZE_URL)
    params = parse_qs(urlparse(location).query)
    assert params["client_id"] == [CLIENT_ID]
    assert params["scope"] == [SCOPES]
    assert params["redirect_uri"] == [f"{PUBLIC_URL}/slack/oauth_redirect"]
    assert len(params["state"]) == 1

    states = _get_states(db_engine)
    assert len(states) == 1
    assert states[0].state == params["state"][0]


def test_install_uses_explicit_redirect_uri(db_engine, fernet_key):
    explicit_uri = "https://install.example.org/slack/oauth_redirect"
    cfg = _make_config(fernet_key, slack_oauth_redirect_uri=explicit_uri)
    tc = _build_client(db_engine, cfg)

    resp = tc.get("/slack/install", follow_redirects=False)

    assert resp.status_code == 302
    params = parse_qs(urlparse(resp.headers["location"]).query)
    assert params["redirect_uri"] == [explicit_uri]


def test_install_returns_503_when_unconfigured(db_engine, fernet_key):
    cfg = _make_config(fernet_key, slack_client_id="")
    tc = _build_client(db_engine, cfg)

    resp = tc.get("/slack/install", follow_redirects=False)

    assert resp.status_code == 503
    assert "Location" not in resp.headers
    assert "Install unavailable" in resp.text
    assert _get_states(db_engine) == []


def test_oauth_redirect_success_encrypts_and_persists_installation(
    db_engine, fernet_key, monkeypatch, caplog
):
    captured = {}

    async def _fake_exchange(client_id, client_secret, code, redirect_uri):
        captured.update(
            client_id=client_id,
            client_secret=client_secret,
            code=code,
            redirect_uri=redirect_uri,
        )
        return _oauth_ok_payload(
            team_name="<Acme & Co>", enterprise_id="E_ENT"
        )

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _fake_exchange)
    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    install_resp = tc.get("/slack/install", follow_redirects=False)
    state = parse_qs(urlparse(install_resp.headers["location"]).query)["state"][0]

    with caplog.at_level(logging.INFO):
        resp = tc.get(f"/slack/oauth_redirect?code=auth-code-1&state={state}")

    assert resp.status_code == 200
    assert "Installed" in resp.text
    # workspace name must be HTML-escaped
    assert "&lt;Acme &amp; Co&gt;" in resp.text
    assert "<Acme & Co>" not in resp.text

    assert captured == {
        "client_id": CLIENT_ID,
        "client_secret": CLIENT_SECRET,
        "code": "auth-code-1",
        "redirect_uri": f"{PUBLIC_URL}/slack/oauth_redirect",
    }

    rows = _get_installations(db_engine)
    assert len(rows) == 1
    row = rows[0]
    assert row.team_id == "T_WORKSPACE"
    assert row.enterprise_id == "E_ENT"
    assert row.bot_user_id == "U_BOT"
    assert row.bot_scopes == SCOPES
    assert row.active is True
    assert BOT_TOKEN not in row.bot_token_enc
    assert decrypt_token(row.bot_token_enc, key=fernet_key) == BOT_TOKEN

    # OAuth state is deleted atomically on consume
    assert _get_states(db_engine) == []

    logged = "\n".join(record.getMessage() for record in caplog.records)
    assert BOT_TOKEN not in logged
    assert CLIENT_SECRET not in logged


def test_oauth_redirect_rejects_invalid_and_replayed_state(
    db_engine, fernet_key, monkeypatch
):
    exchange_calls = 0

    async def _fake_exchange(**kwargs):
        nonlocal exchange_calls
        exchange_calls += 1
        return _oauth_ok_payload()

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _fake_exchange)
    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    bad_resp = tc.get("/slack/oauth_redirect?code=abc&state=does-not-exist")
    assert bad_resp.status_code == 400
    assert "invalid or has expired" in bad_resp.text
    assert exchange_calls == 0
    assert _get_installations(db_engine) == []

    # Issue and consume once, then replay the same state.
    install_resp = tc.get("/slack/install", follow_redirects=False)
    state = parse_qs(urlparse(install_resp.headers["location"]).query)["state"][0]
    first = tc.get(f"/slack/oauth_redirect?code=abc&state={state}")
    assert first.status_code == 200
    assert exchange_calls == 1

    replay = tc.get(f"/slack/oauth_redirect?code=def&state={state}")
    assert replay.status_code == 400
    assert "invalid or has expired" in replay.text
    assert exchange_calls == 1


def test_oauth_redirect_rejects_expired_state(db_engine, fernet_key, monkeypatch):
    exchange_calls = 0

    async def _fake_exchange(**kwargs):
        nonlocal exchange_calls
        exchange_calls += 1
        return _oauth_ok_payload()

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _fake_exchange)
    expired_state = "expired-state-token"
    with Session(db_engine) as session:
        session.add(
            SlackOAuthState(
                state=expired_state,
                expires_at=datetime.datetime.now(datetime.UTC)
                - datetime.timedelta(minutes=1),
            )
        )
        session.commit()

    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    resp = tc.get(f"/slack/oauth_redirect?code=abc&state={expired_state}")
    assert resp.status_code == 400
    assert "invalid or has expired" in resp.text
    assert exchange_calls == 0
    assert _get_installations(db_engine) == []


def test_oauth_redirect_handles_error_param_and_missing_params(
    db_engine, fernet_key, monkeypatch
):
    exchange_calls = 0

    async def _fake_exchange(**kwargs):
        nonlocal exchange_calls
        exchange_calls += 1
        return _oauth_ok_payload()

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _fake_exchange)
    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    denied = tc.get("/slack/oauth_redirect?error=access_denied")
    assert denied.status_code == 400
    assert "cancelled or denied" in denied.text

    missing_code = tc.get("/slack/oauth_redirect?state=some-state")
    assert missing_code.status_code == 400
    assert "Missing authorization code or state" in missing_code.text

    missing_state = tc.get("/slack/oauth_redirect?code=some-code")
    assert missing_state.status_code == 400
    assert "Missing authorization code or state" in missing_state.text

    assert exchange_calls == 0
    assert _get_installations(db_engine) == []


def test_oauth_redirect_handles_exchange_failures_and_bad_payload(
    db_engine, fernet_key, monkeypatch
):
    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    def _issue_state() -> str:
        r = tc.get("/slack/install", follow_redirects=False)
        return parse_qs(urlparse(r.headers["location"]).query)["state"][0]

    # Network / HTTP exception -> 502
    async def _raise_exchange(**kwargs):
        raise RuntimeError("boom")

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _raise_exchange)
    r_err = tc.get(f"/slack/oauth_redirect?code=abc&state={_issue_state()}")
    assert r_err.status_code == 502
    assert "token exchange" in r_err.text

    # ok: false -> 400
    async def _ok_false(**kwargs):
        return {"ok": False, "error": "invalid_code"}

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _ok_false)
    r_bad = tc.get(f"/slack/oauth_redirect?code=abc&state={_issue_state()}")
    assert r_bad.status_code == 400
    assert "rejected the authorization code" in r_bad.text

    # Incomplete installation payload -> 400
    async def _incomplete(**kwargs):
        return {"ok": True, "team": {"id": "T1"}, "access_token": BOT_TOKEN}

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _incomplete)
    r_inc = tc.get(f"/slack/oauth_redirect?code=abc&state={_issue_state()}")
    assert r_inc.status_code == 400
    assert "complete workspace installation" in r_inc.text

    assert _get_installations(db_engine) == []


def test_oauth_redirect_returns_500_on_encryption_error(
    db_engine, fernet_key, monkeypatch
):
    async def _fake_exchange(**kwargs):
        return _oauth_ok_payload()

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _fake_exchange)
    cfg = _make_config(fernet_key, slack_token_encryption_key="not-a-valid-fernet-key")
    tc = _build_client(db_engine, cfg)

    state = parse_qs(
        urlparse(tc.get("/slack/install", follow_redirects=False).headers["location"]).query
    )["state"][0]
    resp = tc.get(f"/slack/oauth_redirect?code=abc&state={state}")

    assert resp.status_code == 500
    assert "Could not store the Slack installation" in resp.text
    assert _get_installations(db_engine) == []


def test_slack_events_route_not_registered(db_engine, fernet_key):
    cfg = _make_config(fernet_key)
    tc = _build_client(db_engine, cfg)

    resp = tc.post("/slack/events", json={"type": "url_verification"})
    assert resp.status_code == 404

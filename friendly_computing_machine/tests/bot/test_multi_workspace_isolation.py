"""End-to-end multi-workspace isolation tests (NFR2, verifying FR1–FR8 and NFR1).

Exercises two workspaces (T_AAA, T_BBB) sharing one SQLite database with
overlapping channel IDs, user IDs, and ping group names to verify zero
cross-workspace token or DB-row leakage across installation storage, token
crypto, OAuth routes, Bolt authorize/uninstall/revocation, NFR1 fallback,
and background workers.
"""

import asyncio
import contextlib
import datetime
import importlib
import logging
from types import SimpleNamespace
from urllib.parse import parse_qs, urlparse

import pytest
from cryptography.fernet import Fernet
from fastapi.testclient import TestClient
from slack_bolt.error import BoltError
from slack_sdk.oauth.installation_store import Installation
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

import friendly_computing_machine.src.friendly_computing_machine.bot.app as bot_app


class _FakeApp:
    """Stand-in for slack_bolt App so handler modules import without a real token."""

    def __getattr__(self, _name):
        def _maybe(*a, **k):
            if len(a) == 1 and not k and callable(a[0]):
                return a[0]

            def deco(fn):
                return fn

            return deco

        return _maybe


bot_app._app_instance = _FakeApp()

import friendly_computing_machine.src.friendly_computing_machine.bot.handlers.events as events_mod  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.db.util as db_util  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity as ping_queue_activity  # noqa: E402
import friendly_computing_machine.src.friendly_computing_machine.temporal.slack.activity as slack_activity  # noqa: E402
from friendly_computing_machine.src.friendly_computing_machine.bot.installation_store import (  # noqa: E402
    PostgresInstallationStore,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (  # noqa: E402
    TOKEN_ENCRYPTION_KEY_ENV,
    TokenCryptoError,
    decrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (  # noqa: E402
    get_slack_installation,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.identity_dal import (  # noqa: E402
    complete_link,
    get_keycloak_identity,
    mint_link_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_dal import (  # noqa: E402
    get_music_poll_channels,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (  # noqa: E402
    add_member,
    create_ping_group,
    list_live_members,
    list_live_ping_groups,
    remove_member,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (  # noqa: E402
    JoinOutcome,
    get_queue_snapshot,
    join_queue,
    list_tags,
    open_queue,
    set_queue_message,
    tag_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_dal import (  # noqa: E402
    get_music_poll_channel_slack_ids,
    get_slack_channel,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base  # noqa: E402
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (  # noqa: E402
    MusicPoll,
    MusicPollInstance,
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
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (  # noqa: E402
    SlackChannel,
    SlackCommand,
    SlackKeycloakIdentity,
    SlackLinkToken,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack_installation import (  # noqa: E402
    SlackInstallation,
    SlackOAuthState,
)
from friendly_computing_machine.src.friendly_computing_machine.web.config import (  # noqa: E402
    WebConfig,
)

web_app = importlib.import_module(
    "friendly_computing_machine.src.friendly_computing_machine.web.app"
)

TEAM_A = "T_AAA"
TEAM_B = "T_BBB"
TOKEN_A = "xoxb-workspace-a-secret-token-111"
TOKEN_B = "xoxb-workspace-b-secret-token-222"
FALLBACK_TOKEN = "xoxb-legacy-env-fallback-token-999"
PUBLIC_URL = "https://fcm-web.example.com"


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
        engine,
        tables=[
            SlackInstallation.__table__,
            SlackOAuthState.__table__,
            SlackChannel.__table__,
            SlackCommand.__table__,
            MusicPoll.__table__,
            MusicPollInstance.__table__,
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
            SlackKeycloakIdentity.__table__,
            SlackLinkToken.__table__,
        ],
    )
    monkeypatch.setattr(db_util, "get_engine", lambda: engine)
    return engine


@pytest.fixture(autouse=True)
def clean_client_state(monkeypatch):
    with bot_app._slack_client_cache_lock:
        bot_app._slack_client_by_team.clear()
    bot_app.__GLOBALS.clear()
    monkeypatch.delenv("SLACK_BOT_TOKEN", raising=False)
    yield
    with bot_app._slack_client_cache_lock:
        bot_app._slack_client_by_team.clear()
    bot_app.__GLOBALS.clear()


def _save_installation(
    store: PostgresInstallationStore, team_id: str, token: str
) -> None:
    store.save(
        Installation(
            team_id=team_id,
            user_id=f"U_INSTALLER_{team_id}",
            bot_token=token,
            bot_user_id=f"U_BOT_{team_id}",
            bot_scopes=["chat:write", "commands"],
        )
    )


def _make_web_client(db_engine, fernet_key: bytes) -> TestClient:
    cfg = WebConfig(
        public_url=PUBLIC_URL,
        oidc_issuer_url="https://keycloak.example/realms/whagent",
        oidc_client_id="fcm-web-client",
        oidc_client_secret="oidc-secret",
        session_secret="test-session-secret",
        slack_client_id="123456.789012",
        slack_client_secret="slack-client-secret-not-logged",
        slack_oauth_scopes="chat:write,commands",
        slack_oauth_redirect_uri="",
        slack_token_encryption_key=fernet_key.decode("utf-8"),
    )
    app = web_app.create_app(
        cfg, session_provider=lambda: contextlib.nullcontext(Session(db_engine))
    )
    return TestClient(app)


# ---------------------------------------------------------------------------
# 1. Installation store, token encryption round-trip, and log hygiene
# ---------------------------------------------------------------------------


def test_installation_store_encryption_roundtrip_and_no_token_logging(
    db_engine, fernet_key, caplog
):
    store = PostgresInstallationStore(encryption_key=fernet_key)

    with caplog.at_level(logging.DEBUG):
        _save_installation(store, TEAM_A, TOKEN_A)
        _save_installation(store, TEAM_B, TOKEN_B)

        row_a = get_slack_installation(TEAM_A, active_only=True)
        row_b = get_slack_installation(TEAM_B, active_only=True)
        assert row_a is not None and row_b is not None
        assert TOKEN_A not in row_a.bot_token_enc
        assert TOKEN_B not in row_b.bot_token_enc
        assert decrypt_token(row_a.bot_token_enc, key=fernet_key) == TOKEN_A
        assert decrypt_token(row_b.bot_token_enc, key=fernet_key) == TOKEN_B

        # Wrong key fails closed without exposing ciphertext or plaintext.
        wrong_key = Fernet.generate_key()
        with pytest.raises(TokenCryptoError) as exc_info:
            decrypt_token(row_a.bot_token_enc, key=wrong_key)
        assert TOKEN_A not in str(exc_info.value)
        assert row_a.bot_token_enc not in str(exc_info.value)

        # Store lookups, client resolver, and Bolt authorize isolate A and B.
        assert store.find_bot(enterprise_id=None, team_id=TEAM_A).bot_token == TOKEN_A
        assert store.find_bot(enterprise_id=None, team_id=TEAM_B).bot_token == TOKEN_B
        assert bot_app.get_slack_web_client(TEAM_A).token == TOKEN_A
        assert bot_app.get_slack_web_client(TEAM_B).token == TOKEN_B
        assert bot_app.authorize_workspace(team_id=TEAM_A).bot_token == TOKEN_A
        assert bot_app.authorize_workspace(team_id=TEAM_B).bot_token == TOKEN_B

        # Deactivating A leaves B active.
        store.delete_installation(enterprise_id=None, team_id=TEAM_A)
        assert store.find_installation(enterprise_id=None, team_id=TEAM_A) is None
        assert store.find_installation(enterprise_id=None, team_id=TEAM_B).bot_token == TOKEN_B

    logs = caplog.text
    for secret in (TOKEN_A, TOKEN_B, row_a.bot_token_enc, row_b.bot_token_enc):
        assert secret not in logs


# ---------------------------------------------------------------------------
# 2. DB row isolation across channels, ping groups, ping queues, identity links
# ---------------------------------------------------------------------------


def test_db_row_isolation_across_all_workspace_stores(db_engine):
    now = datetime.datetime(2026, 12, 29, 12, 0, tzinfo=datetime.UTC)
    with Session(db_engine) as session:
        # Channels (overlapping slack_id="C_SHARED") + MusicPoll
        chan_a = SlackChannel(
            slack_id="C_SHARED",
            slack_team_slack_id=TEAM_A,
            name="general-a",
            channel_type="channel",
        )
        chan_b = SlackChannel(
            slack_id="C_SHARED",
            slack_team_slack_id=TEAM_B,
            name="general-b",
            channel_type="channel",
        )
        session.add_all([chan_a, chan_b])
        session.flush()
        session.add_all(
            [
                MusicPoll(slack_channel_id=chan_a.id, start_date=now, name="poll-a"),
                MusicPoll(slack_channel_id=chan_b.id, start_date=now, name="poll-b"),
            ]
        )
        session.commit()

        assert (
            get_slack_channel(
                slack_channel_slack_id="C_SHARED",
                slack_team_slack_id=TEAM_A,
                session=session,
            ).name
            == "general-a"
        )
        assert (
            get_slack_channel(
                slack_channel_slack_id="C_SHARED",
                slack_team_slack_id=TEAM_B,
                session=session,
            ).name
            == "general-b"
        )
        assert [p.music_poll.name for p in get_music_poll_channels(slack_team_slack_id=TEAM_A, session=session)] == ["poll-a"]
        assert [p.music_poll.name for p in get_music_poll_channels(slack_team_slack_id=TEAM_B, session=session)] == ["poll-b"]

        # Ping groups: same live name succeeds across workspaces, rejected within one.
        group_a = create_ping_group(TEAM_A, "crew", "U_SHARED", session=session)
        group_b = create_ping_group(TEAM_B, "crew", "U_SHARED", session=session)
        assert group_a is not None and group_b is not None
        assert group_a.id != group_b.id
        assert create_ping_group(TEAM_A, "CREW", "U_SHARED", session=session) is None
        assert [g.id for g in list_live_ping_groups(TEAM_A, session=session)] == [group_a.id]
        assert [g.id for g in list_live_ping_groups(TEAM_B, session=session)] == [group_b.id]

        assert add_member(group_a.id, TEAM_A, "U_SHARED", "U_SHARED", session=session) is True
        # Cross-team mutations on A's group must fail closed.
        assert add_member(group_a.id, TEAM_B, "U_INTRUDER", "U_INTRUDER", session=session) is False
        assert remove_member(group_a.id, TEAM_B, "U_SHARED", "U_INTRUDER", session=session) is False
        assert soft_delete_ping_group(group_a.id, TEAM_B, "U_INTRUDER", session=session) is False
        assert list_live_members(group_a.id, session=session) == [(TEAM_A, "U_SHARED")]

        # Ping queues: cross-team join and tag must be rejected.
        queue_a = open_queue(TEAM_A, "C_SHARED", "U_SHARED", datetime.timedelta(minutes=30), now, session=session)
        queue_b = open_queue(TEAM_B, "C_SHARED", "U_SHARED", datetime.timedelta(minutes=30), now, session=session)
        assert join_queue(queue_a.id, TEAM_B, "U_SHARED", now, session=session) == JoinOutcome.NOT_FOUND
        assert join_queue(queue_a.id, TEAM_A, "U_SHARED", now, session=session) == JoinOutcome.JOINED
        assert get_queue_snapshot(queue_a.id, session=session).joined_count == 1
        assert get_queue_snapshot(queue_b.id, session=session).joined_count == 0

        with pytest.raises(ValueError, match="not live"):
            tag_groups(queue_a.id, [group_b.id], "U_SHARED", now, session=session)
        assert list_tags(queue_a.id, session=session) == []
        assert tag_groups(queue_a.id, [group_a.id], "U_SHARED", now, session=session) == [group_a.id]

        # Identity links (overlapping slack_user_id="U_SHARED")
        tok_a = mint_link_token(TEAM_A, "U_SHARED", session=session)
        tok_b = mint_link_token(TEAM_B, "U_SHARED", session=session)
        assert complete_link(tok_a, "https://iss-a.example", "sub-a", session=session) is not None
        assert complete_link(tok_b, "https://iss-b.example", "sub-b", session=session) is not None

        id_a = get_keycloak_identity(TEAM_A, "U_SHARED", session=session)
        id_b = get_keycloak_identity(TEAM_B, "U_SHARED", session=session)
        assert id_a.keycloak_sub == "sub-a"
        assert id_b.keycloak_sub == "sub-b"

    # Non-session helper scopes via DB engine.
    assert get_music_poll_channel_slack_ids(slack_team_slack_id=TEAM_A) == {"C_SHARED"}
    assert get_music_poll_channel_slack_ids(slack_team_slack_id=TEAM_B) == {"C_SHARED"}


# ---------------------------------------------------------------------------
# 3. Uninstall & revocation evict cache and cause background jobs to skip + WARN
# ---------------------------------------------------------------------------


def test_uninstall_and_revocation_evict_cache_and_workers_skip_with_warning(
    db_engine, fernet_key, monkeypatch, caplog
):
    monkeypatch.setenv("SLACK_BOT_TOKEN", FALLBACK_TOKEN)
    store = PostgresInstallationStore(encryption_key=fernet_key)
    _save_installation(store, TEAM_A, TOKEN_A)
    _save_installation(store, TEAM_B, TOKEN_B)

    # Warm TTL cache for both workspaces.
    client_a_before = bot_app.get_slack_web_client(TEAM_A)
    client_b_before = bot_app.get_slack_web_client(TEAM_B)
    assert client_a_before.token == TOKEN_A
    assert client_b_before.token == TOKEN_B

    # Seed one open ping queue per workspace.
    now = datetime.datetime(2026, 12, 29, 12, 0, tzinfo=datetime.UTC)
    q_a = open_queue(TEAM_A, "C_A", "U1", datetime.timedelta(hours=1), now)
    q_b = open_queue(TEAM_B, "C_B", "U2", datetime.timedelta(hours=1), now)
    set_queue_message(q_a.id, "100.1")
    set_queue_message(q_b.id, "200.2")

    # Uninstall A -> deactivated & evicted; B remains active & cached.
    events_mod.handle_app_uninstalled(
        event={"type": "app_uninstalled"},
        body={"team_id": TEAM_A},
    )
    assert get_slack_installation(TEAM_A, active_only=False).active is False
    assert bot_app.get_slack_web_client(TEAM_A) is None
    with pytest.raises(BoltError, match=f"inactive.*{TEAM_A}"):
        bot_app.authorize_workspace(team_id=TEAM_A)
    assert bot_app.get_slack_web_client(TEAM_B) is client_b_before

    # Background ping queue tick skips A with WARNING and updates only B with B's token.
    updated_with_tokens: list[tuple[str, str]] = []
    real_get_client = bot_app.get_slack_web_client

    class _RecordingClient:
        def __init__(self, token):
            self.token = token

        def chat_update(self, **kwargs):
            updated_with_tokens.append((self.token, kwargs["channel"]))
            return {"ok": True}

    def spy_get_client(team_id=None):
        client = real_get_client(team_id)
        if client is None:
            return None
        return _RecordingClient(client.token)

    monkeypatch.setattr(ping_queue_activity, "get_slack_web_client", spy_get_client)
    caplog.clear()
    with caplog.at_level(logging.WARNING):
        asyncio.run(ping_queue_activity.tick_ping_queues_activity(now))

    assert updated_with_tokens == [(TOKEN_B, "C_B")]
    assert any(
        r.levelno == logging.WARNING and TEAM_A in r.getMessage()
        for r in caplog.records
    )

    # Revoke B's bot token -> deactivated & evicted; user backfill skips B with WARNING.
    events_mod.handle_tokens_revoked(
        event={"type": "tokens_revoked", "tokens": {"bot": [f"U_BOT_{TEAM_B}"], "oauth": []}},
        body={"team_id": TEAM_B},
    )
    assert get_slack_installation(TEAM_B, active_only=False).active is False
    assert bot_app.get_slack_web_client(TEAM_B) is None
    monkeypatch.setattr(slack_activity, "get_slack_web_client", real_get_client)

    caplog.clear()
    with caplog.at_level(logging.WARNING):
        result = asyncio.run(slack_activity.backfill_slack_user_info_activity(team_id=TEAM_B))

    assert result == []
    assert any(
        r.levelno == logging.WARNING and TEAM_B in r.getMessage()
        for r in caplog.records
    )
    assert TOKEN_A not in caplog.text
    assert TOKEN_B not in caplog.text
    assert FALLBACK_TOKEN not in caplog.text


# ---------------------------------------------------------------------------
# 4. OAuth /slack/install + /slack/oauth_redirect end-to-end state validation
# ---------------------------------------------------------------------------


def test_oauth_flow_state_validation_persists_and_resolves_isolated_workspaces(
    db_engine, fernet_key, monkeypatch, caplog
):
    async def _fake_exchange(client_id, client_secret, code, redirect_uri):
        if code == "code-a":
            return {
                "ok": True,
                "access_token": TOKEN_A,
                "bot_user_id": f"U_BOT_{TEAM_A}",
                "scope": "chat:write,commands",
                "team": {"id": TEAM_A, "name": "Workspace A"},
            }
        return {
            "ok": True,
            "access_token": TOKEN_B,
            "bot_user_id": f"U_BOT_{TEAM_B}",
            "scope": "chat:write,commands",
            "team": {"id": TEAM_B, "name": "Workspace B"},
        }

    monkeypatch.setattr(web_app, "_exchange_slack_oauth_code", _fake_exchange)
    tc = _make_web_client(db_engine, fernet_key)

    # Missing state rejected.
    assert tc.get("/slack/oauth_redirect?code=code-a").status_code == 400
    # Unknown state rejected.
    assert tc.get("/slack/oauth_redirect?code=code-a&state=unknown").status_code == 400
    # Expired state rejected.
    with Session(db_engine) as session:
        session.add(
            SlackOAuthState(
                state="expired-state",
                expires_at=datetime.datetime.now(datetime.UTC)
                - datetime.timedelta(seconds=30),
            )
        )
        session.commit()
    assert tc.get("/slack/oauth_redirect?code=code-a&state=expired-state").status_code == 400
    with Session(db_engine) as session:
        assert session.exec(select(SlackInstallation)).all() == []

    # Valid flow for Workspace A, then replay rejected.
    install_a = tc.get("/slack/install", follow_redirects=False)
    assert install_a.status_code == 302
    state_a = parse_qs(urlparse(install_a.headers["location"]).query)["state"][0]

    with caplog.at_level(logging.INFO):
        assert tc.get(f"/slack/oauth_redirect?code=code-a&state={state_a}").status_code == 200
        assert tc.get(f"/slack/oauth_redirect?code=code-b&state={state_a}").status_code == 400

        # Valid flow for Workspace B.
        install_b = tc.get("/slack/install", follow_redirects=False)
        state_b = parse_qs(urlparse(install_b.headers["location"]).query)["state"][0]
        assert tc.get(f"/slack/oauth_redirect?code=code-b&state={state_b}").status_code == 200

    # Both installations resolve strictly to their own decrypted bot token.
    assert bot_app.get_slack_web_client(TEAM_A).token == TOKEN_A
    assert bot_app.get_slack_web_client(TEAM_B).token == TOKEN_B
    assert bot_app.authorize_workspace(team_id=TEAM_A).bot_token == TOKEN_A
    assert bot_app.authorize_workspace(team_id=TEAM_B).bot_token == TOKEN_B

    assert TOKEN_A not in caplog.text
    assert TOKEN_B not in caplog.text


# ---------------------------------------------------------------------------
# 5. NFR1 fallback: used with WARNING when row missing, never when inactive
# ---------------------------------------------------------------------------


def test_nfr1_fallback_missing_vs_inactive_installation(
    db_engine, fernet_key, monkeypatch, caplog
):
    monkeypatch.setenv("SLACK_BOT_TOKEN", FALLBACK_TOKEN)
    store = PostgresInstallationStore(encryption_key=fernet_key)
    _save_installation(store, "T_INACTIVE", TOKEN_A)
    store.delete_installation(enterprise_id=None, team_id="T_INACTIVE")

    # No row -> fallback token used with WARNING, plaintext token not logged.
    with caplog.at_level(logging.WARNING):
        legacy_client = bot_app.get_slack_web_client("T_LEGACY")
        legacy_auth = bot_app.authorize_workspace(team_id="T_LEGACY")

    assert legacy_client is not None and legacy_client.token == FALLBACK_TOKEN
    assert legacy_auth.bot_token == FALLBACK_TOKEN
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert len(warnings) >= 1
    assert all("T_LEGACY" in r.getMessage() for r in warnings)
    assert FALLBACK_TOKEN not in caplog.text

    # Inactive row -> fallback MUST NOT be used and no fallback WARNING logged.
    caplog.clear()
    with caplog.at_level(logging.INFO):
        assert bot_app.get_slack_web_client("T_INACTIVE") is None
        with pytest.raises(BoltError, match="inactive.*T_INACTIVE"):
            bot_app.authorize_workspace(team_id="T_INACTIVE")

    assert not any(r.levelno == logging.WARNING for r in caplog.records)
    assert FALLBACK_TOKEN not in caplog.text
    assert TOKEN_A not in caplog.text

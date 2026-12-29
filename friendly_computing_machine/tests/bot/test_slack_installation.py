"""Unit tests for token encryption, Slack installation DAL, and Bolt stores."""

import datetime
import logging

import pytest
from cryptography.fernet import Fernet
from slack_sdk.oauth.installation_store import Bot, Installation
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

import friendly_computing_machine.src.friendly_computing_machine.db.util as db_util
from friendly_computing_machine.src.friendly_computing_machine.bot.installation_store import (
    PostgresInstallationStore,
    PostgresOAuthStateStore,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    TOKEN_ENCRYPTION_KEY_ENV,
    TokenCryptoError,
    decrypt_token,
    encrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    consume_oauth_state,
    create_oauth_state,
    deactivate_slack_installation,
    delete_slack_installation,
    get_slack_installation,
    list_slack_installations,
    purge_expired_oauth_states,
    upsert_slack_installation,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.slack_installation import (
    SlackInstallation,
    SlackOAuthState,
)


@pytest.fixture
def fernet_key() -> bytes:
    return Fernet.generate_key()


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


# --- token_crypto ---


def test_encrypt_decrypt_round_trip(fernet_key):
    token = "xoxb-super-secret-token"
    enc = encrypt_token(token, key=fernet_key)
    assert enc != token
    assert token not in enc
    assert decrypt_token(enc, key=fernet_key) == token


def test_encrypt_decrypt_uses_env_var(monkeypatch, fernet_key):
    monkeypatch.setenv(TOKEN_ENCRYPTION_KEY_ENV, fernet_key.decode("utf-8"))
    token = "xoxb-env-token"
    enc = encrypt_token(token)
    assert decrypt_token(enc) == token


def test_missing_env_key_raises(monkeypatch):
    monkeypatch.delenv(TOKEN_ENCRYPTION_KEY_ENV, raising=False)
    with pytest.raises(TokenCryptoError):
        encrypt_token("xoxb-token")


def test_wrong_key_raises_without_leaking_secret(fernet_key):
    token = "xoxb-never-leak-this"
    enc = encrypt_token(token, key=fernet_key)
    other_key = Fernet.generate_key()
    with pytest.raises(TokenCryptoError) as exc_info:
        decrypt_token(enc, key=other_key)
    msg = str(exc_info.value)
    assert token not in msg
    assert other_key.decode("utf-8") not in msg
    assert fernet_key.decode("utf-8") not in msg


def test_empty_inputs_rejected(fernet_key):
    with pytest.raises(TokenCryptoError):
        encrypt_token("", key=fernet_key)
    with pytest.raises(TokenCryptoError):
        decrypt_token("", key=fernet_key)


def test_invalid_key_raises():
    with pytest.raises(TokenCryptoError):
        encrypt_token("xoxb-token", key=b"not-a-valid-fernet-key")


# --- DAL ---


def test_installation_dal_lifecycle(db_engine):
    row = upsert_slack_installation(
        team_id="T111",
        bot_token_enc="enc-1",
        bot_user_id="U_BOT_1",
        bot_scopes="chat:write,commands",
        enterprise_id="E1",
    )
    assert row.active is True
    assert row.team_id == "T111"

    fetched = get_slack_installation("T111")
    assert fetched is not None
    assert fetched.bot_token_enc == "enc-1"
    assert fetched.enterprise_id == "E1"

    # Update existing row by team_id
    updated = upsert_slack_installation(
        team_id="T111",
        bot_token_enc="enc-2",
        bot_user_id="U_BOT_1",
        bot_scopes="chat:write",
        enterprise_id=None,
    )
    assert updated.id == row.id
    assert updated.bot_token_enc == "enc-2"
    assert updated.enterprise_id is None

    upsert_slack_installation(
        team_id="T222",
        bot_token_enc="enc-3",
        bot_user_id="U_BOT_2",
        bot_scopes="commands",
    )
    assert [r.team_id for r in list_slack_installations()] == ["T111", "T222"]

    assert deactivate_slack_installation("T111") is True
    assert deactivate_slack_installation("T_MISSING") is False
    assert get_slack_installation("T111", active_only=True) is None
    assert get_slack_installation("T111", active_only=False) is not None
    assert [r.team_id for r in list_slack_installations(active_only=True)] == ["T222"]
    assert [r.team_id for r in list_slack_installations(active_only=False)] == [
        "T111",
        "T222",
    ]

    assert delete_slack_installation("T111") is True
    assert delete_slack_installation("T111") is False
    assert get_slack_installation("T111", active_only=False) is None


def test_oauth_state_dal_single_use_and_expiry(db_engine):
    now = datetime.datetime(2026, 12, 29, 12, 0, tzinfo=datetime.UTC)
    create_oauth_state("state-valid", expires_at=now + datetime.timedelta(minutes=10))
    create_oauth_state("state-expired", expires_at=now - datetime.timedelta(seconds=1))

    assert consume_oauth_state("state-missing", now=now) is False
    assert consume_oauth_state("state-expired", now=now) is False
    assert consume_oauth_state("state-valid", now=now) is True
    # Single-use: second consume fails
    assert consume_oauth_state("state-valid", now=now) is False

    # Purge removes only expired rows
    create_oauth_state("state-still-good", expires_at=now + datetime.timedelta(minutes=5))
    removed = purge_expired_oauth_states(now=now)
    assert removed == 1
    assert consume_oauth_state("state-still-good", now=now) is True


# --- Bolt stores ---


def test_postgres_installation_store_encrypts_at_rest(db_engine, fernet_key, caplog):
    caplog.set_level(logging.DEBUG)
    store = PostgresInstallationStore(encryption_key=fernet_key)
    plaintext_token = "xoxb-plaintext-secret-999"

    store.save(
        Installation(
            enterprise_id="E42",
            team_id="T42",
            user_id="U_INSTALLER",
            bot_token=plaintext_token,
            bot_user_id="UBOT42",
            bot_scopes=["chat:write", "commands"],
            installed_at=1700000000.0,
        )
    )

    # Confirm ciphertext in DB does not contain plaintext token
    with Session(db_engine) as session:
        raw_row = session.exec(
            select(SlackInstallation).where(SlackInstallation.team_id == "T42")
        ).first()
    assert raw_row is not None
    assert plaintext_token not in raw_row.bot_token_enc

    found = store.find_installation(enterprise_id="E42", team_id="T42")
    assert found is not None
    assert found.team_id == "T42"
    assert found.enterprise_id == "E42"
    assert found.bot_token == plaintext_token
    assert found.bot_user_id == "UBOT42"
    assert found.bot_scopes == ["chat:write", "commands"]

    found_bot = store.find_bot(enterprise_id="E42", team_id="T42")
    assert found_bot is not None
    assert found_bot.bot_token == plaintext_token
    assert found_bot.bot_scopes == ["chat:write", "commands"]

    # Never log plaintext token or encryption key
    assert plaintext_token not in caplog.text
    assert fernet_key.decode("utf-8") not in caplog.text

    # Re-save via save_bot
    new_token = "xoxb-rotated-bot-token"
    store.save_bot(
        Bot(
            enterprise_id="E42",
            team_id="T42",
            bot_token=new_token,
            bot_id="BBOT42",
            bot_user_id="UBOT42",
            bot_scopes=["chat:write"],
            installed_at=1700000100.0,
        )
    )
    assert store.find_bot(enterprise_id="E42", team_id="T42").bot_token == new_token

    # Deactivate via delete_installation / delete_all
    store.delete_installation(enterprise_id="E42", team_id="T42")
    assert store.find_installation(enterprise_id="E42", team_id="T42") is None
    assert store.find_bot(enterprise_id="E42", team_id="T42") is None


def test_postgres_oauth_state_store_round_trip(db_engine):
    store = PostgresOAuthStateStore(expiration_seconds=60)
    state = store.issue()
    assert isinstance(state, str) and len(state) > 0
    assert store.consume(state) is True
    assert store.consume(state) is False
    assert store.consume("") is False

    expired_store = PostgresOAuthStateStore(expiration_seconds=-1)
    expired_state = expired_store.issue()
    assert expired_store.consume(expired_state) is False


def test_postgres_installation_store_validation_and_reactivation(db_engine, fernet_key):
    store = PostgresInstallationStore(encryption_key=fernet_key)

    with pytest.raises(ValueError):
        store.save(
            Installation(
                team_id="", user_id="U1", bot_token="xoxb-1", bot_user_id="UB1"
            )
        )
    with pytest.raises(ValueError):
        store.save(
            Installation(
                team_id="T99", user_id="U1", bot_token="", bot_user_id="UB1"
            )
        )
    with pytest.raises(ValueError):
        store.save(
            Installation(
                team_id="T99", user_id="U1", bot_token="xoxb-1", bot_user_id=""
            )
        )
    with pytest.raises(ValueError):
        store.save_bot(
            Bot(
                team_id="",
                bot_token="xoxb-1",
                bot_id="B1",
                bot_user_id="UB1",
                installed_at=1700000000.0,
            )
        )
    with pytest.raises(ValueError):
        store.save_bot(
            Bot(
                team_id="T99",
                bot_token="",
                bot_id="B1",
                bot_user_id="UB1",
                installed_at=1700000000.0,
            )
        )
    with pytest.raises(ValueError):
        store.save_bot(
            Bot(
                team_id="T99",
                bot_token="xoxb-1",
                bot_id="B1",
                bot_user_id="",
                installed_at=1700000000.0,
            )
        )

    assert store.find_installation(enterprise_id=None, team_id=None) is None
    assert store.find_installation(enterprise_id=None, team_id="") is None
    assert store.find_bot(enterprise_id=None, team_id=None) is None
    assert store.find_bot(enterprise_id=None, team_id="") is None

    store.save_bot(
        Bot(
            enterprise_id=None,
            team_id="T99",
            bot_token="xoxb-99",
            bot_id="B99",
            bot_user_id="UB99",
            bot_scopes=["chat:write"],
            installed_at=1700000000.0,
        )
    )
    store.delete_bot(enterprise_id=None, team_id="T99")
    assert store.find_bot(enterprise_id=None, team_id="T99") is None

    # Re-installing a deactivated workspace reactivates it
    store.save(
        Installation(
            enterprise_id=None,
            team_id="T99",
            user_id="U99",
            bot_token="xoxb-99-reinstalled",
            bot_user_id="UB99",
            bot_scopes=["chat:write"],
            installed_at=1700000200.0,
        )
    )
    restored = store.find_installation(enterprise_id=None, team_id="T99")
    assert restored is not None
    assert restored.bot_token == "xoxb-99-reinstalled"

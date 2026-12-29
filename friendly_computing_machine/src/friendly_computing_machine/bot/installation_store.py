"""Postgres-backed Slack SDK InstallationStore and OAuthStateStore."""

import datetime
import logging
import uuid
from typing import Optional

from slack_sdk.oauth.installation_store import Bot, Installation, InstallationStore
from slack_sdk.oauth.state_store import OAuthStateStore

from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    decrypt_token,
    encrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_installation_dal import (
    consume_oauth_state,
    create_oauth_state,
    deactivate_slack_installation,
    get_slack_installation,
    upsert_slack_installation,
)


def _format_scopes(scopes: Optional[list[str] | tuple[str, ...] | str]) -> str:
    if not scopes:
        return ""
    if isinstance(scopes, str):
        return scopes
    return ",".join(s.strip() for s in scopes if s and s.strip())


def _parse_scopes(raw: str) -> list[str]:
    if not raw:
        return []
    return [s.strip() for s in raw.split(",") if s.strip()]


def _to_timestamp(dt: Optional[datetime.datetime]) -> float:
    if dt is None:
        return datetime.datetime.now(datetime.UTC).timestamp()
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=datetime.UTC)
    return dt.timestamp()


def _from_timestamp(ts: Optional[float]) -> datetime.datetime:
    if ts is None:
        return datetime.datetime.now(datetime.UTC)
    return datetime.datetime.fromtimestamp(ts, tz=datetime.UTC)


class PostgresInstallationStore(InstallationStore):
    """Stores encrypted per-workspace Slack bot installations in Postgres."""

    def __init__(
        self,
        encryption_key: bytes | str | None = None,
        logger: Optional[logging.Logger] = None,
    ):
        self._encryption_key = encryption_key
        self._logger = logger or logging.getLogger(__name__)

    @property
    def logger(self) -> logging.Logger:
        return self._logger

    def save(self, installation: Installation) -> None:
        if not installation.team_id:
            raise ValueError("installation.team_id is required")
        if not installation.bot_token:
            raise ValueError("installation.bot_token is required")
        if not installation.bot_user_id:
            raise ValueError("installation.bot_user_id is required")

        token_enc = encrypt_token(installation.bot_token, key=self._encryption_key)
        upsert_slack_installation(
            team_id=installation.team_id,
            enterprise_id=installation.enterprise_id,
            bot_token_enc=token_enc,
            bot_user_id=installation.bot_user_id,
            bot_scopes=_format_scopes(installation.bot_scopes),
            installed_at=_from_timestamp(installation.installed_at),
            active=True,
        )
        self._logger.info("Saved Slack installation for team_id=%s", installation.team_id)

    def save_bot(self, bot: Bot) -> None:
        if not bot.team_id:
            raise ValueError("bot.team_id is required")
        if not bot.bot_token:
            raise ValueError("bot.bot_token is required")
        if not bot.bot_user_id:
            raise ValueError("bot.bot_user_id is required")

        token_enc = encrypt_token(bot.bot_token, key=self._encryption_key)
        upsert_slack_installation(
            team_id=bot.team_id,
            enterprise_id=bot.enterprise_id,
            bot_token_enc=token_enc,
            bot_user_id=bot.bot_user_id,
            bot_scopes=_format_scopes(bot.bot_scopes),
            installed_at=_from_timestamp(bot.installed_at),
            active=True,
        )
        self._logger.info("Saved Slack bot installation for team_id=%s", bot.team_id)

    def find_installation(
        self,
        *,
        enterprise_id: Optional[str],
        team_id: Optional[str],
        user_id: Optional[str] = None,
        is_enterprise_install: Optional[bool] = False,
    ) -> Optional[Installation]:
        if not team_id:
            return None
        row = get_slack_installation(team_id=team_id, active_only=True)
        if row is None:
            return None
        bot_token = decrypt_token(row.bot_token_enc, key=self._encryption_key)
        return Installation(
            enterprise_id=row.enterprise_id,
            team_id=row.team_id,
            user_id=user_id or row.bot_user_id,
            bot_token=bot_token,
            bot_user_id=row.bot_user_id,
            bot_scopes=_parse_scopes(row.bot_scopes),
            installed_at=_to_timestamp(row.installed_at),
        )

    def find_bot(
        self,
        *,
        enterprise_id: Optional[str],
        team_id: Optional[str],
        is_enterprise_install: Optional[bool] = False,
    ) -> Optional[Bot]:
        if not team_id:
            return None
        row = get_slack_installation(team_id=team_id, active_only=True)
        if row is None:
            return None
        bot_token = decrypt_token(row.bot_token_enc, key=self._encryption_key)
        return Bot(
            enterprise_id=row.enterprise_id,
            team_id=row.team_id,
            bot_token=bot_token,
            bot_id=row.bot_user_id,
            bot_user_id=row.bot_user_id,
            bot_scopes=_parse_scopes(row.bot_scopes),
            installed_at=_to_timestamp(row.installed_at),
        )

    def delete_installation(
        self,
        *,
        enterprise_id: Optional[str],
        team_id: Optional[str],
        user_id: Optional[str] = None,
    ) -> None:
        if not team_id:
            return
        if deactivate_slack_installation(team_id=team_id):
            self._logger.info("Deactivated Slack installation for team_id=%s", team_id)

    def delete_bot(
        self,
        *,
        enterprise_id: Optional[str],
        team_id: Optional[str],
    ) -> None:
        if not team_id:
            return
        if deactivate_slack_installation(team_id=team_id):
            self._logger.info(
                "Deactivated Slack bot installation for team_id=%s", team_id
            )


class PostgresOAuthStateStore(OAuthStateStore):
    """Stores single-use, expiring Slack OAuth state tokens in Postgres."""

    def __init__(
        self,
        expiration_seconds: int = 600,
        logger: Optional[logging.Logger] = None,
    ):
        self.expiration_seconds = expiration_seconds
        self._logger = logger or logging.getLogger(__name__)

    @property
    def logger(self) -> logging.Logger:
        return self._logger

    def issue(self, *args, **kwargs) -> str:
        now = datetime.datetime.now(datetime.UTC)
        state = str(uuid.uuid4())
        expires_at = now + datetime.timedelta(seconds=self.expiration_seconds)
        create_oauth_state(state=state, expires_at=expires_at, created_at=now)
        return state

    def consume(self, state: str) -> bool:
        if not state:
            return False
        now = datetime.datetime.now(datetime.UTC)
        return consume_oauth_state(state=state, now=now)

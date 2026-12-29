"""Slack multi-workspace OAuth installation and state tables."""

import datetime
from typing import Optional

from sqlalchemy import Column, DateTime
from sqlmodel import Field

from friendly_computing_machine.src.friendly_computing_machine.models.base import Base


def _utc_now() -> datetime.datetime:
    return datetime.datetime.now(datetime.UTC)


class SlackInstallation(Base, table=True):
    __tablename__ = "slackinstallation"

    id: Optional[int] = Field(default=None, nullable=False, primary_key=True)
    team_id: str = Field(nullable=False, unique=True, index=True)
    enterprise_id: Optional[str] = Field(default=None, nullable=True, index=True)
    # Fernet-encrypted bot token; never store or log plaintext tokens.
    bot_token_enc: str = Field(nullable=False)
    bot_user_id: str = Field(nullable=False)
    # Comma-separated OAuth scopes granted to the bot.
    bot_scopes: str = Field(default="", nullable=False)
    installed_at: datetime.datetime = Field(
        default_factory=_utc_now,
        sa_column=Column(DateTime(timezone=True), nullable=False),
    )
    active: bool = Field(default=True, nullable=False, index=True)


class SlackOAuthState(Base, table=True):
    __tablename__ = "slackoauthstate"

    id: Optional[int] = Field(default=None, nullable=False, primary_key=True)
    state: str = Field(nullable=False, unique=True, index=True)
    created_at: datetime.datetime = Field(
        default_factory=_utc_now,
        sa_column=Column(DateTime(timezone=True), nullable=False),
    )
    expires_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False, index=True),
    )

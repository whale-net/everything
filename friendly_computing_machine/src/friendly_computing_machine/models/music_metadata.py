"""Normalized track metadata keyed by canonical song identity (M11 MP1)."""

import datetime

from sqlalchemy import Column, DateTime, Text, func
from sqlmodel import Field

from friendly_computing_machine.src.friendly_computing_machine.models.base import Base


class MusicTrackMetadata(Base, table=True):
    """Cached metadata fetched from free/no-key sources for a shared song URL."""

    id: int = Field(default=None, nullable=False, primary_key=True)
    song_identity: str = Field(unique=True, index=True)
    platform: str = Field(index=True)
    provider_track_id: str | None = Field(default=None, nullable=True, index=True)
    title: str | None = Field(default=None, nullable=True)
    artist: str | None = Field(default=None, nullable=True)
    album: str | None = Field(default=None, nullable=True)
    canonical_url: str = Field()
    thumbnail_url: str | None = Field(default=None, nullable=True)
    source_provider: str | None = Field(default=None, nullable=True)
    fetch_status: str = Field(default="pending", index=True)
    fetch_error: str | None = Field(
        default=None, sa_column=Column(Text, nullable=True)
    )
    fetched_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    created_at: datetime.datetime = Field(
        default_factory=lambda: datetime.datetime.now(datetime.timezone.utc),
        sa_column=Column(
            DateTime(timezone=True),
            server_default=func.current_timestamp(),
            nullable=False,
        ),
    )
    updated_at: datetime.datetime = Field(
        default_factory=lambda: datetime.datetime.now(datetime.timezone.utc),
        sa_column=Column(
            DateTime(timezone=True),
            server_default=func.current_timestamp(),
            nullable=False,
        ),
    )

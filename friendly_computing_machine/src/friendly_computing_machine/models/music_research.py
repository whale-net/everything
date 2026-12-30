"""Structured topic/theme/context index for researched tracks (M11 MP2).

Stores only normalized research metadata and a pointer to the whagent_net
session ID. Raw multi-turn transcripts remain exclusively in whagent_net (LB2).
"""

import datetime

from sqlalchemy import Column, DateTime, JSON, Text, func
from sqlmodel import Field

from friendly_computing_machine.src.friendly_computing_machine.models.base import Base


class MusicTrackResearch(Base, table=True):
    """Per-track research entry indexing topics, themes, and cross-track links."""

    id: int = Field(default=None, nullable=False, primary_key=True)
    song_identity: str = Field(unique=True, index=True)
    whagent_session_id: str | None = Field(default=None, nullable=True, index=True)
    topics: list[str] = Field(
        default_factory=list, sa_column=Column(JSON, nullable=False, server_default="[]")
    )
    themes: list[str] = Field(
        default_factory=list, sa_column=Column(JSON, nullable=False, server_default="[]")
    )
    genres: list[str] = Field(
        default_factory=list, sa_column=Column(JSON, nullable=False, server_default="[]")
    )
    connections: list[str] = Field(
        default_factory=list, sa_column=Column(JSON, nullable=False, server_default="[]")
    )
    research_blurb: str | None = Field(
        default=None, sa_column=Column(Text, nullable=True)
    )
    status: str = Field(default="pending", index=True)
    error: str | None = Field(default=None, sa_column=Column(Text, nullable=True))
    researched_at: datetime.datetime | None = Field(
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

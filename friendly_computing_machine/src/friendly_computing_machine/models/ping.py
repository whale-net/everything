"""Ping groups: named sets of Slack users that a queue can tag.

Groups are identified by surrogate `id`. A name is unique only among live
(not soft-deleted) groups, and deletes stamp `deleted_at` rather than removing the row.
"""

import datetime

from sqlalchemy import Column, DateTime, Index, func, text
from sqlmodel import Field

from friendly_computing_machine.src.friendly_computing_machine.models.base import Base


class PingGroupBase(Base):
    name: str = Field(max_length=80)
    slack_team_id: str = Field(index=True)
    created_by_slack_user_id: str


class PingGroup(PingGroupBase, table=True):
    __tablename__ = "ping_group"
    __table_args__ = (
        Index(
            "uq_ping_group_live_name",
            func.lower(text("name")),
            unique=True,
            postgresql_where=text("deleted_at IS NULL"),
            sqlite_where=text("deleted_at IS NULL"),
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    created_at: datetime.datetime = Field(
        sa_column=Column(
            DateTime(timezone=True),
            nullable=False,
            server_default=func.current_timestamp(),
        ),
    )
    deleted_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    deleted_by_slack_user_id: str | None = Field(default=None, nullable=True)


class PingGroupCreate(PingGroupBase):
    pass

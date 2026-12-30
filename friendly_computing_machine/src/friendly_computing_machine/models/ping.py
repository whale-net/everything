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
            "slack_team_id",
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


class PingQueue(Base, table=True):
    """A time-boxed queue posted to a channel; `close_at` is set when it opens."""

    __tablename__ = "ping_queue"

    id: int = Field(default=None, nullable=False, primary_key=True)
    slack_team_id: str = Field(index=True)
    slack_channel_id: str = Field(index=True)
    # set once the queue message has been posted
    slack_message_ts: str | None = Field(default=None, nullable=True)
    # optional title from the tag menu
    title: str | None = Field(default=None, nullable=True)
    creator_slack_user_id: str = Field(index=True)
    opened_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )
    close_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )
    closed_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    # 'creator', 'expired', or 'full' once closed
    close_reason: str | None = Field(default=None, nullable=True)
    # optional +N player cap; creator excluded
    capacity: int | None = Field(default=None, nullable=True)
    repinged_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    repinged_by_slack_user_id: str | None = Field(default=None, nullable=True)


class PingQueueSignup(Base, table=True):
    """One timestamped signup row per joined member; never deleted."""

    __tablename__ = "ping_queue_signup"
    __table_args__ = (
        Index(
            "uq_ping_queue_signup_active",
            "queue_id",
            "slack_team_id",
            "slack_user_id",
            unique=True,
            postgresql_where=text("withdrawn_at IS NULL"),
            sqlite_where=text("withdrawn_at IS NULL"),
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    slack_team_id: str = Field(index=True)
    slack_user_id: str = Field(index=True)
    signed_up_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )
    # stamps a withdrawal; M9 has no withdraw path
    withdrawn_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    # optional delayed-join ETA and rationale from "Join with option"
    eta_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    eta_note: str | None = Field(default=None, nullable=True)
    eta_pinged_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )

class PingQueueDecline(Base, table=True):
    """Non-blocking 'Can't make it' response recorded while a queue is open."""

    __tablename__ = "ping_queue_decline"
    __table_args__ = (
        Index(
            "uq_ping_queue_decline_queue_user",
            "queue_id",
            "slack_team_id",
            "slack_user_id",
            unique=True,
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    slack_team_id: str = Field(index=True)
    slack_user_id: str = Field(index=True)
    created_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )


class PingQueueLateInterest(Base, table=True):
    """Non-blocking late-reply interest recorded after a queue closes."""

    __tablename__ = "ping_queue_late_interest"
    __table_args__ = (
        Index(
            "uq_ping_queue_late_interest_queue_user",
            "queue_id",
            "slack_team_id",
            "slack_user_id",
            unique=True,
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    slack_team_id: str = Field(index=True)
    slack_user_id: str = Field(index=True)
    created_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )


class PingQueueTag(Base, table=True):
    """A ping group tagged on a queue, referenced by surrogate id."""

    __tablename__ = "ping_queue_tag"
    __table_args__ = (
        Index(
            "uq_ping_queue_tag_queue_group",
            "queue_id",
            "ping_group_id",
            unique=True,
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    ping_group_id: int = Field(foreign_key="ping_group.id", index=True)
    tagged_by_slack_user_id: str
    tagged_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )


class PingQueueMention(Base, table=True):
    """A tagged-group member recorded at publish; reached means in channel."""

    __tablename__ = "ping_queue_mention"
    __table_args__ = (
        Index(
            "uq_ping_queue_mention_queue_member",
            "queue_id",
            "slack_team_id",
            "slack_user_id",
            unique=True,
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    ping_group_id: int = Field(foreign_key="ping_group.id", index=True)
    slack_team_id: str = Field(index=True)
    slack_user_id: str = Field(index=True)
    reached: bool = Field(default=False)
    created_at: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )


class PingGroupMemberBase(Base):
    ping_group_id: int = Field(foreign_key="ping_group.id", index=True)
    slack_team_id: str = Field(index=True)
    slack_user_id: str
    added_by_slack_user_id: str


class PingGroupMember(PingGroupMemberBase, table=True):
    __tablename__ = "ping_group_member"
    __table_args__ = (
        Index(
            "uq_ping_group_member_live",
            "ping_group_id",
            "slack_team_id",
            "slack_user_id",
            unique=True,
            postgresql_where=text("removed_at IS NULL"),
            sqlite_where=text("removed_at IS NULL"),
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    added_at: datetime.datetime = Field(
        sa_column=Column(
            DateTime(timezone=True),
            nullable=False,
            server_default=func.current_timestamp(),
        ),
    )
    removed_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    removed_by_slack_user_id: str | None = Field(default=None, nullable=True)

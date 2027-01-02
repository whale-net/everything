"""Ping groups: named sets of Slack users that a queue can tag.

Groups are identified by surrogate `id`. A name is unique only among live
(not soft-deleted) groups, and deletes stamp `deleted_at` rather than removing the row.
"""

import datetime
from enum import Enum

from sqlalchemy import (
    JSON,
    Boolean,
    Column,
    DateTime,
    Index,
    Integer,
    UniqueConstraint,
    false,
    func,
    text,
)
from sqlalchemy.dialects import postgresql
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
    # bumped in the same transaction as every record change; decides message freshness
    redraw_version: int = Field(
        default=0,
        sa_column=Column(Integer, nullable=False, server_default=text("0")),
    )
    # None means the row predates the release and is skipped by automatic redraws
    redraw_requested_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )


class PingQueueMessageEditOutcome(str, Enum):
    RUNNING = "running"
    ACCEPTED = "accepted"
    REFUSED = "refused"
    UNKNOWN = "unknown"


class PingQueueMessageEdit(Base, table=True):
    """One attempt to edit a queue message; at most one running per queue."""

    __tablename__ = "ping_queue_message_edit"
    __table_args__ = (
        Index(
            "uq_ping_queue_message_edit_running",
            "queue_id",
            unique=True,
            postgresql_where=text("outcome = 'running'"),
            sqlite_where=text("outcome = 'running'"),
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    started_at: datetime.datetime = Field(
        sa_column=Column(
            DateTime(timezone=True),
            nullable=False,
            server_default=func.current_timestamp(),
        )
    )
    finished_at: datetime.datetime | None = Field(
        default=None, sa_column=Column(DateTime(timezone=True), nullable=True)
    )
    # PingQueueMessageEditOutcome value
    outcome: str = Field(
        default=PingQueueMessageEditOutcome.RUNNING.value, nullable=False
    )
    # queue redraw_version the message was drawn from; None until the edit finishes
    drawn_version: int | None = Field(default=None, nullable=True)


class SlackEditWait(Base, table=True):
    """Per-workspace wait from a Slack Retry-After; never shortened."""

    __tablename__ = "slack_edit_wait"

    slack_team_id: str = Field(primary_key=True, nullable=False)
    wait_until: datetime.datetime = Field(
        sa_column=Column(DateTime(timezone=True), nullable=False)
    )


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
    # agent notes show as plain text; a Slack-form answer clears it
    eta_note_plain: bool = Field(
        default=False,
        sa_column=Column(Boolean, nullable=False, server_default=false()),
    )


class QueueToolCall(Base, table=True):
    """One committed answer tool call per (tool, person, idempotency key)."""

    __tablename__ = "queue_tool_call"
    __table_args__ = (
        UniqueConstraint(
            "tool",
            "keycloak_iss",
            "keycloak_sub",
            "idempotency_key",
            name="uq_queue_tool_call_key",
        ),
    )

    id: int = Field(default=None, nullable=False, primary_key=True)
    tool: str
    keycloak_iss: str
    keycloak_sub: str
    idempotency_key: str
    inputs_hash: str
    queue_id: int = Field(foreign_key="ping_queue.id", index=True)
    result: dict = Field(
        sa_column=Column(
            JSON().with_variant(postgresql.JSONB(), "postgresql"), nullable=False
        )
    )
    created_at: datetime.datetime = Field(
        sa_column=Column(
            DateTime(timezone=True),
            nullable=False,
            server_default=func.current_timestamp(),
        ),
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

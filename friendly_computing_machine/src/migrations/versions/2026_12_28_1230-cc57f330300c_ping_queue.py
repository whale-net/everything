"""ping_queue

Revision ID: cc57f330300c
Revises: 6f08fbd4bbfe
Create Date: 2026-12-28 12:30:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
import sqlmodel
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "cc57f330300c"
down_revision: Union[str, None] = "c3787134329e"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "ping_queue",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("slack_team_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column(
            "slack_channel_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False
        ),
        sa.Column("slack_message_ts", sqlmodel.sql.sqltypes.AutoString(), nullable=True),
        sa.Column("title", sqlmodel.sql.sqltypes.AutoString(), nullable=True),
        sa.Column(
            "creator_slack_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False
        ),
        sa.Column("opened_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("close_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("closed_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column("close_reason", sqlmodel.sql.sqltypes.AutoString(), nullable=True),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_creator_slack_user_id"),
        "ping_queue",
        ["creator_slack_user_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_slack_channel_id"),
        "ping_queue",
        ["slack_channel_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_slack_team_id"),
        "ping_queue",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_table(
        "ping_queue_signup",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("queue_id", sa.Integer(), nullable=False),
        sa.Column("slack_team_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("slack_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("signed_up_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("withdrawn_at", sa.DateTime(timezone=True), nullable=True),
        sa.ForeignKeyConstraint(["queue_id"], ["fcm.ping_queue.id"]),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        "uq_ping_queue_signup_active",
        "ping_queue_signup",
        ["queue_id", "slack_team_id", "slack_user_id"],
        unique=True,
        schema="fcm",
        postgresql_where=sa.text("withdrawn_at IS NULL"),
        sqlite_where=sa.text("withdrawn_at IS NULL"),
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_signup_queue_id"),
        "ping_queue_signup",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_signup_slack_team_id"),
        "ping_queue_signup",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_signup_slack_user_id"),
        "ping_queue_signup",
        ["slack_user_id"],
        unique=False,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        op.f("ix_fcm_ping_queue_signup_slack_user_id"),
        table_name="ping_queue_signup",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_signup_slack_team_id"),
        table_name="ping_queue_signup",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_signup_queue_id"),
        table_name="ping_queue_signup",
        schema="fcm",
    )
    op.drop_index(
        "uq_ping_queue_signup_active", table_name="ping_queue_signup", schema="fcm"
    )
    op.drop_table("ping_queue_signup", schema="fcm")
    op.drop_index(
        op.f("ix_fcm_ping_queue_slack_team_id"), table_name="ping_queue", schema="fcm"
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_slack_channel_id"), table_name="ping_queue", schema="fcm"
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_creator_slack_user_id"),
        table_name="ping_queue",
        schema="fcm",
    )
    op.drop_table("ping_queue", schema="fcm")

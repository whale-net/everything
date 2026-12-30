"""add ping_queue_decline table

Revision ID: c3d4e5f6a7b8
Revises: b2c3d4e5f6a7
Create Date: 2026-12-29 23:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "c3d4e5f6a7b8"
down_revision: Union[str, None] = "b2c3d4e5f6a7"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "ping_queue_decline",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("queue_id", sa.Integer(), nullable=False),
        sa.Column("slack_team_id", sa.String(), nullable=False),
        sa.Column("slack_user_id", sa.String(), nullable=False),
        sa.Column("created_at", sa.DateTime(timezone=True), nullable=False),
        sa.ForeignKeyConstraint(["queue_id"], ["fcm.ping_queue.id"]),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        "ix_ping_queue_decline_queue_id",
        "ping_queue_decline",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_ping_queue_decline_slack_team_id",
        "ping_queue_decline",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_ping_queue_decline_slack_user_id",
        "ping_queue_decline",
        ["slack_user_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "uq_ping_queue_decline_queue_user",
        "ping_queue_decline",
        ["queue_id", "slack_team_id", "slack_user_id"],
        unique=True,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        "uq_ping_queue_decline_queue_user",
        table_name="ping_queue_decline",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_decline_slack_user_id",
        table_name="ping_queue_decline",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_decline_slack_team_id",
        table_name="ping_queue_decline",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_decline_queue_id",
        table_name="ping_queue_decline",
        schema="fcm",
    )
    op.drop_table("ping_queue_decline", schema="fcm")

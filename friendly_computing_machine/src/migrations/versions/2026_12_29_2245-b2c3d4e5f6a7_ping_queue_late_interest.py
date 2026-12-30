"""add ping_queue_late_interest table

Revision ID: b2c3d4e5f6a7
Revises: a1b2c3d4e5f6
Create Date: 2026-12-29 22:45:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "b2c3d4e5f6a7"
down_revision: Union[str, None] = "a1b2c3d4e5f6"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "ping_queue_late_interest",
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
        "ix_ping_queue_late_interest_queue_id",
        "ping_queue_late_interest",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_ping_queue_late_interest_slack_team_id",
        "ping_queue_late_interest",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_ping_queue_late_interest_slack_user_id",
        "ping_queue_late_interest",
        ["slack_user_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "uq_ping_queue_late_interest_queue_user",
        "ping_queue_late_interest",
        ["queue_id", "slack_team_id", "slack_user_id"],
        unique=True,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        "uq_ping_queue_late_interest_queue_user",
        table_name="ping_queue_late_interest",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_late_interest_slack_user_id",
        table_name="ping_queue_late_interest",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_late_interest_slack_team_id",
        table_name="ping_queue_late_interest",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_late_interest_queue_id",
        table_name="ping_queue_late_interest",
        schema="fcm",
    )
    op.drop_table("ping_queue_late_interest", schema="fcm")

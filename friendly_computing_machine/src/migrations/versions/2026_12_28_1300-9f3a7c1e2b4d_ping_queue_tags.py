"""ping_queue_tags

Revision ID: 9f3a7c1e2b4d
Revises: cc57f330300c
Create Date: 2026-12-28 13:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
import sqlmodel
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "9f3a7c1e2b4d"
down_revision: Union[str, None] = "cc57f330300c"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "ping_queue_tag",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("queue_id", sa.Integer(), nullable=False),
        sa.Column("ping_group_id", sa.Integer(), nullable=False),
        sa.Column(
            "tagged_by_slack_user_id",
            sqlmodel.sql.sqltypes.AutoString(),
            nullable=False,
        ),
        sa.Column("tagged_at", sa.DateTime(timezone=True), nullable=False),
        sa.ForeignKeyConstraint(["ping_group_id"], ["fcm.ping_group.id"]),
        sa.ForeignKeyConstraint(["queue_id"], ["fcm.ping_queue.id"]),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        "uq_ping_queue_tag_queue_group",
        "ping_queue_tag",
        ["queue_id", "ping_group_id"],
        unique=True,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_tag_ping_group_id"),
        "ping_queue_tag",
        ["ping_group_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_tag_queue_id"),
        "ping_queue_tag",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )
    op.create_table(
        "ping_queue_mention",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("queue_id", sa.Integer(), nullable=False),
        sa.Column("ping_group_id", sa.Integer(), nullable=False),
        sa.Column("slack_team_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("slack_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("reached", sa.Boolean(), nullable=False),
        sa.Column("created_at", sa.DateTime(timezone=True), nullable=False),
        sa.ForeignKeyConstraint(["ping_group_id"], ["fcm.ping_group.id"]),
        sa.ForeignKeyConstraint(["queue_id"], ["fcm.ping_queue.id"]),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        "uq_ping_queue_mention_queue_member",
        "ping_queue_mention",
        ["queue_id", "slack_team_id", "slack_user_id"],
        unique=True,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_mention_ping_group_id"),
        "ping_queue_mention",
        ["ping_group_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_mention_queue_id"),
        "ping_queue_mention",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_mention_slack_team_id"),
        "ping_queue_mention",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_queue_mention_slack_user_id"),
        "ping_queue_mention",
        ["slack_user_id"],
        unique=False,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        op.f("ix_fcm_ping_queue_mention_slack_user_id"),
        table_name="ping_queue_mention",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_mention_slack_team_id"),
        table_name="ping_queue_mention",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_mention_queue_id"),
        table_name="ping_queue_mention",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_mention_ping_group_id"),
        table_name="ping_queue_mention",
        schema="fcm",
    )
    op.drop_index(
        "uq_ping_queue_mention_queue_member",
        table_name="ping_queue_mention",
        schema="fcm",
    )
    op.drop_table("ping_queue_mention", schema="fcm")
    op.drop_index(
        op.f("ix_fcm_ping_queue_tag_queue_id"),
        table_name="ping_queue_tag",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_queue_tag_ping_group_id"),
        table_name="ping_queue_tag",
        schema="fcm",
    )
    op.drop_index(
        "uq_ping_queue_tag_queue_group",
        table_name="ping_queue_tag",
        schema="fcm",
    )
    op.drop_table("ping_queue_tag", schema="fcm")

"""ping_group_member

Revision ID: c3787134329e
Revises: 6f08fbd4bbfe
Create Date: 2026-12-28 12:10:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
import sqlmodel
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "c3787134329e"
down_revision: Union[str, None] = "6f08fbd4bbfe"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "ping_group_member",
        sa.Column(
            "ping_group_id", sa.Integer(), nullable=False
        ),
        sa.Column("slack_team_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("slack_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column(
            "added_by_slack_user_id",
            sqlmodel.sql.sqltypes.AutoString(),
            nullable=False,
        ),
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column(
            "added_at",
            sa.DateTime(timezone=True),
            server_default=sa.text("CURRENT_TIMESTAMP"),
            nullable=False,
        ),
        sa.Column("removed_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "removed_by_slack_user_id",
            sqlmodel.sql.sqltypes.AutoString(),
            nullable=True,
        ),
        sa.ForeignKeyConstraint(["ping_group_id"], ["fcm.ping_group.id"]),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_group_member_ping_group_id"),
        "ping_group_member",
        ["ping_group_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_group_member_slack_team_id"),
        "ping_group_member",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "uq_ping_group_member_live",
        "ping_group_member",
        ["ping_group_id", "slack_team_id", "slack_user_id"],
        unique=True,
        schema="fcm",
        postgresql_where=sa.text("removed_at IS NULL"),
        sqlite_where=sa.text("removed_at IS NULL"),
    )


def downgrade() -> None:
    op.drop_index("uq_ping_group_member_live", table_name="ping_group_member", schema="fcm")
    op.drop_index(
        op.f("ix_fcm_ping_group_member_slack_team_id"),
        table_name="ping_group_member",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_ping_group_member_ping_group_id"),
        table_name="ping_group_member",
        schema="fcm",
    )
    op.drop_table("ping_group_member", schema="fcm")

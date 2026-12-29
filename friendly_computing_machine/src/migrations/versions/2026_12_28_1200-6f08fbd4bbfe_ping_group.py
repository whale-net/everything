"""ping_group

Revision ID: 6f08fbd4bbfe
Revises: 9b2d5f7e1c48
Create Date: 2026-12-28 12:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
import sqlmodel
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "6f08fbd4bbfe"
down_revision: Union[str, None] = "9b2d5f7e1c48"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "ping_group",
        sa.Column("name", sqlmodel.sql.sqltypes.AutoString(length=80), nullable=False),
        sa.Column("slack_team_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column(
            "created_by_slack_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False
        ),
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column(
            "created_at",
            sa.DateTime(timezone=True),
            server_default=sa.text("CURRENT_TIMESTAMP"),
            nullable=False,
        ),
        sa.Column("deleted_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "deleted_by_slack_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=True
        ),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_ping_group_slack_team_id"),
        "ping_group",
        ["slack_team_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "uq_ping_group_live_name",
        "ping_group",
        [sa.text("lower(name)")],
        unique=True,
        schema="fcm",
        postgresql_where=sa.text("deleted_at IS NULL"),
        sqlite_where=sa.text("deleted_at IS NULL"),
    )


def downgrade() -> None:
    op.drop_index("uq_ping_group_live_name", table_name="ping_group", schema="fcm")
    op.drop_index(
        op.f("ix_fcm_ping_group_slack_team_id"), table_name="ping_group", schema="fcm"
    )
    op.drop_table("ping_group", schema="fcm")

"""slack_installation

Revision ID: c4e8f1a2b3d5
Revises: 9f3a7c1e2b4d
Create Date: 2026-12-29 12:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
import sqlmodel
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "c4e8f1a2b3d5"
down_revision: Union[str, None] = "9f3a7c1e2b4d"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "slackinstallation",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("team_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("enterprise_id", sqlmodel.sql.sqltypes.AutoString(), nullable=True),
        sa.Column("bot_token_enc", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("bot_user_id", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("bot_scopes", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("installed_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("active", sa.Boolean(), nullable=False),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackinstallation_team_id"),
        "slackinstallation",
        ["team_id"],
        unique=True,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackinstallation_enterprise_id"),
        "slackinstallation",
        ["enterprise_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackinstallation_active"),
        "slackinstallation",
        ["active"],
        unique=False,
        schema="fcm",
    )

    op.create_table(
        "slackoauthstate",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("state", sqlmodel.sql.sqltypes.AutoString(), nullable=False),
        sa.Column("created_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("expires_at", sa.DateTime(timezone=True), nullable=False),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackoauthstate_state"),
        "slackoauthstate",
        ["state"],
        unique=True,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackoauthstate_expires_at"),
        "slackoauthstate",
        ["expires_at"],
        unique=False,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        op.f("ix_fcm_slackoauthstate_expires_at"),
        table_name="slackoauthstate",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_slackoauthstate_state"),
        table_name="slackoauthstate",
        schema="fcm",
    )
    op.drop_table("slackoauthstate", schema="fcm")

    op.drop_index(
        op.f("ix_fcm_slackinstallation_active"),
        table_name="slackinstallation",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_slackinstallation_enterprise_id"),
        table_name="slackinstallation",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_slackinstallation_team_id"),
        table_name="slackinstallation",
        schema="fcm",
    )
    op.drop_table("slackinstallation", schema="fcm")

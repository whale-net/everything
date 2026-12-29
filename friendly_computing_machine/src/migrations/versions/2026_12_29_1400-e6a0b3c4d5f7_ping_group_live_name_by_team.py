"""scope ping_group live name index by slack_team_id

Revision ID: e6a0b3c4d5f7
Revises: d5f9a2b3c4e6
Create Date: 2026-12-29 14:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "e6a0b3c4d5f7"
down_revision: Union[str, None] = "d5f9a2b3c4e6"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.drop_index("uq_ping_group_live_name", table_name="ping_group", schema="fcm")
    op.create_index(
        "uq_ping_group_live_name",
        "ping_group",
        ["slack_team_id", sa.text("lower(name)")],
        unique=True,
        schema="fcm",
        postgresql_where=sa.text("deleted_at IS NULL"),
        sqlite_where=sa.text("deleted_at IS NULL"),
    )


def downgrade() -> None:
    op.drop_index("uq_ping_group_live_name", table_name="ping_group", schema="fcm")
    op.create_index(
        "uq_ping_group_live_name",
        "ping_group",
        [sa.text("lower(name)")],
        unique=True,
        schema="fcm",
        postgresql_where=sa.text("deleted_at IS NULL"),
        sqlite_where=sa.text("deleted_at IS NULL"),
    )

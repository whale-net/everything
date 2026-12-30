"""add capacity and reping columns to ping_queue

Revision ID: f7b1c4d8e2a9
Revises: e6a0b3c4d5f7
Create Date: 2026-12-29 15:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "f7b1c4d8e2a9"
down_revision: Union[str, None] = "e6a0b3c4d5f7"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.add_column(
        "ping_queue",
        sa.Column("capacity", sa.Integer(), nullable=True),
        schema="fcm",
    )
    op.add_column(
        "ping_queue",
        sa.Column("repinged_at", sa.DateTime(timezone=True), nullable=True),
        schema="fcm",
    )
    op.add_column(
        "ping_queue",
        sa.Column("repinged_by_slack_user_id", sa.String(), nullable=True),
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_column("ping_queue", "repinged_by_slack_user_id", schema="fcm")
    op.drop_column("ping_queue", "repinged_at", schema="fcm")
    op.drop_column("ping_queue", "capacity", schema="fcm")

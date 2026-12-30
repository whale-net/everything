"""add eta columns to ping_queue_signup

Revision ID: a1b2c3d4e5f6
Revises: f7b1c4d8e2a9
Create Date: 2026-12-29 22:30:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "a1b2c3d4e5f6"
down_revision: Union[str, None] = "f7b1c4d8e2a9"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.add_column(
        "ping_queue_signup",
        sa.Column("eta_at", sa.DateTime(timezone=True), nullable=True),
        schema="fcm",
    )
    op.add_column(
        "ping_queue_signup",
        sa.Column("eta_note", sa.String(), nullable=True),
        schema="fcm",
    )
    op.add_column(
        "ping_queue_signup",
        sa.Column("eta_pinged_at", sa.DateTime(timezone=True), nullable=True),
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_column("ping_queue_signup", "eta_pinged_at", schema="fcm")
    op.drop_column("ping_queue_signup", "eta_note", schema="fcm")
    op.drop_column("ping_queue_signup", "eta_at", schema="fcm")

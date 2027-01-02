"""queue answer tool call key and plain-note flag

Revision ID: e2f4a6b8c0d1
Revises: d9e1f3a5c7b2
Create Date: 2027-01-02 14:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects import postgresql

# revision identifiers, used by Alembic.
revision: str = "e2f4a6b8c0d1"
down_revision: Union[str, None] = "d9e1f3a5c7b2"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.add_column(
        "ping_queue_signup",
        sa.Column(
            "eta_note_plain",
            sa.Boolean(),
            nullable=False,
            server_default=sa.false(),
        ),
        schema="fcm",
    )
    op.create_table(
        "queue_tool_call",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("tool", sa.String(), nullable=False),
        sa.Column("keycloak_iss", sa.String(), nullable=False),
        sa.Column("keycloak_sub", sa.String(), nullable=False),
        sa.Column("idempotency_key", sa.String(), nullable=False),
        sa.Column("inputs_hash", sa.String(), nullable=False),
        sa.Column("queue_id", sa.Integer(), nullable=False),
        sa.Column(
            "result",
            sa.JSON().with_variant(postgresql.JSONB(), "postgresql"),
            nullable=False,
        ),
        sa.Column(
            "created_at",
            sa.DateTime(timezone=True),
            server_default=sa.func.current_timestamp(),
            nullable=False,
        ),
        sa.ForeignKeyConstraint(["queue_id"], ["fcm.ping_queue.id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint(
            "tool",
            "keycloak_iss",
            "keycloak_sub",
            "idempotency_key",
            name="uq_queue_tool_call_key",
        ),
        schema="fcm",
    )
    op.create_index(
        "ix_queue_tool_call_queue_id",
        "queue_tool_call",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        "ix_queue_tool_call_queue_id",
        table_name="queue_tool_call",
        schema="fcm",
    )
    op.drop_table("queue_tool_call", schema="fcm")
    op.drop_column("ping_queue_signup", "eta_note_plain", schema="fcm")

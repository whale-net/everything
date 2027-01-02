"""ordered, rate-aware ping queue message edits

Revision ID: d9e1f3a5c7b2
Revises: e7b2d4f6a8c1
Create Date: 2027-01-02 13:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "d9e1f3a5c7b2"
down_revision: Union[str, None] = "e7b2d4f6a8c1"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.add_column(
        "ping_queue",
        sa.Column(
            "redraw_version",
            sa.Integer(),
            nullable=False,
            server_default=sa.text("0"),
        ),
        schema="fcm",
    )
    op.add_column(
        "ping_queue",
        sa.Column("redraw_requested_at", sa.DateTime(timezone=True), nullable=True),
        schema="fcm",
    )

    op.create_table(
        "ping_queue_message_edit",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("queue_id", sa.Integer(), nullable=False),
        sa.Column(
            "started_at",
            sa.DateTime(timezone=True),
            server_default=sa.func.current_timestamp(),
            nullable=False,
        ),
        sa.Column("finished_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "outcome",
            sa.String(),
            nullable=False,
            server_default="running",
        ),
        sa.Column("drawn_version", sa.Integer(), nullable=True),
        sa.ForeignKeyConstraint(["queue_id"], ["fcm.ping_queue.id"]),
        sa.PrimaryKeyConstraint("id"),
        schema="fcm",
    )
    op.create_index(
        "ix_ping_queue_message_edit_queue_id",
        "ping_queue_message_edit",
        ["queue_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "uq_ping_queue_message_edit_running",
        "ping_queue_message_edit",
        ["queue_id"],
        unique=True,
        schema="fcm",
        postgresql_where=sa.text("outcome = 'running'"),
        sqlite_where=sa.text("outcome = 'running'"),
    )

    op.create_table(
        "slack_edit_wait",
        sa.Column("slack_team_id", sa.String(), nullable=False),
        sa.Column("wait_until", sa.DateTime(timezone=True), nullable=False),
        sa.PrimaryKeyConstraint("slack_team_id"),
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_table("slack_edit_wait", schema="fcm")
    op.drop_index(
        "uq_ping_queue_message_edit_running",
        table_name="ping_queue_message_edit",
        schema="fcm",
    )
    op.drop_index(
        "ix_ping_queue_message_edit_queue_id",
        table_name="ping_queue_message_edit",
        schema="fcm",
    )
    op.drop_table("ping_queue_message_edit", schema="fcm")
    op.drop_column("ping_queue", "redraw_requested_at", schema="fcm")
    op.drop_column("ping_queue", "redraw_version", schema="fcm")

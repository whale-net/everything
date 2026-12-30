"""add musictrackmetadata and musictrackresearch tables

Revision ID: d4e5f6a7b8c9
Revises: c3d4e5f6a7b8
Create Date: 2026-12-30 03:20:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "d4e5f6a7b8c9"
down_revision: Union[str, None] = "c3d4e5f6a7b8"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.create_table(
        "musictrackmetadata",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("song_identity", sa.String(), nullable=False),
        sa.Column("platform", sa.String(), nullable=False),
        sa.Column("provider_track_id", sa.String(), nullable=True),
        sa.Column("title", sa.String(), nullable=True),
        sa.Column("artist", sa.String(), nullable=True),
        sa.Column("album", sa.String(), nullable=True),
        sa.Column("canonical_url", sa.String(), nullable=False),
        sa.Column("thumbnail_url", sa.String(), nullable=True),
        sa.Column("source_provider", sa.String(), nullable=True),
        sa.Column("fetch_status", sa.String(), nullable=False, server_default="pending"),
        sa.Column("fetch_error", sa.Text(), nullable=True),
        sa.Column("fetched_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "created_at",
            sa.DateTime(timezone=True),
            server_default=sa.func.current_timestamp(),
            nullable=False,
        ),
        sa.Column(
            "updated_at",
            sa.DateTime(timezone=True),
            server_default=sa.func.current_timestamp(),
            nullable=False,
        ),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("song_identity", name="uq_musictrackmetadata_song_identity"),
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackmetadata_song_identity",
        "musictrackmetadata",
        ["song_identity"],
        unique=True,
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackmetadata_platform",
        "musictrackmetadata",
        ["platform"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackmetadata_provider_track_id",
        "musictrackmetadata",
        ["provider_track_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackmetadata_fetch_status",
        "musictrackmetadata",
        ["fetch_status"],
        unique=False,
        schema="fcm",
    )

    op.create_table(
        "musictrackresearch",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("song_identity", sa.String(), nullable=False),
        sa.Column("whagent_session_id", sa.String(), nullable=True),
        sa.Column("topics", sa.JSON(), nullable=False, server_default="[]"),
        sa.Column("themes", sa.JSON(), nullable=False, server_default="[]"),
        sa.Column("genres", sa.JSON(), nullable=False, server_default="[]"),
        sa.Column("connections", sa.JSON(), nullable=False, server_default="[]"),
        sa.Column("research_blurb", sa.Text(), nullable=True),
        sa.Column("status", sa.String(), nullable=False, server_default="pending"),
        sa.Column("error", sa.Text(), nullable=True),
        sa.Column("researched_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "created_at",
            sa.DateTime(timezone=True),
            server_default=sa.func.current_timestamp(),
            nullable=False,
        ),
        sa.Column(
            "updated_at",
            sa.DateTime(timezone=True),
            server_default=sa.func.current_timestamp(),
            nullable=False,
        ),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("song_identity", name="uq_musictrackresearch_song_identity"),
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackresearch_song_identity",
        "musictrackresearch",
        ["song_identity"],
        unique=True,
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackresearch_whagent_session_id",
        "musictrackresearch",
        ["whagent_session_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        "ix_musictrackresearch_status",
        "musictrackresearch",
        ["status"],
        unique=False,
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_index(
        "ix_musictrackresearch_status",
        table_name="musictrackresearch",
        schema="fcm",
    )
    op.drop_index(
        "ix_musictrackresearch_whagent_session_id",
        table_name="musictrackresearch",
        schema="fcm",
    )
    op.drop_index(
        "ix_musictrackresearch_song_identity",
        table_name="musictrackresearch",
        schema="fcm",
    )
    op.drop_table("musictrackresearch", schema="fcm")

    op.drop_index(
        "ix_musictrackmetadata_fetch_status",
        table_name="musictrackmetadata",
        schema="fcm",
    )
    op.drop_index(
        "ix_musictrackmetadata_provider_track_id",
        table_name="musictrackmetadata",
        schema="fcm",
    )
    op.drop_index(
        "ix_musictrackmetadata_platform",
        table_name="musictrackmetadata",
        schema="fcm",
    )
    op.drop_index(
        "ix_musictrackmetadata_song_identity",
        table_name="musictrackmetadata",
        schema="fcm",
    )
    op.drop_table("musictrackmetadata", schema="fcm")

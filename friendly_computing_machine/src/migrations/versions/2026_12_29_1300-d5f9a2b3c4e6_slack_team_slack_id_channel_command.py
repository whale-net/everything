"""slack_team_slack_id_channel_command

Revision ID: d5f9a2b3c4e6
Revises: c4e8f1a2b3d5
Create Date: 2026-12-29 13:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
import sqlmodel
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "d5f9a2b3c4e6"
down_revision: Union[str, None] = "c4e8f1a2b3d5"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None


def upgrade() -> None:
    op.add_column(
        "slackchannel",
        sa.Column(
            "slack_team_slack_id", sqlmodel.sql.sqltypes.AutoString(), nullable=True
        ),
        schema="fcm",
    )
    op.add_column(
        "slackcommand",
        sa.Column(
            "slack_team_slack_id", sqlmodel.sql.sqltypes.AutoString(), nullable=True
        ),
        schema="fcm",
    )

    # Backfill slackchannel.slack_team_slack_id from latest matching slackmessage,
    # falling back to the single slackteam row on single-workspace deployments.
    op.execute(
        """
        UPDATE fcm.slackchannel AS c
        SET slack_team_slack_id = sub.slack_team_slack_id
        FROM (
            SELECT DISTINCT ON (m.slack_channel_slack_id)
                m.slack_channel_slack_id,
                m.slack_team_slack_id
            FROM fcm.slackmessage AS m
            WHERE m.slack_team_slack_id IS NOT NULL
            ORDER BY m.slack_channel_slack_id, m.ts DESC
        ) AS sub
        WHERE c.slack_team_slack_id IS NULL
          AND c.slack_id = sub.slack_channel_slack_id
        """
    )
    op.execute(
        """
        UPDATE fcm.slackchannel
        SET slack_team_slack_id = (
            SELECT slack_id FROM fcm.slackteam ORDER BY id LIMIT 1
        )
        WHERE slack_team_slack_id IS NULL
          AND (SELECT COUNT(*) FROM fcm.slackteam) = 1
        """
    )

    # Backfill slackcommand.slack_team_slack_id from slackchannel, slackuser,
    # slackmessage, then the single slackteam row if only one exists.
    op.execute(
        """
        UPDATE fcm.slackcommand AS cmd
        SET slack_team_slack_id = c.slack_team_slack_id
        FROM fcm.slackchannel AS c
        WHERE cmd.slack_team_slack_id IS NULL
          AND c.slack_team_slack_id IS NOT NULL
          AND (
              (cmd.slack_channel_id IS NOT NULL AND cmd.slack_channel_id = c.id)
              OR (cmd.slack_channel_slack_id IS NOT NULL AND cmd.slack_channel_slack_id = c.slack_id)
          )
        """
    )
    op.execute(
        """
        UPDATE fcm.slackcommand AS cmd
        SET slack_team_slack_id = u.slack_team_slack_id
        FROM fcm.slackuser AS u
        WHERE cmd.slack_team_slack_id IS NULL
          AND u.slack_team_slack_id IS NOT NULL
          AND (
              (cmd.slack_user_id IS NOT NULL AND cmd.slack_user_id = u.id)
              OR cmd.caller_slack_user_id = u.slack_id
          )
        """
    )
    op.execute(
        """
        UPDATE fcm.slackcommand AS cmd
        SET slack_team_slack_id = sub.slack_team_slack_id
        FROM (
            SELECT DISTINCT ON (m.slack_channel_slack_id)
                m.slack_channel_slack_id,
                m.slack_team_slack_id
            FROM fcm.slackmessage AS m
            WHERE m.slack_team_slack_id IS NOT NULL
            ORDER BY m.slack_channel_slack_id, m.ts DESC
        ) AS sub
        WHERE cmd.slack_team_slack_id IS NULL
          AND cmd.slack_channel_slack_id = sub.slack_channel_slack_id
        """
    )
    op.execute(
        """
        UPDATE fcm.slackcommand
        SET slack_team_slack_id = (
            SELECT slack_id FROM fcm.slackteam ORDER BY id LIMIT 1
        )
        WHERE slack_team_slack_id IS NULL
          AND (SELECT COUNT(*) FROM fcm.slackteam) = 1
        """
    )

    op.alter_column(
        "slackchannel",
        "slack_team_slack_id",
        existing_type=sqlmodel.sql.sqltypes.AutoString(),
        nullable=False,
        schema="fcm",
    )
    op.alter_column(
        "slackcommand",
        "slack_team_slack_id",
        existing_type=sqlmodel.sql.sqltypes.AutoString(),
        nullable=False,
        schema="fcm",
    )

    op.create_index(
        op.f("ix_fcm_slackchannel_slack_team_slack_id"),
        "slackchannel",
        ["slack_team_slack_id"],
        unique=False,
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackcommand_slack_team_slack_id"),
        "slackcommand",
        ["slack_team_slack_id"],
        unique=False,
        schema="fcm",
    )

    op.drop_index(
        op.f("ix_fcm_slackchannel_slack_id"),
        table_name="slackchannel",
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackchannel_slack_id"),
        "slackchannel",
        ["slack_id"],
        unique=False,
        schema="fcm",
    )
    op.create_unique_constraint(
        "uq_slackchannel_team_slack_id",
        "slackchannel",
        ["slack_team_slack_id", "slack_id"],
        schema="fcm",
    )


def downgrade() -> None:
    op.drop_constraint(
        "uq_slackchannel_team_slack_id",
        "slackchannel",
        schema="fcm",
        type_="unique",
    )
    op.drop_index(
        op.f("ix_fcm_slackchannel_slack_id"),
        table_name="slackchannel",
        schema="fcm",
    )
    op.create_index(
        op.f("ix_fcm_slackchannel_slack_id"),
        "slackchannel",
        ["slack_id"],
        unique=True,
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_slackcommand_slack_team_slack_id"),
        table_name="slackcommand",
        schema="fcm",
    )
    op.drop_index(
        op.f("ix_fcm_slackchannel_slack_team_slack_id"),
        table_name="slackchannel",
        schema="fcm",
    )
    op.drop_column("slackcommand", "slack_team_slack_id", schema="fcm")
    op.drop_column("slackchannel", "slack_team_slack_id", schema="fcm")

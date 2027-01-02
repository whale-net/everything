"""thread starter, agent id and per-channel starter-only switch

Revision ID: e7b2d4f6a8c1
Revises: d4e5f6a7b8c9
Create Date: 2027-01-02 12:00:00.000000

"""

from typing import Sequence, Union

import sqlalchemy as sa
from alembic import op

# revision identifiers, used by Alembic.
revision: str = "e7b2d4f6a8c1"
down_revision: Union[str, None] = "d4e5f6a7b8c9"
branch_labels: Union[str, Sequence[str], None] = None
depends_on: Union[str, Sequence[str], None] = None

_TRIGGER_FUNCTION = "fcm.slackchannelagentlink_force_starter_only"
_TRIGGER_NAME = "slackchannelagentlink_force_starter_only"


def upgrade() -> None:
    op.add_column(
        "slackthreadsession",
        sa.Column("starter_slack_user_id", sa.Text(), nullable=True),
        schema="fcm",
    )
    op.add_column(
        "slackthreadsession",
        sa.Column("whagent_agent_id", sa.Text(), nullable=True),
        schema="fcm",
    )
    op.add_column(
        "slackchannelagentlink",
        sa.Column(
            "starter_only",
            sa.Boolean(),
            nullable=False,
            server_default=sa.true(),
        ),
        schema="fcm",
    )

    if op.get_bind().dialect.name == "postgresql":
        op.execute(
            f"""
            CREATE OR REPLACE FUNCTION {_TRIGGER_FUNCTION}()
            RETURNS trigger AS $$
            BEGIN
                IF TG_OP = 'INSERT' THEN
                    NEW.starter_only := true;
                    RETURN NEW;
                END IF;
                IF NEW.whagent_agent_id IS DISTINCT FROM OLD.whagent_agent_id
                   OR NEW.slack_channel_id IS DISTINCT FROM OLD.slack_channel_id
                   OR (NEW.enabled AND NOT OLD.enabled) THEN
                    NEW.starter_only := true;
                END IF;
                RETURN NEW;
            END;
            $$ LANGUAGE plpgsql;
            """
        )
        op.execute(
            f"DROP TRIGGER IF EXISTS {_TRIGGER_NAME} ON fcm.slackchannelagentlink"
        )
        op.execute(
            f"""
            CREATE TRIGGER {_TRIGGER_NAME}
            BEFORE INSERT OR UPDATE ON fcm.slackchannelagentlink
            FOR EACH ROW EXECUTE FUNCTION {_TRIGGER_FUNCTION}()
            """
        )


def downgrade() -> None:
    if op.get_bind().dialect.name == "postgresql":
        op.execute(
            f"DROP TRIGGER IF EXISTS {_TRIGGER_NAME} ON fcm.slackchannelagentlink"
        )
        op.execute(f"DROP FUNCTION IF EXISTS {_TRIGGER_FUNCTION}()")

    op.drop_column("slackchannelagentlink", "starter_only", schema="fcm")
    op.drop_column("slackthreadsession", "whagent_agent_id", schema="fcm")
    op.drop_column("slackthreadsession", "starter_slack_user_id", schema="fcm")

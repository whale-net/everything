"""Data access functions for Slack multi-workspace installations and OAuth states."""

import datetime
from typing import Optional

from sqlalchemy import delete
from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack_installation import (
    SlackInstallation,
    SlackOAuthState,
)


def _now() -> datetime.datetime:
    return datetime.datetime.now(datetime.UTC)


def upsert_slack_installation(
    team_id: str,
    bot_token_enc: str,
    bot_user_id: str,
    bot_scopes: str = "",
    enterprise_id: Optional[str] = None,
    installed_at: Optional[datetime.datetime] = None,
    active: bool = True,
    session: Optional[Session] = None,
) -> SlackInstallation:
    """Create or update the installation row for a Slack workspace."""
    installed_at = installed_at or _now()
    with SessionManager(session) as session:
        existing = session.exec(
            select(SlackInstallation).where(SlackInstallation.team_id == team_id)
        ).first()
        if existing is not None:
            existing.enterprise_id = enterprise_id
            existing.bot_token_enc = bot_token_enc
            existing.bot_user_id = bot_user_id
            existing.bot_scopes = bot_scopes
            existing.installed_at = installed_at
            existing.active = active
            session.add(existing)
            session.commit()
            session.refresh(existing)
            return existing

        row = SlackInstallation(
            team_id=team_id,
            enterprise_id=enterprise_id,
            bot_token_enc=bot_token_enc,
            bot_user_id=bot_user_id,
            bot_scopes=bot_scopes,
            installed_at=installed_at,
            active=active,
        )
        session.add(row)
        session.commit()
        session.refresh(row)
        return row


def get_slack_installation(
    team_id: str,
    active_only: bool = True,
    session: Optional[Session] = None,
) -> SlackInstallation | None:
    """Return the installation row for a workspace, or None if missing/inactive."""
    with SessionManager(session) as session:
        stmt = select(SlackInstallation).where(SlackInstallation.team_id == team_id)
        if active_only:
            stmt = stmt.where(SlackInstallation.active.is_(True))
        return session.exec(stmt).first()


def list_slack_installations(
    active_only: bool = True,
    session: Optional[Session] = None,
) -> list[SlackInstallation]:
    """Return installations ordered by team_id."""
    with SessionManager(session) as session:
        stmt = select(SlackInstallation).order_by(SlackInstallation.team_id)
        if active_only:
            stmt = stmt.where(SlackInstallation.active.is_(True))
        return list(session.exec(stmt).all())


def deactivate_slack_installation(
    team_id: str,
    session: Optional[Session] = None,
) -> bool:
    """Mark a workspace installation inactive; return True if a row was updated."""
    with SessionManager(session) as session:
        row = session.exec(
            select(SlackInstallation).where(SlackInstallation.team_id == team_id)
        ).first()
        if row is None:
            return False
        row.active = False
        session.add(row)
        session.commit()
        return True


def delete_slack_installation(
    team_id: str,
    session: Optional[Session] = None,
) -> bool:
    """Hard-delete a workspace installation row; return True if deleted."""
    with SessionManager(session) as session:
        result = session.execute(
            delete(SlackInstallation).where(SlackInstallation.team_id == team_id),
            execution_options={"synchronize_session": False},
        )
        session.commit()
        return result.rowcount > 0


def create_oauth_state(
    state: str,
    expires_at: datetime.datetime,
    created_at: Optional[datetime.datetime] = None,
    session: Optional[Session] = None,
) -> SlackOAuthState:
    """Persist a one-time OAuth state token with its expiry timestamp."""
    row = SlackOAuthState(
        state=state,
        created_at=created_at or _now(),
        expires_at=expires_at,
    )
    with SessionManager(session) as session:
        session.add(row)
        session.commit()
        session.refresh(row)
        return row


def consume_oauth_state(
    state: str,
    now: Optional[datetime.datetime] = None,
    session: Optional[Session] = None,
) -> bool:
    """Atomically consume a valid, unexpired OAuth state token."""
    now = now or _now()
    with SessionManager(session) as session:
        result = session.execute(
            delete(SlackOAuthState).where(
                SlackOAuthState.state == state,
                SlackOAuthState.expires_at > now,
            ),
            execution_options={"synchronize_session": False},
        )
        session.commit()
        return result.rowcount == 1


def purge_expired_oauth_states(
    now: Optional[datetime.datetime] = None,
    session: Optional[Session] = None,
) -> int:
    """Delete expired OAuth state rows and return how many were removed."""
    now = now or _now()
    with SessionManager(session) as session:
        result = session.execute(
            delete(SlackOAuthState).where(SlackOAuthState.expires_at <= now),
            execution_options={"synchronize_session": False},
        )
        session.commit()
        return int(result.rowcount or 0)

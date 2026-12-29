"""Ping group DAL functions."""

import datetime

from sqlalchemy import func
from sqlalchemy.exc import IntegrityError
from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)

MAX_PING_GROUP_NAME_LEN = 80


def _now() -> datetime.datetime:
    return datetime.datetime.now(datetime.UTC)


def create_ping_group(
    team_id: str, name: str, user_id: str, session: Session | None = None
) -> PingGroup | None:
    """Insert a live group; None when the name is empty, over 80 chars, or already held."""
    trimmed = name.strip()
    if not trimmed or len(trimmed) > MAX_PING_GROUP_NAME_LEN:
        return None
    with SessionManager(session) as session:
        taken = session.exec(
            select(PingGroup.id).where(
                PingGroup.slack_team_id == team_id,
                PingGroup.deleted_at.is_(None),
                func.lower(PingGroup.name) == func.lower(trimmed),
            )
        ).first()
        if taken is not None:
            return None
        group = PingGroup(
            name=trimmed,
            slack_team_id=team_id,
            created_by_slack_user_id=user_id,
            created_at=_now(),
        )
        session.add(group)
        try:
            session.commit()
        except IntegrityError:
            # a concurrent create won the live-name index
            session.rollback()
            return None
        session.refresh(group)
        return group


def soft_delete_ping_group(
    group_id: int, team_id: str, user_id: str, session: Session | None = None
) -> bool:
    """Stamp `deleted_at`; False when the group is unknown or already deleted."""
    with SessionManager(session) as session:
        group = session.get(PingGroup, group_id)
        if group is None or group.slack_team_id != team_id or group.deleted_at:
            return False
        group.deleted_at = _now()
        group.deleted_by_slack_user_id = user_id
        session.commit()
        return True


def list_live_ping_groups(team_id: str, session: Session | None = None) -> list[PingGroup]:
    """Return the team's groups with `deleted_at` unset."""
    with SessionManager(session) as session:
        return list(
            session.exec(
                select(PingGroup)
                .where(
                    PingGroup.slack_team_id == team_id,
                    PingGroup.deleted_at.is_(None),
                )
                .order_by(PingGroup.id)
            ).all()
        )

"""Ping group DAL functions."""

from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)


def create_ping_group(
    team_id: str, name: str, user_id: str, session: Session | None = None
) -> PingGroup | None:
    """Insert a live group; None when the name is empty, over 80 chars, or already held."""
    raise NotImplementedError


def soft_delete_ping_group(
    group_id: int, team_id: str, user_id: str, session: Session | None = None
) -> bool:
    """Stamp `deleted_at`; False when the group is unknown or already deleted."""
    raise NotImplementedError


def list_live_ping_groups(team_id: str, session: Session | None = None) -> list[PingGroup]:
    """Return the team's groups with `deleted_at` unset."""
    raise NotImplementedError

"""Ping group DAL: create refusals, soft-delete, live listing.

Runs against an in-memory SQLite DB with the `fcm` schema holding only the
`ping_group` table.
"""

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    create_ping_group,
    list_live_ping_groups,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
)

TEAM = "T_PING"
OTHER_TEAM = "T_OTHER"
USER = "U_ALICE"


@pytest.fixture
def session():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(engine, tables=[PingGroup.__table__])
    with Session(engine) as s:
        yield s


def _row_count(session) -> int:
    return session.exec(select(func.count()).select_from(PingGroup)).one()


def test_create_inserts_live_group(session):
    group = create_ping_group(TEAM, "raid-night", USER, session=session)
    assert group is not None
    assert isinstance(group.id, int)
    assert group.name == "raid-night"
    assert group.deleted_at is None
    assert session.get(PingGroup, group.id) is not None


def test_create_refuses_duplicate_live_name_and_writes_nothing(session):
    create_ping_group(TEAM, "raid-night", USER, session=session)
    before = _row_count(session)
    assert create_ping_group(TEAM, "raid-night", USER, session=session) is None
    assert _row_count(session) == before


def test_name_match_case_insensitive_and_trimmed(session):
    create_ping_group(TEAM, "Raid", USER, session=session)
    before = _row_count(session)
    assert create_ping_group(TEAM, "  raid  ", USER, session=session) is None
    assert _row_count(session) == before

    trimmed = create_ping_group(TEAM, "  Tanks  ", USER, session=session)
    assert trimmed is not None
    assert trimmed.name == "Tanks"


def test_name_over_80_chars_refused(session):
    before = _row_count(session)
    assert create_ping_group(TEAM, "x" * 81, USER, session=session) is None
    assert create_ping_group(TEAM, "   ", USER, session=session) is None
    assert _row_count(session) == before

    exact = create_ping_group(TEAM, "x" * 80, USER, session=session)
    assert exact is not None


def test_name_reusable_after_soft_delete(session):
    group = create_ping_group(TEAM, "raid-night", USER, session=session)
    assert soft_delete_ping_group(group.id, TEAM, USER, session=session) is True
    reused = create_ping_group(TEAM, "raid-night", USER, session=session)
    assert reused is not None
    assert reused.id != group.id


def test_soft_delete_keeps_row_with_deleted_at(session):
    group = create_ping_group(TEAM, "raid-night", USER, session=session)
    assert soft_delete_ping_group(group.id, TEAM, "U_BOB", session=session) is True
    row = session.get(PingGroup, group.id)
    assert row is not None
    assert row.deleted_at is not None
    assert row.deleted_by_slack_user_id == "U_BOB"


def test_soft_delete_unknown_or_deleted_returns_false(session):
    group = create_ping_group(TEAM, "raid-night", USER, session=session)
    assert soft_delete_ping_group(9999, TEAM, USER, session=session) is False
    assert soft_delete_ping_group(group.id, TEAM, USER, session=session) is True
    first_deleted_at = session.get(PingGroup, group.id).deleted_at
    assert soft_delete_ping_group(group.id, TEAM, "U_BOB", session=session) is False
    row = session.get(PingGroup, group.id)
    assert row.deleted_at == first_deleted_at
    assert row.deleted_by_slack_user_id == USER


def test_list_live_excludes_soft_deleted(session):
    keep = create_ping_group(TEAM, "keep", USER, session=session)
    gone = create_ping_group(TEAM, "gone", USER, session=session)
    create_ping_group(OTHER_TEAM, "elsewhere", USER, session=session)
    soft_delete_ping_group(gone.id, TEAM, USER, session=session)

    live = list_live_ping_groups(TEAM, session=session)
    assert [g.id for g in live] == [keep.id]

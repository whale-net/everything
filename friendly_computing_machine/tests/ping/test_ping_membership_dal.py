"""Ping group membership DAL: join/leave/add/remove (SQLite-backed)."""

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, func, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    add_member,
    create_ping_group,
    list_live_members,
    remove_member,
    soft_delete_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroupMember,
)

TEAM = "T_PING"
ALICE = "U_ALICE"
BOB = "U_BOB"


@pytest.fixture
def session():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(engine, tables=[PingGroupMember.__table__])
    # create_all for the member alone skips ping_group; both are needed for FK-free selects.
    from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
        PingGroup,
    )

    Base.metadata.create_all(engine, tables=[PingGroup.__table__])
    with Session(engine) as s:
        yield s


def _member_count(session) -> int:
    return session.exec(select(func.count()).select_from(PingGroupMember)).one()


def _rows(session):
    return list(session.exec(select(PingGroupMember).order_by(PingGroupMember.id)).all())


def _group(session):
    return create_ping_group(TEAM, "raid-night", ALICE, session=session)


def test_join_once_second_join_is_noop(session):
    group = _group(session)
    assert add_member(group.id, TEAM, ALICE, ALICE, session=session) is True
    assert add_member(group.id, TEAM, ALICE, ALICE, session=session) is False
    assert _member_count(session) == 1


def test_leave_stamps_removed_at_and_keeps_row(session):
    group = _group(session)
    add_member(group.id, TEAM, ALICE, ALICE, session=session)
    assert remove_member(group.id, TEAM, ALICE, ALICE, session=session) is True
    rows = _rows(session)
    assert len(rows) == 1
    assert rows[0].removed_at is not None
    assert rows[0].removed_by_slack_user_id == ALICE
    assert remove_member(group.id, TEAM, ALICE, ALICE, session=session) is False


def test_add_other_member_stamps_actor(session):
    group = _group(session)
    assert add_member(group.id, TEAM, BOB, ALICE, session=session) is True
    rows = _rows(session)
    assert len(rows) == 1
    assert rows[0].slack_user_id == BOB
    assert rows[0].added_by_slack_user_id == ALICE
    assert rows[0].added_at is not None


def test_remove_other_member_stamps_actor(session):
    group = _group(session)
    add_member(group.id, TEAM, BOB, ALICE, session=session)
    assert remove_member(group.id, TEAM, BOB, ALICE, session=session) is True
    rows = _rows(session)
    assert len(rows) == 1
    assert rows[0].removed_at is not None
    assert rows[0].removed_by_slack_user_id == ALICE


def test_rejoin_after_leave_inserts_new_row(session):
    group = _group(session)
    add_member(group.id, TEAM, ALICE, ALICE, session=session)
    remove_member(group.id, TEAM, ALICE, ALICE, session=session)
    assert add_member(group.id, TEAM, ALICE, ALICE, session=session) is True
    rows = _rows(session)
    assert len(rows) == 2
    assert rows[0].id != rows[1].id
    assert rows[0].removed_at is not None
    assert rows[1].removed_at is None
    assert list_live_members(group.id, session=session) == [(TEAM, ALICE)]


def test_membership_change_refused_for_deleted_group(session):
    group = _group(session)
    add_member(group.id, TEAM, ALICE, ALICE, session=session)
    soft_delete_ping_group(group.id, TEAM, ALICE, session=session)
    before = _member_count(session)
    assert add_member(group.id, TEAM, BOB, ALICE, session=session) is False
    assert remove_member(group.id, TEAM, ALICE, ALICE, session=session) is False
    assert add_member(9999, TEAM, BOB, ALICE, session=session) is False
    assert remove_member(9999, TEAM, ALICE, ALICE, session=session) is False
    assert _member_count(session) == before
    assert _rows(session)[0].removed_at is None


def test_list_live_members_excludes_removed(session):
    group = _group(session)
    add_member(group.id, TEAM, ALICE, ALICE, session=session)
    add_member(group.id, TEAM, BOB, ALICE, session=session)
    remove_member(group.id, TEAM, ALICE, ALICE, session=session)
    assert list_live_members(group.id, session=session) == [(TEAM, BOB)]

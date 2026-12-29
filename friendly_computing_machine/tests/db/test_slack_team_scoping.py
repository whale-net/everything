"""Tests for slack_team_slack_id backfill migration, composite uniqueness, and DAL scoping."""

import datetime
import importlib.util
import os
import random
from pathlib import Path
from unittest.mock import MagicMock

import pytest
from alembic.script import ScriptDirectory
from sqlalchemy import event
from sqlalchemy.exc import IntegrityError
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_dal import (
    get_music_poll_channels,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_selection import (
    _select_for_channel,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.shitposter_dal import (
    set_channel_opt_in,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_dal import (
    get_music_poll_channel_slack_ids,
    get_slack_channel,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (
    MusicPoll,
    MusicPollInstance,
)
from friendly_computing_machine.src.friendly_computing_machine.models.shitposter import (
    ShitposterChannelOptIn,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
    SlackCommand,
    SlackCommandCreate,
)

REVISION = "d5f9a2b3c4e6"
PARENT = "c4e8f1a2b3d5"
_VERSIONS_REL = "friendly_computing_machine/src/migrations/versions"


def _versions_dir() -> Path:
    candidates = []
    runfiles = os.environ.get("TEST_SRCDIR")
    if runfiles:
        candidates.append(
            Path(runfiles, os.environ.get("TEST_WORKSPACE", "")) / _VERSIONS_REL
        )
    candidates.extend(
        parent / _VERSIONS_REL for parent in Path(__file__).resolve().parents
    )
    for candidate in candidates:
        if candidate.is_dir():
            return candidate
    raise RuntimeError(f"could not locate {_VERSIONS_REL}")


@pytest.fixture(scope="module")
def migration():
    matches = sorted(_versions_dir().glob(f"*{REVISION}*.py"))
    assert len(matches) == 1
    spec = importlib.util.spec_from_file_location(
        "slack_team_slack_id_channel_command", matches[0]
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@pytest.fixture
def session():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine,
        tables=[
            SlackChannel.__table__,
            SlackCommand.__table__,
            MusicPoll.__table__,
            MusicPollInstance.__table__,
            ShitposterChannelOptIn.__table__,
        ],
    )
    with Session(engine) as s:
        yield s


# ---------------------------------------------------------------------------
# Migration chain & op ordering
# ---------------------------------------------------------------------------


def test_migration_chain_has_single_head_and_parent():
    script = ScriptDirectory(str(_versions_dir().parent))
    heads = script.get_heads()
    assert len(heads) == 1
    assert script.get_revision(REVISION).down_revision == PARENT


def test_migration_upgrade_adds_nullable_backfills_and_replaces_unique(
    migration, monkeypatch
):
    ops: list[tuple[str, tuple, dict]] = []

    fake_op = MagicMock()
    fake_op.f.side_effect = lambda name: name
    for method in (
        "add_column",
        "execute",
        "alter_column",
        "create_index",
        "drop_index",
        "create_unique_constraint",
    ):
        getattr(fake_op, method).side_effect = (
            lambda *args, _m=method, **kwargs: ops.append((_m, args, kwargs))
        )

    monkeypatch.setattr(migration, "op", fake_op)
    migration.upgrade()

    add_cols = [entry for entry in ops if entry[0] == "add_column"]
    assert len(add_cols) == 2
    assert {c[1][0] for c in add_cols} == {"slackchannel", "slackcommand"}
    assert all(c[1][1].nullable is True for c in add_cols)
    assert all(c[1][1].name == "slack_team_slack_id" for c in add_cols)

    exec_idx = [i for i, entry in enumerate(ops) if entry[0] == "execute"]
    add_idx = [i for i, entry in enumerate(ops) if entry[0] == "add_column"]
    assert max(add_idx) < min(exec_idx)
    # Orphan rows can stay NULL, so no NOT NULL is set in this migration.
    assert not [entry for entry in ops if entry[0] == "alter_column"]

    uniq = [entry for entry in ops if entry[0] == "create_unique_constraint"]
    assert len(uniq) == 1
    assert uniq[0][1] == (
        "uq_slackchannel_team_slack_id",
        "slackchannel",
        ["slack_team_slack_id", "slack_id"],
    )


def test_migration_downgrade_reverses_composite_unique_and_drops_columns(
    migration, monkeypatch
):
    ops: list[tuple[str, tuple, dict]] = []

    fake_op = MagicMock()
    fake_op.f.side_effect = lambda name: name
    for method in (
        "drop_constraint",
        "drop_index",
        "create_index",
        "drop_column",
    ):
        getattr(fake_op, method).side_effect = (
            lambda *args, _m=method, **kwargs: ops.append((_m, args, kwargs))
        )

    monkeypatch.setattr(migration, "op", fake_op)
    migration.downgrade()

    assert ops[0][0] == "drop_constraint"
    assert ops[0][1][:2] == ("uq_slackchannel_team_slack_id", "slackchannel")

    recreated_unique = [
        entry
        for entry in ops
        if entry[0] == "create_index" and entry[2].get("unique") is True
    ]
    assert len(recreated_unique) == 1
    assert recreated_unique[0][1][1] == "slackchannel"
    assert recreated_unique[0][1][2] == ["slack_id"]

    dropped_cols = [entry for entry in ops if entry[0] == "drop_column"]
    assert {(c[1][0], c[1][1]) for c in dropped_cols} == {
        ("slackchannel", "slack_team_slack_id"),
        ("slackcommand", "slack_team_slack_id"),
    }


# ---------------------------------------------------------------------------
# Model uniqueness & SlackCommand field
# ---------------------------------------------------------------------------


def test_slack_channel_composite_unique_allows_same_id_across_teams(session):
    c1 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T01",
        name="general",
        channel_type="channel",
    )
    c2 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T02",
        name="general",
        channel_type="channel",
    )
    session.add(c1)
    session.add(c2)
    session.commit()

    assert c1.id != c2.id


def test_slack_channel_composite_unique_rejects_duplicate_in_same_team(session):
    session.add(
        SlackChannel(
            slack_id="C01",
            slack_team_slack_id="T01",
            name="general",
            channel_type="channel",
        )
    )
    session.commit()

    session.add(
        SlackChannel(
            slack_id="C01",
            slack_team_slack_id="T01",
            name="general-dup",
            channel_type="channel",
        )
    )
    with pytest.raises(IntegrityError):
        session.commit()
    session.rollback()


def test_slack_team_slack_id_is_nullable_on_table_models():
    assert SlackChannel.__table__.c.slack_team_slack_id.nullable is True
    assert SlackCommand.__table__.c.slack_team_slack_id.nullable is True


def test_slack_command_from_create_preserves_team_id():
    create = SlackCommandCreate(
        caller_slack_user_id="U01",
        slack_team_slack_id="T01",
        command_base="/wai",
        command_text="hello",
        slack_channel_slack_id="C01",
        created_at=datetime.datetime(2026, 12, 29, 12, 0, 0),
    )
    cmd = SlackCommand.from_slack_command_create(create)
    assert cmd.slack_team_slack_id == "T01"


# ---------------------------------------------------------------------------
# DAL scoping
# ---------------------------------------------------------------------------


def test_get_slack_channel_scopes_by_team(session):
    c1 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T01",
        name="team-one",
        channel_type="channel",
    )
    c2 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T02",
        name="team-two",
        channel_type="channel",
    )
    session.add_all([c1, c2])
    session.commit()

    got_t1 = get_slack_channel(
        slack_channel_slack_id="C01", slack_team_slack_id="T01", session=session
    )
    got_t2 = get_slack_channel(
        slack_channel_slack_id="C01", slack_team_slack_id="T02", session=session
    )
    got_t9 = get_slack_channel(
        slack_channel_slack_id="C01", slack_team_slack_id="T99", session=session
    )

    assert got_t1 is not None and got_t1.name == "team-one"
    assert got_t2 is not None and got_t2.name == "team-two"
    assert got_t9 is None


def test_get_music_poll_channels_scopes_by_team(session):
    c1 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T01",
        name="music-t1",
        channel_type="channel",
    )
    c2 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T02",
        name="music-t2",
        channel_type="channel",
    )
    session.add_all([c1, c2])
    session.flush()

    now = datetime.datetime(2026, 12, 29, 12, 0, 0)
    session.add_all(
        [
            MusicPoll(slack_channel_id=c1.id, start_date=now, name="poll-t1"),
            MusicPoll(slack_channel_id=c2.id, start_date=now, name="poll-t2"),
        ]
    )
    session.commit()

    t1_polls = get_music_poll_channels(slack_team_slack_id="T01", session=session)
    t2_polls = get_music_poll_channels(slack_team_slack_id="T02", session=session)
    all_polls = get_music_poll_channels(session=session)

    assert [p.music_poll.name for p in t1_polls] == ["poll-t1"]
    assert [p.music_poll.name for p in t2_polls] == ["poll-t2"]
    assert {p.music_poll.name for p in all_polls} == {"poll-t1", "poll-t2"}


def test_get_music_poll_channel_slack_ids_scopes_by_team(session, monkeypatch):
    from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
        slack_dal,
    )

    c1 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T01",
        name="music-t1",
        channel_type="channel",
    )
    c2 = SlackChannel(
        slack_id="C02",
        slack_team_slack_id="T02",
        name="music-t2",
        channel_type="channel",
    )
    session.add_all([c1, c2])
    session.flush()

    now = datetime.datetime(2026, 12, 29, 12, 0, 0)
    session.add_all(
        [
            MusicPoll(slack_channel_id=c1.id, start_date=now, name="poll-t1"),
            MusicPoll(slack_channel_id=c2.id, start_date=now, name="poll-t2"),
        ]
    )
    session.commit()

    class _FakeSessionManager:
        def __enter__(self):
            return session

        def __exit__(self, *args):
            return False

    monkeypatch.setattr(slack_dal, "SessionManager", _FakeSessionManager)

    assert get_music_poll_channel_slack_ids(slack_team_slack_id="T01") == {"C01"}
    assert get_music_poll_channel_slack_ids(slack_team_slack_id="T02") == {"C02"}
    assert get_music_poll_channel_slack_ids() == {"C01", "C02"}


def test_select_for_channel_scopes_by_team(session):
    c1 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T01",
        name="music-t1",
        channel_type="channel",
    )
    c2 = SlackChannel(
        slack_id="C01",
        slack_team_slack_id="T02",
        name="music-t2",
        channel_type="channel",
    )
    session.add_all([c1, c2])
    session.flush()

    now = datetime.datetime(2026, 12, 29, 12, 0, 0)
    session.add_all(
        [
            MusicPoll(slack_channel_id=c1.id, start_date=now, name="poll-t1"),
            MusicPoll(slack_channel_id=c2.id, start_date=now, name="poll-t2"),
        ]
    )
    session.commit()

    # Neither poll has eligible options yet, so _select_for_channel returns None;
    # this verifies the scoped query executes without hitting MultipleResultsFound
    # or cross-team collisions.
    assert (
        _select_for_channel(
            session, "C01", now, random.Random(0), slack_team_slack_id="T01"
        )
        is None
    )
    assert (
        _select_for_channel(
            session, "C01", now, random.Random(0), slack_team_slack_id="T02"
        )
        is None
    )


def test_set_channel_opt_in_scopes_by_team_and_sets_team_id(session):
    changed_t1 = set_channel_opt_in(
        slack_channel_slack_id="C01",
        opted_in=True,
        actor_slack_user_id="U01",
        actor_slack_team_id="T01",
        session=session,
        channel_name="general-t1",
    )
    changed_t2 = set_channel_opt_in(
        slack_channel_slack_id="C01",
        opted_in=True,
        actor_slack_user_id="U02",
        actor_slack_team_id="T02",
        session=session,
        channel_name="general-t2",
    )
    session.commit()

    assert changed_t1 is True
    assert changed_t2 is True

    channels = session.exec(
        select(SlackChannel).where(SlackChannel.slack_id == "C01")
    ).all()
    assert {(c.slack_team_slack_id, c.name) for c in channels} == {
        ("T01", "general-t1"),
        ("T02", "general-t2"),
    }


# ---------------------------------------------------------------------------
# Postgres end-to-end: orphan rows survive the upgrade to head
# ---------------------------------------------------------------------------

_PG_URL_ENV = "FCM_MIGRATION_TEST_DATABASE_URL"


@pytest.mark.skipif(
    not os.environ.get(_PG_URL_ENV),
    reason=f"set {_PG_URL_ENV} to an empty throwaway Postgres database",
)
def test_orphan_slackchannel_with_null_team_upgrades_to_head():
    from alembic import command
    from alembic.config import Config

    url = os.environ[_PG_URL_ENV]
    engine = create_engine(url)
    # Refuse a non-empty database: the cleanup below drops and recreates public.
    with engine.begin() as conn:
        if conn.exec_driver_sql(
            "SELECT to_regnamespace('fcm') IS NOT NULL "
            "OR EXISTS (SELECT 1 FROM pg_class WHERE relnamespace = 'public'::regnamespace) "
            "OR EXISTS (SELECT 1 FROM pg_type WHERE typnamespace = 'public'::regnamespace)"
        ).scalar_one():
            raise RuntimeError(f"{_PG_URL_ENV} must point at an empty database")
    try:
        cfg = Config()
        cfg.set_main_option("script_location", str(_versions_dir().parent))
        cfg.set_main_option("sqlalchemy.url", url)

        def _upgrade(target: str) -> None:
            with engine.begin() as conn:
                cfg.attributes["connection"] = conn
                command.upgrade(cfg, target)

        _upgrade(PARENT)
        with engine.begin() as conn:
            conn.exec_driver_sql(
                "INSERT INTO fcm.slackchannel "
                "(slack_id, name, channel_type, is_music_poll) "
                "VALUES ('C_ORPHAN', 'orphan', 'channel', false)"
            )
            conn.exec_driver_sql(
                "INSERT INTO fcm.slackcommand "
                "(caller_slack_user_id, command_base, command_text, created_at) "
                "VALUES ('U_ORPHAN', '/wai', 'hi', now())"
            )

        _upgrade("head")

        with engine.connect() as conn:
            channel_team = conn.exec_driver_sql(
                "SELECT slack_team_slack_id FROM fcm.slackchannel "
                "WHERE slack_id = 'C_ORPHAN'"
            ).scalar_one()
            command_team = conn.exec_driver_sql(
                "SELECT slack_team_slack_id FROM fcm.slackcommand "
                "WHERE caller_slack_user_id = 'U_ORPHAN'"
            ).scalar_one()
        assert channel_team is None
        assert command_team is None
    finally:
        with engine.begin() as conn:
            conn.exec_driver_sql("DROP SCHEMA IF EXISTS fcm CASCADE")
            conn.exec_driver_sql("DROP SCHEMA public CASCADE")
            conn.exec_driver_sql("CREATE SCHEMA public")
        engine.dispose()

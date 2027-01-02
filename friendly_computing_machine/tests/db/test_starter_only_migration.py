"""Starter/agent columns on thread sessions and starter_only on channel links."""

import asyncio
import datetime
import os
from pathlib import Path
from types import SimpleNamespace

import pytest
from alembic import command
from alembic.script import ScriptDirectory
from sqlalchemy import event, text
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.scheduled_poll import (
    ScheduledPollRun,
    ScheduledPollRunOption,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
    SlackChannelAgentLink,
    SlackThreadSession,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.curator import (
    RoundupCandidate,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup import (
    activity as roundup_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup.activity import (
    RoundupRunParams,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.whagent.activity import (
    InsertThreadSessionParams,
    insert_thread_session_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.whagent import (
    workflow as workflow_mod,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.whagent.workflow import (
    SlackThreadAgentWorkflow,
    SlackThreadAgentWorkflowParams,
)
from friendly_computing_machine.tests import postgres_support

REVISION = "e7b2d4f6a8c1"
PARENT = "d4e5f6a7b8c9"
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


# ---------------------------------------------------------------------------
# chain and model defaults (no database)
# ---------------------------------------------------------------------------


def test_chain_has_one_head_and_correct_parent() -> None:
    script = ScriptDirectory(str(_versions_dir().parent))
    assert len(script.get_heads()) == 1
    assert script.get_revision(REVISION).down_revision == PARENT


def test_model_field_defaults() -> None:
    link = SlackChannelAgentLink(slack_channel_id=1, whagent_agent_id="agent-1")
    assert link.starter_only is True

    thread = SlackThreadSession(
        slack_channel_id=1, thread_ts="1700000000.000100", whagent_session_id="s-1"
    )
    assert thread.starter_slack_user_id is None
    assert thread.whagent_agent_id is None


def test_insert_thread_session_params_defaults_for_running_histories() -> None:
    params = InsertThreadSessionParams(
        slack_channel_id=1, thread_ts="1700000000.000100", whagent_session_id="s-1"
    )
    assert params.starter_slack_user_id is None
    assert params.whagent_agent_id is None


# ---------------------------------------------------------------------------
# Postgres migration and trigger behaviour
# ---------------------------------------------------------------------------


def _run_alembic(engine, fn, target: str) -> None:
    config = postgres_support._alembic_config()
    with engine.begin() as conn:
        config.attributes["connection"] = conn
        fn(config, target)


def _insert_channel(conn, slack_id: str) -> int:
    return conn.execute(
        text(
            "INSERT INTO fcm.slackchannel "
            "(slack_id, slack_team_slack_id, name, channel_type, is_music_poll) "
            "VALUES (:slack_id, 'T_STARTER_ONLY', :slack_id, 'channel', false) "
            "RETURNING id"
        ),
        {"slack_id": slack_id},
    ).scalar_one()


def _insert_link(
    conn, channel_id: int, agent_id: str, enabled: bool = True
) -> int:
    return conn.execute(
        text(
            "INSERT INTO fcm.slackchannelagentlink "
            "(slack_channel_id, whagent_agent_id, enabled) "
            "VALUES (:channel_id, :agent_id, :enabled) RETURNING id"
        ),
        {"channel_id": channel_id, "agent_id": agent_id, "enabled": enabled},
    ).scalar_one()


def _starter_only(conn, link_id: int) -> bool:
    return conn.execute(
        text("SELECT starter_only FROM fcm.slackchannelagentlink WHERE id = :id"),
        {"id": link_id},
    ).scalar_one()


@pytest.fixture(scope="module")
def head_engine():
    with postgres_support.migrated_engine() as engine:
        yield engine


def test_postgres_upgrade_from_parent_keeps_existing_rows_and_defaults() -> None:
    with postgres_support.migrated_engine(PARENT) as engine:
        with engine.begin() as conn:
            channel_id = _insert_channel(conn, "C_UPGRADE")
            conn.execute(
                text(
                    "INSERT INTO fcm.slackthreadsession "
                    "(slack_channel_id, thread_ts, whagent_session_id, status) "
                    "VALUES (:c, '1700000000.000100', 'sess-old', 'ACTIVE')"
                ),
                {"c": channel_id},
            )
            conn.execute(
                text(
                    "INSERT INTO fcm.slackchannelagentlink "
                    "(slack_channel_id, whagent_agent_id, enabled) "
                    "VALUES (:c, 'agent-old', true)"
                ),
                {"c": channel_id},
            )

        _run_alembic(engine, command.upgrade, "head")

        with engine.connect() as conn:
            old_thread = conn.execute(
                text(
                    "SELECT starter_slack_user_id, whagent_agent_id "
                    "FROM fcm.slackthreadsession WHERE whagent_session_id = 'sess-old'"
                )
            ).one()
            assert tuple(old_thread) == (None, None)
            assert (
                conn.execute(
                    text(
                        "SELECT starter_only FROM fcm.slackchannelagentlink "
                        "WHERE whagent_agent_id = 'agent-old'"
                    )
                ).scalar_one()
                is True
            )

        with engine.begin() as conn:
            new_link = _insert_link(conn, channel_id, "agent-new")
            assert _starter_only(conn, new_link) is True
            conn.execute(
                text(
                    "INSERT INTO fcm.slackthreadsession "
                    "(slack_channel_id, thread_ts, whagent_session_id, status) "
                    "VALUES (:c, '1700000000.000200', 'sess-new', 'ACTIVE')"
                ),
                {"c": channel_id},
            )
        with engine.connect() as conn:
            new_thread = conn.execute(
                text(
                    "SELECT starter_slack_user_id, whagent_agent_id "
                    "FROM fcm.slackthreadsession WHERE whagent_session_id = 'sess-new'"
                )
            ).one()
            assert tuple(new_thread) == (None, None)


def test_postgres_insert_forces_starter_only_on(head_engine) -> None:
    with head_engine.begin() as conn:
        channel_id = _insert_channel(conn, "C_INSERT")
        explicit_off = conn.execute(
            text(
                "INSERT INTO fcm.slackchannelagentlink "
                "(slack_channel_id, whagent_agent_id, enabled, starter_only) "
                "VALUES (:c, 'agent-ins', true, false) RETURNING id"
            ),
            {"c": channel_id},
        ).scalar_one()
        assert _starter_only(conn, explicit_off) is True

        old_style = _insert_link(conn, channel_id, "agent-ins-2")
        assert _starter_only(conn, old_style) is True


def test_postgres_update_forces_starter_only_on_when_agent_or_channel_changes(
    head_engine,
) -> None:
    with head_engine.begin() as conn:
        c1 = _insert_channel(conn, "C_UPDATE_1")
        c2 = _insert_channel(conn, "C_UPDATE_2")
        link_id = _insert_link(conn, c1, "agent-a")

        # operator switches off in a separate update: kept off
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is False

        # agent A -> B, B -> A
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET whagent_agent_id = 'agent-b' WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is True
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET whagent_agent_id = 'agent-a' WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is True

        # channel change alone forces it back on
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET slack_channel_id = :c "
                "WHERE id = :id"
            ),
            {"c": c2, "id": link_id},
        )
        assert _starter_only(conn, link_id) is True

        # same statement changes agent and switches off: trigger wins
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET whagent_agent_id = 'agent-c', starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is True

        # same statement changes channel and switches off: trigger wins
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET slack_channel_id = :c, starter_only = false "
                "WHERE id = :id"
            ),
            {"c": c1, "id": link_id},
        )
        assert _starter_only(conn, link_id) is True


def test_postgres_reenabling_link_forces_starter_only_on(head_engine) -> None:
    with head_engine.begin() as conn:
        channel_id = _insert_channel(conn, "C_REENABLE")
        link_id = _insert_link(conn, channel_id, "agent-r")

        # disabling is not a change of agent, so switching off after it is kept
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET enabled = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is False

        # re-enabling and switching off in one statement: trigger wins
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET enabled = true, starter_only = false WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is True

        # switch off then disable, then plain re-enable forces it on
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET enabled = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET enabled = true "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is True

        # enabled true -> true is not a re-enable; switch stays off
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET enabled = true "
                "WHERE id = :id"
            ),
            {"id": link_id},
        )
        assert _starter_only(conn, link_id) is False


def test_postgres_switching_agent_rows_a_b_a_leaves_starter_only_on(
    head_engine,
) -> None:
    with head_engine.begin() as conn:
        channel_id = _insert_channel(conn, "C_SWITCH")
        row_a = _insert_link(conn, channel_id, "agent-a", enabled=True)
        row_b = _insert_link(conn, channel_id, "agent-b", enabled=False)

        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": row_a},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET starter_only = false "
                "WHERE id = :id"
            ),
            {"id": row_b},
        )
        assert _starter_only(conn, row_a) is False
        assert _starter_only(conn, row_b) is False

        # switch A -> B
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET enabled = false "
                "WHERE id = :id"
            ),
            {"id": row_a},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET enabled = true, starter_only = false WHERE id = :id"
            ),
            {"id": row_b},
        )
        assert _starter_only(conn, row_b) is True

        # switch B -> A: re-enabling forces the switch on even with false
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink SET enabled = false "
                "WHERE id = :id"
            ),
            {"id": row_b},
        )
        conn.execute(
            text(
                "UPDATE fcm.slackchannelagentlink "
                "SET enabled = true, starter_only = false WHERE id = :id"
            ),
            {"id": row_a},
        )
        assert _starter_only(conn, row_a) is True


def test_postgres_previous_release_statements_succeed_after_migration() -> None:
    with postgres_support.migrated_engine() as engine:
        with engine.begin() as conn:
            channel_id = _insert_channel(conn, "C_PREV_RELEASE")
            link_id = conn.execute(
                text(
                    "INSERT INTO fcm.slackchannelagentlink "
                    "(slack_channel_id, whagent_agent_id, enabled) "
                    "VALUES (:c, 'agent-prev', true) RETURNING id"
                ),
                {"c": channel_id},
            ).scalar_one()
            conn.execute(
                text(
                    "INSERT INTO fcm.slackthreadsession "
                    "(slack_channel_id, thread_ts, whagent_session_id, status) "
                    "VALUES (:c, '1700000000.000300', 'sess-prev', 'ACTIVE')"
                ),
                {"c": channel_id},
            )
            conn.execute(
                text(
                    "UPDATE fcm.slackthreadsession "
                    "SET status = 'CLOSED', updated_at = CURRENT_TIMESTAMP "
                    "WHERE slack_channel_id = :c AND thread_ts = '1700000000.000300'"
                ),
                {"c": channel_id},
            )
            assert _starter_only(conn, link_id) is True
            thread = conn.execute(
                text(
                    "SELECT starter_slack_user_id, whagent_agent_id, status "
                    "FROM fcm.slackthreadsession WHERE whagent_session_id = 'sess-prev'"
                )
            ).one()
            assert tuple(thread) == (None, None, "CLOSED")


def test_postgres_downgrade_restores_parent_schema() -> None:
    with postgres_support.migrated_engine() as engine:
        with engine.begin() as conn:
            channel_id = _insert_channel(conn, "C_DOWNGRADE")
            _insert_link(conn, channel_id, "agent-down")

        _run_alembic(engine, command.downgrade, PARENT)

        with engine.connect() as conn:
            assert (
                conn.execute(text("SELECT version_num FROM alembic_version")).scalar_one()
                == PARENT
            )
            thread_cols = {
                row[0]
                for row in conn.execute(
                    text(
                        "SELECT column_name FROM information_schema.columns "
                        "WHERE table_schema = 'fcm' AND table_name = 'slackthreadsession'"
                    )
                )
            }
            link_cols = {
                row[0]
                for row in conn.execute(
                    text(
                        "SELECT column_name FROM information_schema.columns "
                        "WHERE table_schema = 'fcm' AND table_name = 'slackchannelagentlink'"
                    )
                )
            }
            assert "starter_slack_user_id" not in thread_cols
            assert "whagent_agent_id" not in thread_cols
            assert "starter_only" not in link_cols
            assert conn.execute(
                text(
                    "SELECT count(*) FROM pg_proc p "
                    "JOIN pg_namespace n ON n.oid = p.pronamespace "
                    "WHERE n.nspname = 'fcm' "
                    "AND p.proname = 'slackchannelagentlink_force_starter_only'"
                )
            ).scalar_one() == 0

        # previous release inserts still work on the downgraded schema
        with engine.begin() as conn:
            conn.execute(
                text(
                    "INSERT INTO fcm.slackthreadsession "
                    "(slack_channel_id, thread_ts, whagent_session_id, status) "
                    "VALUES (:c, '1700000000.000400', 'sess-after-down', 'ACTIVE')"
                ),
                {"c": channel_id},
            )
            conn.execute(
                text(
                    "INSERT INTO fcm.slackchannelagentlink "
                    "(slack_channel_id, whagent_agent_id, enabled) "
                    "VALUES (:c, 'agent-after-down', true)"
                ),
                {"c": channel_id},
            )


# ---------------------------------------------------------------------------
# SQLite: activity/workflow store starter and agent, roundup stores neither
# ---------------------------------------------------------------------------

_SQLITE_TABLES = [
    SlackChannel.__table__,
    SlackThreadSession.__table__,
    SlackChannelAgentLink.__table__,
    ScheduledPollRun.__table__,
    ScheduledPollRunOption.__table__,
]


@pytest.fixture
def sqlite_engine(monkeypatch):
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(engine, tables=_SQLITE_TABLES)
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine
    engine.dispose()


def _sqlite_channel(engine, slack_id: str) -> int:
    with Session(engine) as session:
        channel = SlackChannel(
            slack_id=slack_id,
            slack_team_slack_id="T_STARTER_ONLY",
            name=slack_id,
            channel_type="channel",
            is_music_poll=False,
        )
        session.add(channel)
        session.commit()
        session.refresh(channel)
        return channel.id


def test_mention_thread_activity_stores_starter_and_agent(sqlite_engine) -> None:
    channel_id = _sqlite_channel(sqlite_engine, "C_MENTION")

    asyncio.run(
        insert_thread_session_activity(
            InsertThreadSessionParams(
                slack_channel_id=channel_id,
                thread_ts="1700000000.000500",
                whagent_session_id="sess-mention",
                starter_slack_user_id="U_STARTER",
                whagent_agent_id="agent-mention",
            )
        )
    )

    with Session(sqlite_engine) as session:
        row = session.exec(
            select(SlackThreadSession).where(
                SlackThreadSession.whagent_session_id == "sess-mention"
            )
        ).one()
    assert row.starter_slack_user_id == "U_STARTER"
    assert row.whagent_agent_id == "agent-mention"


def test_workflow_passes_starter_and_agent_to_insert_activity(monkeypatch) -> None:
    captured: list[InsertThreadSessionParams] = []

    async def fake_execute_activity(fn, arg, **kwargs):
        if fn is workflow_mod.start_whagent_session_activity:
            return SimpleNamespace(session_id="sess-wf")
        if fn is workflow_mod.insert_thread_session_activity:
            captured.append(arg)
            return 1
        if fn is workflow_mod.post_slack_thread_message_activity:
            return "1.0"
        return None

    monkeypatch.setattr(workflow_mod.workflow, "execute_activity", fake_execute_activity)

    async def _immediate_turn(session_id, since_seq):
        return ("turn text", since_seq)

    wf = SlackThreadAgentWorkflow()
    wf._resolve_turn = _immediate_turn
    wf._stop_requested = True

    params = SlackThreadAgentWorkflowParams(
        channel_slack_id="C123",
        channel_db_id=42,
        thread_ts="1700000000.000100",
        agent_id="agent-mention",
        first_message="hi",
        slack_user_id="U_STARTER",
        whagent_ui_public_url="https://ui",
    )
    asyncio.run(wf.run(params))

    assert len(captured) == 1
    assert captured[0].starter_slack_user_id == "U_STARTER"
    assert captured[0].whagent_agent_id == "agent-mention"


def test_roundup_thread_session_stores_neither_starter_nor_agent(
    sqlite_engine, monkeypatch
) -> None:
    _sqlite_channel(sqlite_engine, "C_ROUNDUP")
    now = datetime.datetime.now(datetime.UTC)
    monkeypatch.setattr(
        roundup_activity,
        "_load_channel_candidates",
        lambda _s, _c, _n: (
            [
                RoundupCandidate(
                    "spotify:1", "https://open.spotify.com/track/1", "U1", "new"
                )
            ],
            [
                RoundupCandidate(
                    "spotify:2", "https://open.spotify.com/track/2", "U2", "recent"
                )
            ],
            [
                RoundupCandidate(
                    "spotify:3", "https://open.spotify.com/track/3", "U3", "historical"
                )
            ],
            set(),
            {
                "spotify:1": SimpleNamespace(submission_date=now),
                "spotify:2": SimpleNamespace(submission_date=now),
                "spotify:3": SimpleNamespace(submission_date=now),
            },
            {},
        ),
    )
    monkeypatch.setattr(roundup_activity, "get_track_metadata_bulk", lambda *a, **k: {})
    monkeypatch.setattr(roundup_activity, "get_track_research_bulk", lambda *a, **k: {})
    monkeypatch.setattr(
        roundup_activity, "get_slack_user_display_names", lambda *a, **k: {}
    )

    class _FakeWhagent:
        def start_session(self, *, agent_id, first_turn, on_behalf_of):
            return SimpleNamespace(session_id="sess-roundup", state=1)

        def get_session(self, session_id):
            return SimpleNamespace(state=3)

        def latest_assistant_message(self, session_id):
            return ("Roundup text", 1)

    monkeypatch.setattr(roundup_activity, "get_whagent_client", lambda: _FakeWhagent())
    monkeypatch.setattr(
        roundup_activity,
        "slack_send_message",
        lambda *a, **k: SimpleNamespace(ts="1700000000.000900"),
    )

    outcome = asyncio.run(
        roundup_activity.build_and_post_roundup_activity(
            RoundupRunParams(
                channel="C_ROUNDUP", run_identity="run-starter-only", dry_run=False
            )
        )
    )

    assert outcome.status == "posted"
    with Session(sqlite_engine) as session:
        row = session.exec(
            select(SlackThreadSession).where(
                SlackThreadSession.whagent_session_id == "sess-roundup"
            )
        ).one()
    assert row.starter_slack_user_id is None
    assert row.whagent_agent_id is None

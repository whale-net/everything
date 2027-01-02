"""Starter/agent columns on thread sessions and starter_only on channel links."""

import os
from pathlib import Path

from alembic.script import ScriptDirectory

from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannelAgentLink,
    SlackThreadSession,
)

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

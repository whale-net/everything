"""End-to-end unit tests for WeeklyMusicRoundupWorkflow and build_and_post_roundup_activity."""

from __future__ import annotations

import asyncio
import datetime
from contextlib import contextmanager
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock

from friendly_computing_machine.src.friendly_computing_machine.music_metadata.curator import (
    RoundupCandidate,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.db.music_poll_activity import (
    get_music_poll_channels_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup import (
    activity as roundup_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup.activity import (
    RoundupRunOutcome,
    RoundupRunParams,
    build_and_post_roundup_activity,
    cutover_legacy_vote_schedule,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup.workflow import (
    WEEKLY_ROUNDUP_CRON,
    WeeklyMusicRoundupParams,
    WeeklyMusicRoundupWorkflow,
    run_roundup_for_channels,
)


def _fake_session_manager():
    fake_session = Mock()
    fake_session.exec.return_value.first.return_value = None

    @contextmanager
    def _cm():
        yield fake_session

    return _cm


def test_weekly_roundup_schedule_spec():
    wf = WeeklyMusicRoundupWorkflow()
    spec = wf.get_schedule_spec()
    assert WEEKLY_ROUNDUP_CRON == "0 18 * * SUN"
    assert spec.cron_expressions == ["0 18 * * SUN"]
    assert spec.time_zone_name == "UTC"


def test_run_roundup_for_channels_dry_run_and_fanout():
    calls = []

    async def fake_execute(act, *args):
        calls.append((act, args))
        if act is get_music_poll_channels_activity:
            return ["C1", "C2"]
        params = args[0]
        status = "dry_run" if params.dry_run else "posted"
        return RoundupRunOutcome(channel=params.channel, status=status)

    outcomes_all = asyncio.run(run_roundup_for_channels(fake_execute, "run-1", None))
    assert [o.channel for o in outcomes_all] == ["C1", "C2"]
    assert all(o.status == "posted" for o in outcomes_all)

    calls.clear()
    outcomes_one = asyncio.run(
        run_roundup_for_channels(
            fake_execute,
            "run-2",
            WeeklyMusicRoundupParams(channel="C1", dry_run=True),
        )
    )
    assert len(outcomes_one) == 1
    assert outcomes_one[0].channel == "C1"
    assert outcomes_one[0].status == "dry_run"
    assert calls[0][0] is build_and_post_roundup_activity
    assert calls[0][1][0] == RoundupRunParams(
        channel="C1", run_identity="run-2", dry_run=True
    )


def test_run_roundup_for_channels_clean_skip():
    async def fake_execute(act, *args):
        return RoundupRunOutcome(channel=args[0].channel, status="skipped")

    outcomes = asyncio.run(
        run_roundup_for_channels(
            fake_execute,
            "run-skip",
            WeeklyMusicRoundupParams(channel="C_SMALL", dry_run=False),
        )
    )
    assert outcomes == [RoundupRunOutcome(channel="C_SMALL", status="skipped")]


def test_build_and_post_roundup_skips_when_fewer_than_three_tracks(monkeypatch):
    monkeypatch.setattr(roundup_activity, "SessionManager", _fake_session_manager())
    monkeypatch.setattr(
        roundup_activity,
        "_load_channel_candidates",
        lambda _s, _c, _n: (
            [RoundupCandidate("spotify:1", "https://open.spotify.com/track/1", "U1", "new")],
            [RoundupCandidate("spotify:2", "https://open.spotify.com/track/2", "U2", "recent")],
            [],
            set(),
            {},
            {},
        ),
    )
    fake_send = Mock()
    monkeypatch.setattr(roundup_activity, "slack_send_message", fake_send)

    outcome = asyncio.run(
        build_and_post_roundup_activity(
            RoundupRunParams(channel="C_MUSIC", run_identity="r1", dry_run=False)
        )
    )
    assert outcome.status == "skipped"
    assert outcome.channel == "C_MUSIC"
    fake_send.assert_not_called()


def test_build_and_post_roundup_posts_nothing_on_whagent_error(monkeypatch):
    now = datetime.datetime.now(datetime.UTC)
    monkeypatch.setattr(roundup_activity, "SessionManager", _fake_session_manager())
    monkeypatch.setattr(
        roundup_activity,
        "_load_channel_candidates",
        lambda _s, _c, _n: (
            [RoundupCandidate("spotify:1", "https://open.spotify.com/track/1", "U1", "new")],
            [RoundupCandidate("spotify:2", "https://open.spotify.com/track/2", "U2", "recent")],
            [RoundupCandidate("spotify:3", "https://open.spotify.com/track/3", "U3", "historical")],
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
    monkeypatch.setattr(
        roundup_activity,
        "get_whagent_client",
        Mock(side_effect=RuntimeError("whagent down")),
    )
    fake_send = Mock()
    monkeypatch.setattr(roundup_activity, "slack_send_message", fake_send)

    outcome = asyncio.run(
        build_and_post_roundup_activity(
            RoundupRunParams(channel="C_MUSIC", run_identity="r2", dry_run=False)
        )
    )
    assert outcome.status == "error"
    assert "whagent" in (outcome.error or "")
    fake_send.assert_not_called()


def test_build_and_post_roundup_dry_run_applies_placeholders_without_posting(monkeypatch):
    now = datetime.datetime.now(datetime.UTC)
    monkeypatch.setattr(roundup_activity, "SessionManager", _fake_session_manager())
    monkeypatch.setattr(
        roundup_activity,
        "_load_channel_candidates",
        lambda _s, _c, _n: (
            [RoundupCandidate("spotify:1", "https://open.spotify.com/track/1", "U1", "new")],
            [RoundupCandidate("spotify:2", "https://open.spotify.com/track/2", "U2", "recent")],
            [RoundupCandidate("spotify:3", "https://open.spotify.com/track/3", "U3", "historical")],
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
        roundup_activity,
        "get_slack_user_display_names",
        lambda *a, **k: {"U1": "@Alice", "U2": "Bob", "U3": "Cara"},
    )

    class _FakeWhagent:
        def start_session(self, *, agent_id, first_turn, on_behalf_of):
            assert on_behalf_of is None
            return SimpleNamespace(session_id="sess-roundup-1", state=1)

        def get_session(self, session_id):
            return SimpleNamespace(state=3)

        def latest_assistant_message(self, session_id):
            return ("Roundup: {{MEMBER_1}} {{TRACK_URL_1}}", 7)

    monkeypatch.setattr(roundup_activity, "get_whagent_client", lambda: _FakeWhagent())
    fake_send = Mock()
    monkeypatch.setattr(roundup_activity, "slack_send_message", fake_send)

    outcome = asyncio.run(
        build_and_post_roundup_activity(
            RoundupRunParams(channel="C_MUSIC", run_identity="r3", dry_run=True)
        )
    )
    assert outcome.status == "dry_run"
    assert outcome.whagent_session_id == "sess-roundup-1"
    assert "Alice" in (outcome.text or "")
    assert "https://open.spotify.com/track/1" in (outcome.text or "")
    assert "@" not in (outcome.text or "")
    fake_send.assert_not_called()


def test_cutover_legacy_vote_schedule_deletes_handle():
    handle = Mock()
    handle.delete = AsyncMock()
    client = Mock()
    client.get_schedule_handle.return_value = handle

    asyncio.run(cutover_legacy_vote_schedule(client, "wf-schedule-fcm-prod-WeeklyMusicPollWorkflow"))

    client.get_schedule_handle.assert_called_once_with(
        "wf-schedule-fcm-prod-WeeklyMusicPollWorkflow"
    )
    handle.delete.assert_awaited_once()

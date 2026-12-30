"""Unit tests for `/whale-admin music` Block Kit handler and dispatch helpers."""

from unittest.mock import Mock

from friendly_computing_machine.src.friendly_computing_machine.bot import app as app_mod


class _FakeApp:
    """Stand-in for slack_bolt App so importing whale_admin does not call auth.test."""

    def __getattr__(self, _name):
        def _maybe(*a, **k):
            if len(a) == 1 and not k and callable(a[0]):
                return a[0]

            def deco(fn):
                return fn

            return deco

        return _maybe


app_mod._app_instance = _FakeApp()

from friendly_computing_machine.src.friendly_computing_machine.bot.handlers import (  # noqa: E402
    whale_admin,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal import (  # noqa: E402
    util as temporal_util,
)


def test_is_whale_admin_fails_closed_and_refuses_non_admins():
    assert whale_admin.is_whale_admin("U_ADMIN", admin_ids=frozenset()) is False
    assert whale_admin.is_whale_admin(None, admin_ids=frozenset({"U_ADMIN"})) is False
    assert whale_admin.is_whale_admin("U_OTHER", admin_ids=frozenset({"U_ADMIN"})) is False
    assert whale_admin.is_whale_admin("U_ADMIN", admin_ids=frozenset({"U_ADMIN"})) is True


def test_handle_whale_admin_command_emits_all_five_action_ids():
    respond = Mock()
    whale_admin.handle_whale_admin_command(
        user_id="U_ADMIN",
        channel_id="C_MUSIC",
        text="music",
        respond=respond,
        admin_ids=frozenset({"U_ADMIN"}),
    )

    respond.assert_called_once()
    kwargs = respond.call_args.kwargs
    assert kwargs["response_type"] == "ephemeral"
    action_ids = {
        el["action_id"]
        for block in kwargs["blocks"]
        if block.get("type") == "actions"
        for el in block.get("elements", [])
    }
    assert action_ids == {
        whale_admin.ACTION_PROCESS_POLL,
        whale_admin.ACTION_DRY_RUN_ROUNDUP,
        whale_admin.ACTION_POST_ROUNDUP,
        whale_admin.ACTION_RETRY_FAILED,
        whale_admin.ACTION_VIEW_STATUS,
    }


def test_dispatch_weekly_music_poll_uses_main_queue(monkeypatch):
    from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup.workflow import (
        WeeklyMusicRoundupParams,
        WeeklyMusicRoundupWorkflow,
    )

    fake_queue_name = Mock(return_value="fcm-test-main")
    fake_start = Mock()
    monkeypatch.setattr(temporal_util, "get_temporal_queue_name", fake_queue_name)
    monkeypatch.setattr(temporal_util, "start_workflow", fake_start)

    wf_id = whale_admin._dispatch_weekly_music_poll(
        channel_id="C_MUSIC", dry_run=True, user_id="U_ADMIN"
    )

    fake_queue_name.assert_called_once_with("main")
    fake_start.assert_called_once()
    assert fake_start.call_args.args[0] == WeeklyMusicRoundupWorkflow.run
    assert fake_start.call_args.args[1] == WeeklyMusicRoundupParams(
        channel="C_MUSIC", dry_run=True
    )
    assert fake_start.call_args.kwargs["task_queue"] == "fcm-test-main"
    assert wf_id == "whale-admin-music-dry-run-C_MUSIC"

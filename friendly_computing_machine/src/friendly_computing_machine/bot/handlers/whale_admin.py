"""Slack `/whale-admin music` Block Kit admin/debug menu (M11 MP3).

Gated strictly by FCM_ADMIN_SLACK_USER_IDS (empty/unset refuses all callers,
matching `/shitpost admin`). Debug actions route through the same idempotent
DAL/Temporal entrypoints as scheduled execution.
"""

from __future__ import annotations

import logging
from typing import Callable

from friendly_computing_machine.src.friendly_computing_machine.bot.app import app
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    list_failed_track_metadata,
    list_failed_track_research,
)
from friendly_computing_machine.src.friendly_computing_machine.shitposter_config import (
    load_admin_slack_user_ids,
)

logger = logging.getLogger(__name__)

_ADMIN_SLACK_USER_IDS: frozenset[str] = frozenset(load_admin_slack_user_ids())

ACTION_PROCESS_POLL = "whale_admin_music_process_poll"
ACTION_DRY_RUN_ROUNDUP = "whale_admin_music_dry_run_roundup"
ACTION_POST_ROUNDUP = "whale_admin_music_post_roundup"
ACTION_RETRY_FAILED = "whale_admin_music_retry_failed"
ACTION_VIEW_STATUS = "whale_admin_music_view_status"


def is_whale_admin(
    user_id: str | None, admin_ids: frozenset[str] | None = None
) -> bool:
    """Return True iff user_id is in the configured admin allowlist."""
    allowed = _ADMIN_SLACK_USER_IDS if admin_ids is None else admin_ids
    if not allowed or not user_id:
        return False
    return user_id in allowed


def build_music_admin_blocks(channel_id: str) -> list[dict]:
    """Build the Block Kit interactive menu for `/whale-admin music`."""
    return [
        {
            "type": "header",
            "text": {"type": "plain_text", "text": "Whale Admin — Music Poll"},
        },
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": (
                    f"Channel: <#{channel_id}>\n"
                    "Debug and operator controls for metadata ingestion, per-post "
                    "research, and the Sunday curator round-up."
                ),
            },
        },
        {
            "type": "actions",
            "block_id": "whale_admin_music_actions_primary",
            "elements": [
                {
                    "type": "button",
                    "text": {"type": "plain_text", "text": "Process & Research"},
                    "action_id": ACTION_PROCESS_POLL,
                    "value": channel_id,
                },
                {
                    "type": "button",
                    "text": {"type": "plain_text", "text": "Dry-Run Round-Up"},
                    "action_id": ACTION_DRY_RUN_ROUNDUP,
                    "value": channel_id,
                },
                {
                    "type": "button",
                    "text": {"type": "plain_text", "text": "Post Round-Up Now"},
                    "style": "primary",
                    "action_id": ACTION_POST_ROUNDUP,
                    "value": channel_id,
                    "confirm": {
                        "title": {"type": "plain_text", "text": "Post Sunday round-up?"},
                        "text": {
                            "type": "mrkdwn",
                            "text": f"This will post the round-up to <#{channel_id}> immediately.",
                        },
                        "confirm": {"type": "plain_text", "text": "Post now"},
                        "deny": {"type": "plain_text", "text": "Cancel"},
                    },
                },
            ],
        },
        {
            "type": "actions",
            "block_id": "whale_admin_music_actions_secondary",
            "elements": [
                {
                    "type": "button",
                    "text": {"type": "plain_text", "text": "Retry Failed Tracks"},
                    "action_id": ACTION_RETRY_FAILED,
                    "value": channel_id,
                },
                {
                    "type": "button",
                    "text": {"type": "plain_text", "text": "View Status / Failures"},
                    "action_id": ACTION_VIEW_STATUS,
                    "value": channel_id,
                },
            ],
        },
    ]


def handle_whale_admin_command(
    *,
    user_id: str | None,
    channel_id: str,
    text: str | None,
    respond: Callable[..., None],
    admin_ids: frozenset[str] | None = None,
) -> None:
    """Core logic for `/whale-admin <subcommand>` (easily unit-testable)."""
    if not is_whale_admin(user_id, admin_ids=admin_ids):
        logger.warning("refused /whale-admin for non-admin user_id=%s", user_id)
        respond(
            response_type="ephemeral",
            text="You are not authorized to use `/whale-admin`.",
        )
        return

    subcommand = (text or "").strip().lower().split()
    if not subcommand or subcommand[0] != "music":
        respond(
            response_type="ephemeral",
            text="Usage: `/whale-admin music` — opens the music poll admin menu.",
        )
        return

    respond(
        response_type="ephemeral",
        text="Whale Admin — Music Poll",
        blocks=build_music_admin_blocks(channel_id),
    )


def format_music_admin_status() -> str:
    """Summarize recent metadata and research failures for operators."""
    failed_meta = list_failed_track_metadata(limit=5)
    failed_research = list_failed_track_research(limit=5)
    lines = [
        "*Music Poll Status*",
        f"• Failed metadata fetches (recent): {len(failed_meta)}",
        f"• Failed research runs (recent): {len(failed_research)}",
    ]
    for row in failed_meta:
        lines.append(f"  - metadata `{row.song_identity}`: {row.fetch_error or 'error'}")
    for row in failed_research:
        lines.append(f"  - research `{row.song_identity}`: {row.error or 'error'}")
    return "\n".join(lines)


@app.command("/whale-admin")
def slack_whale_admin_command(ack, body, respond):
    ack()
    handle_whale_admin_command(
        user_id=body.get("user_id"),
        channel_id=body.get("channel_id", ""),
        text=body.get("text", ""),
        respond=respond,
    )


@app.action(ACTION_VIEW_STATUS)
def slack_whale_admin_view_status(ack, body, respond):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    try:
        respond(response_type="ephemeral", text=format_music_admin_status())
    except Exception:
        logger.exception("failed loading music admin status")
        respond(response_type="ephemeral", text="Failed loading music poll status.")


@app.action(ACTION_PROCESS_POLL)
def slack_whale_admin_process_poll(ack, body, respond):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    channel_id = (body.get("actions") or [{}])[0].get("value", "")
    try:
        from friendly_computing_machine.src.friendly_computing_machine.bot.task.musicpoll import (
            MusicPollProcessPoll,
        )

        status = MusicPollProcessPoll()._run()
        logger.info(
            "admin %s ran poll process & research for channel=%s status=%s",
            user_id,
            channel_id,
            status,
        )
        respond(
            response_type="ephemeral",
            text=(
                f"Finished poll processing and pending research for <#{channel_id}> "
                f"(status: `{status}`, triggered by `{user_id}`)."
            ),
        )
    except Exception:
        logger.exception(
            "failed running poll process & research for channel=%s", channel_id
        )
        respond(
            response_type="ephemeral",
            text=f"Failed running poll processing and pending research for <#{channel_id}>.",
        )


def _dispatch_weekly_music_poll(*, channel_id: str, dry_run: bool, user_id: str) -> str:
    """Dispatch WeeklyMusicRoundupWorkflow via the real Temporal entrypoint."""
    from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup.workflow import (
        WeeklyMusicRoundupParams,
        WeeklyMusicRoundupWorkflow,
    )
    from friendly_computing_machine.src.friendly_computing_machine.temporal.util import (
        get_temporal_queue_name,
        start_workflow,
    )

    mode = "dry-run" if dry_run else "post"
    wf_id = f"whale-admin-music-{mode}-{channel_id}"
    start_workflow(
        WeeklyMusicRoundupWorkflow.run,
        WeeklyMusicRoundupParams(channel=channel_id, dry_run=dry_run),
        id=wf_id,
        task_queue=get_temporal_queue_name("main"),
    )
    logger.info(
        "admin %s dispatched %s workflow_id=%s channel=%s",
        user_id,
        mode,
        wf_id,
        channel_id,
    )
    return wf_id


@app.action(ACTION_DRY_RUN_ROUNDUP)
def slack_whale_admin_dry_run_roundup(ack, body, respond):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    channel_id = (body.get("actions") or [{}])[0].get("value", "")
    try:
        wf_id = _dispatch_weekly_music_poll(
            channel_id=channel_id, dry_run=True, user_id=user_id
        )
        respond(
            response_type="ephemeral",
            text=f"Started dry-run round-up for <#{channel_id}> (`{wf_id}`, triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed dispatching dry-run round-up for %s", channel_id)
        respond(
            response_type="ephemeral",
            text=f"Failed starting dry-run round-up for <#{channel_id}>.",
        )


@app.action(ACTION_POST_ROUNDUP)
def slack_whale_admin_post_roundup(ack, body, respond):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    channel_id = (body.get("actions") or [{}])[0].get("value", "")
    try:
        wf_id = _dispatch_weekly_music_poll(
            channel_id=channel_id, dry_run=False, user_id=user_id
        )
        respond(
            response_type="ephemeral",
            text=f"Started immediate round-up post for <#{channel_id}> (`{wf_id}`, triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed dispatching immediate round-up for %s", channel_id)
        respond(
            response_type="ephemeral",
            text=f"Failed starting immediate round-up for <#{channel_id}>.",
        )


@app.action(ACTION_RETRY_FAILED)
def slack_whale_admin_retry_failed(ack, body, respond):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    channel_id = (body.get("actions") or [{}])[0].get("value", "")
    try:
        from friendly_computing_machine.src.friendly_computing_machine.music_metadata.pipeline import (
            ensure_track_metadata,
        )

        failed = list_failed_track_metadata(limit=10)
        for row in failed:
            ensure_track_metadata(row.canonical_url, force=True)
        logger.info(
            "admin %s retried %d failed metadata rows for channel=%s",
            user_id,
            len(failed),
            channel_id,
        )
        respond(
            response_type="ephemeral",
            text=f"Retried {len(failed)} failed metadata fetch(es) for <#{channel_id}> (triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed retrying failed metadata rows")
        respond(
            response_type="ephemeral",
            text="Failed retrying failed metadata rows.",
        )

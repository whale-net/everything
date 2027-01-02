"""Slack `/whale-admin music` Block Kit admin/debug menu (M11 MP3).

Gated strictly by FCM_ADMIN_SLACK_USER_IDS (empty/unset refuses all callers,
matching `/shitpost admin`). Debug actions route through the same idempotent
DAL/Temporal entrypoints as scheduled execution.
"""

from __future__ import annotations

import json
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
ACTION_BACKFILL = "whale_admin_music_backfill"
BACKFILL_LIMIT_BLOCK = "whale_admin_music_backfill_limit"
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


def build_music_admin_modal(channel_id: str, status: str | None = None) -> dict:
    """Build the Block Kit modal for `/whale-admin music`."""
    blocks: list[dict] = [
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": (
                    f"*Channel:* <#{channel_id}>\n"
                    "Debug and operator controls for metadata ingestion, per-post "
                    "research, and the Sunday curator round-up."
                ),
            },
        },
        {
            "type": "section",
            "text": {"type": "mrkdwn", "text": "*Backfill track count*"},
        },
        {
            "type": "actions",
            "block_id": BACKFILL_LIMIT_BLOCK,
            "elements": [
                {
                    "type": "static_select",
                    "action_id": "value",
                    "placeholder": {
                        "type": "plain_text",
                        "text": "Backfill track count",
                    },
                    "initial_option": {
                        "text": {"type": "plain_text", "text": "10 tracks"},
                        "value": "10",
                    },
                    "options": [
                        {
                            "text": {"type": "plain_text", "text": f"{n} tracks"},
                            "value": str(n),
                        }
                        for n in (5, 10, 25, 50)
                    ],
                }
            ],
        },
    ]
    if status:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": status},
            }
        )
    blocks.extend(
        [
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
                        "text": {"type": "plain_text", "text": "Backfill Research"},
                        "action_id": ACTION_BACKFILL,
                        "value": channel_id,
                    },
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
    )
    return {
        "type": "modal",
        "callback_id": "whale_admin_music_menu",
        "private_metadata": json.dumps({"channel_id": channel_id}),
        "title": {"type": "plain_text", "text": "Music Poll Admin"},
        "close": {"type": "plain_text", "text": "Close"},
        "blocks": blocks,
    }


def _modal_channel_id(body: dict) -> str | None:
    view = body.get("view") or {}
    raw = view.get("private_metadata")
    if not raw:
        return None
    try:
        return json.loads(raw).get("channel_id")
    except Exception:
        return None


def _reply_from_action(body: dict, client, respond, text: str) -> None:
    """Update the modal view when the action came from the admin modal."""
    view = body.get("view")
    channel_id = _modal_channel_id(body)
    if view is not None and channel_id is not None and client is not None:
        try:
            client.views_update(
                view_id=view["id"],
                hash=view.get("hash"),
                view=build_music_admin_modal(channel_id, status=text),
            )
            return
        except Exception:
            logger.exception("failed updating music admin modal")
    respond(response_type="ephemeral", text=text)


def handle_whale_admin_command(
    *,
    user_id: str | None,
    channel_id: str,
    text: str | None,
    respond: Callable[..., None],
    admin_ids: frozenset[str] | None = None,
    open_modal: Callable[[dict], None] | None = None,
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
            text=(
                "Usage: `/whale-admin music` — opens the music poll admin menu, "
                "or `/whale-admin music backfill <N>` to research closed-poll tracks."
            ),
        )
        return

    if len(subcommand) >= 2 and subcommand[1] == "backfill":
        if len(subcommand) != 3 or not subcommand[2].isdigit() or int(subcommand[2]) < 1:
            respond(
                response_type="ephemeral",
                text="Usage: `/whale-admin music backfill <N>` (N = tracks, positive integer).",
            )
            return
        limit = int(subcommand[2])
        try:
            wf_id = _dispatch_music_backfill(
                channel_id=channel_id, limit=limit, user_id=user_id
            )
        except Exception:
            logger.exception("failed dispatching music backfill for %s", channel_id)
            respond(
                response_type="ephemeral",
                text=f"Failed starting music backfill for <#{channel_id}>.",
            )
            return
        respond(
            response_type="ephemeral",
            text=(
                f"Started music backfill for <#{channel_id}> (limit {limit}, "
                f"`{wf_id}`, triggered by `{user_id}`)."
            ),
        )
        return

    view = build_music_admin_modal(channel_id)
    if open_modal is not None:
        try:
            open_modal(view)
        except Exception:
            logger.exception("failed opening music admin modal")
            respond(
                response_type="ephemeral",
                text="Failed to open the Whale Admin music menu.",
            )
        return
    respond(
        response_type="ephemeral",
        text="Whale Admin — Music Poll",
        blocks=view["blocks"],
    )


def _dispatch_music_backfill(*, channel_id: str, limit: int, user_id: str) -> str:
    """Dispatch MusicBackfillWorkflow via the real Temporal entrypoint."""
    import uuid

    from friendly_computing_machine.src.friendly_computing_machine.temporal.music_backfill.workflow import (
        MusicBackfillParams,
        MusicBackfillWorkflow,
    )
    from friendly_computing_machine.src.friendly_computing_machine.temporal.util import (
        get_temporal_queue_name,
        start_workflow,
    )

    wf_id = f"whale-admin-music-backfill-{channel_id}-{uuid.uuid4().hex[:8]}"
    start_workflow(
        MusicBackfillWorkflow.run,
        MusicBackfillParams(channel=channel_id or None, limit=limit),
        id=wf_id,
        task_queue=get_temporal_queue_name("main"),
    )
    logger.info(
        "admin %s dispatched music backfill workflow_id=%s channel=%s limit=%s",
        user_id,
        wf_id,
        channel_id,
        limit,
    )
    return wf_id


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
def slack_whale_admin_command(ack, body, respond, client):
    ack()
    handle_whale_admin_command(
        user_id=body.get("user_id"),
        channel_id=body.get("channel_id", ""),
        text=body.get("text", ""),
        respond=respond,
        open_modal=lambda view: client.views_open(
            trigger_id=body["trigger_id"], view=view
        ),
    )


def _backfill_limit_from_body(body: dict, default: int = 10) -> int:
    try:
        raw = body["view"]["state"]["values"][BACKFILL_LIMIT_BLOCK]["value"][
            "selected_option"
        ]["value"]
    except (KeyError, TypeError):
        return default
    try:
        n = int(str(raw).strip())
    except (TypeError, ValueError):
        return default
    return n if n > 0 else default


@app.action(ACTION_BACKFILL)
def slack_whale_admin_backfill(ack, body, respond, client):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    channel_id = (body.get("actions") or [{}])[0].get("value", "")
    limit = _backfill_limit_from_body(body)
    try:
        wf_id = _dispatch_music_backfill(
            channel_id=channel_id, limit=limit, user_id=user_id
        )
        _reply_from_action(
            body,
            client,
            respond,
            f"Started music backfill for <#{channel_id}> (limit {limit}, "
            f"`{wf_id}`, triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed dispatching music backfill for %s", channel_id)
        _reply_from_action(
            body,
            client,
            respond,
            f"Failed starting music backfill for <#{channel_id}>.",
        )


@app.action(ACTION_VIEW_STATUS)
def slack_whale_admin_view_status(ack, body, respond, client):
    ack()
    user_id = (body.get("user") or {}).get("id")
    if not is_whale_admin(user_id):
        respond(response_type="ephemeral", text="Unauthorized.")
        return
    try:
        text = format_music_admin_status()
    except Exception:
        logger.exception("failed loading music admin status")
        text = "Failed loading music poll status."
    _reply_from_action(body, client, respond, text)


@app.action(ACTION_PROCESS_POLL)
def slack_whale_admin_process_poll(ack, body, respond, client):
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
        _reply_from_action(
            body,
            client,
            respond,
            f"Finished poll processing and pending research for <#{channel_id}> "
            f"(status: `{status}`, triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception(
            "failed running poll process & research for channel=%s", channel_id
        )
        _reply_from_action(
            body,
            client,
            respond,
            f"Failed running poll processing and pending research for <#{channel_id}>.",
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
def slack_whale_admin_dry_run_roundup(ack, body, respond, client):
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
        _reply_from_action(
            body,
            client,
            respond,
            f"Started dry-run round-up for <#{channel_id}> (`{wf_id}`, triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed dispatching dry-run round-up for %s", channel_id)
        _reply_from_action(
            body,
            client,
            respond,
            f"Failed starting dry-run round-up for <#{channel_id}>.",
        )


@app.action(ACTION_POST_ROUNDUP)
def slack_whale_admin_post_roundup(ack, body, respond, client):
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
        _reply_from_action(
            body,
            client,
            respond,
            f"Started immediate round-up post for <#{channel_id}> (`{wf_id}`, triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed dispatching immediate round-up for %s", channel_id)
        _reply_from_action(
            body,
            client,
            respond,
            f"Failed starting immediate round-up for <#{channel_id}>.",
        )


@app.action(ACTION_RETRY_FAILED)
def slack_whale_admin_retry_failed(ack, body, respond, client):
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
        _reply_from_action(
            body,
            client,
            respond,
            f"Retried {len(failed)} failed metadata fetch(es) for <#{channel_id}> (triggered by `{user_id}`).",
        )
    except Exception:
        logger.exception("failed retrying failed metadata rows")
        _reply_from_action(
            body, client, respond, "Failed retrying failed metadata rows."
        )

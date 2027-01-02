"""Ping queue tick activity: refresh open queues, expire due ones."""

import asyncio
import concurrent.futures
import datetime
import logging

from temporalio import activity

from friendly_computing_machine.src.friendly_computing_machine.bot.app import (
    get_slack_web_client,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    close_queue,
    list_due_eta_signups,
    list_open_queues,
    mark_eta_pinged,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_edit_dal import (
    list_due_redraws,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_message_edits import (
    redraw_queue_message,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    render_eta_ping_blocks,
    render_eta_ping_message,
)

logger = logging.getLogger(__name__)

DUE_REDRAW_MAX_WORKERS = 16
# Leaves headroom inside the workflow's 45s start-to-close timeout.
DUE_REDRAW_RUN_BUDGET_SECONDS = 30.0


def _as_aware(when):
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def tick_ping_queues(client, now, session=None):
    """Close expired queues, then redraw each open queue's message."""
    for queue in list_open_queues(session=session):
        # One failing queue must not stop the others from re-rendering this tick.
        try:
            past_close = not (_as_aware(queue.close_at) > _as_aware(now))
            if past_close:
                close_queue(queue.id, "expired", None, now, session=session)
            queue_client = (
                client
                if client is not None
                else get_slack_web_client(queue.slack_team_id)
            )
            redraw_queue_message(
                queue.id, queue_client, force=True, wait_seconds=0, now=now
            )
        except Exception:
            logger.exception("ping queue %s tick failed; continuing with other queues", queue.id)

    for signup, queue in list_due_eta_signups(now, session=session):
        try:
            if queue.slack_message_ts is None:
                logger.warning("eta ping for queue %s has no message to reply to", queue.id)
                continue
            queue_client = (
                client
                if client is not None
                else get_slack_web_client(queue.slack_team_id)
            )
            if queue_client is None:
                logger.warning(
                    "skipping eta ping signup %s: no active Slack client for team_id=%s",
                    signup.id,
                    queue.slack_team_id,
                )
                continue
            if not mark_eta_pinged(signup.id, now, session=session):
                continue
            post_kwargs = {
                "channel": queue.slack_channel_id,
                "thread_ts": queue.slack_message_ts,
                "text": render_eta_ping_message(signup, queue),
            }
            if getattr(signup, "eta_note_plain", False) and getattr(
                signup, "eta_note", None
            ):
                post_kwargs["blocks"] = render_eta_ping_blocks(signup, queue)
                post_kwargs["unfurl_links"] = False
                post_kwargs["unfurl_media"] = False
            queue_client.chat_postMessage(**post_kwargs)
        except Exception:
            logger.exception(
                "eta ping for signup %s on queue %s failed; continuing",
                signup.id,
                queue.id,
            )


@activity.defn
async def tick_ping_queues_activity(now: datetime.datetime) -> None:
    tick_ping_queues(None, now)


def _redraw_due_queue(queue, client, now: datetime.datetime) -> None:
    try:
        queue_client = (
            client if client is not None else get_slack_web_client(queue.slack_team_id)
        )
        redraw_queue_message(
            queue.id, queue_client, force=True, wait_seconds=0, now=now
        )
    except Exception:
        logger.exception(
            "ping queue %s due redraw failed; continuing with other queues", queue.id
        )


def redraw_due_queue_messages(
    client, now: datetime.datetime, session=None
) -> None:
    """Redraw every queue due at now concurrently, bounded by a run budget."""
    queues = list_due_redraws(now, session=session)
    if not queues:
        return
    # Runs concurrently so one slow queue does not hold up the rest.
    pool = concurrent.futures.ThreadPoolExecutor(
        max_workers=min(DUE_REDRAW_MAX_WORKERS, len(queues))
    )
    try:
        futures = [
            pool.submit(_redraw_due_queue, queue, client, now) for queue in queues
        ]
        _done, not_done = concurrent.futures.wait(
            futures, timeout=DUE_REDRAW_RUN_BUDGET_SECONDS
        )
        for future in not_done:
            future.cancel()
    finally:
        # Do not wait for a straggler past the budget; its edit times out on its own.
        pool.shutdown(wait=False, cancel_futures=True)


@activity.defn
async def run_due_queue_redraws_activity(now: datetime.datetime) -> None:
    await asyncio.to_thread(redraw_due_queue_messages, None, now)

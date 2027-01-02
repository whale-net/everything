"""One shared place for ordered, rate-aware ping queue message edits.

Callers only say "redraw this queue"; this module owns ordering, Retry-After
waits, correction after an unknown result and the final redraw after closing.
The ping package must not import the bot package.
"""

import datetime
import logging
import time
from collections.abc import Callable
from email.utils import parsedate_to_datetime
from enum import StrEnum
from typing import Any

from slack_sdk import WebClient
from slack_sdk.errors import SlackApiError

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    get_queue_snapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_edit_dal import (
    begin_edit,
    finish_edit,
    get_edit_state,
    list_due_redraws,
    record_gave_up,
    set_workspace_wait,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueMessageEditOutcome,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    render_queue_blocks,
    render_queue_text,
)

logger = logging.getLogger(__name__)

ClientForTeam = Callable[[str], Any]

# Each edit gets its own short-timeout client with no automatic retries.
EDIT_TIMEOUT_SECONDS = 10
DEFAULT_RETRY_AFTER_SECONDS = 60
WAIT_POLL_SECONDS = 0.2
MAX_REDRAW_ATTEMPTS = 4

_ACCEPTED = PingQueueMessageEditOutcome.ACCEPTED
_REFUSED = PingQueueMessageEditOutcome.REFUSED
_UNKNOWN = PingQueueMessageEditOutcome.UNKNOWN


class RedrawResult(StrEnum):
    UPDATED = "updated"
    PENDING = "pending"
    GAVE_UP = "gave_up"
    NOT_POSTED = "not_posted"


def _utc_now() -> datetime.datetime:
    return datetime.datetime.now(datetime.UTC)


_monotonic = time.monotonic
_sleep = time.sleep


class _NoSlackClient(Exception):
    """The workspace has no installed Slack client to edit with."""


def _edit_client(client: Any) -> Any:
    """A one-edit WebClient with a short timeout and no retries; other clients pass through."""
    if client is None:
        raise _NoSlackClient()
    if isinstance(client, WebClient):
        return WebClient(
            token=client.token, timeout=EDIT_TIMEOUT_SECONDS, retry_handlers=[]
        )
    return client


def _retry_after_seconds(response: Any) -> int:
    headers = getattr(response, "headers", None) or {}
    raw = None
    if headers:
        for key in ("Retry-After", "retry-after"):
            value = headers.get(key)
            if value is not None:
                raw = value[0] if isinstance(value, list) and value else value
                break
    if raw is None:
        return DEFAULT_RETRY_AFTER_SECONDS
    try:
        return max(0, int(float(raw)))
    except (TypeError, ValueError):
        pass
    try:
        when = parsedate_to_datetime(str(raw))
    except (TypeError, ValueError):
        return DEFAULT_RETRY_AFTER_SECONDS
    if when.tzinfo is None:
        when = when.replace(tzinfo=datetime.UTC)
    return max(0, int((when - _utc_now()).total_seconds()))


def _response_error(response: Any) -> str | None:
    data = getattr(response, "data", None)
    if isinstance(data, dict):
        error = data.get("error")
        if error:
            return str(error)
    return None


def _classify_edit_error(
    exc: BaseException,
) -> tuple[PingQueueMessageEditOutcome, int | None, str]:
    """(outcome, retry_after_seconds, reason) for a failed chat.update."""
    if isinstance(exc, _NoSlackClient):
        return _REFUSED, None, "no_slack_client"
    response = getattr(exc, "response", None)
    status = getattr(response, "status_code", None)
    if status == 429:
        return _REFUSED, _retry_after_seconds(response), "rate_limited"
    if isinstance(exc, SlackApiError):
        if status is not None and status >= 500:
            return _UNKNOWN, None, f"http_{status}"
        if status is not None and status != 200:
            return _REFUSED, None, f"http_{status}"
        return _REFUSED, None, _response_error(response) or "slack_error"
    return _UNKNOWN, None, type(exc).__name__


def _give_up(queue: PingQueue, now: datetime.datetime | None = None) -> RedrawResult:
    logger.error(
        "ping queue %s message edit gave up: reason=closed_refused_for_an_hour",
        queue.id,
    )
    record_gave_up(queue.id, now=now)
    return RedrawResult.GAVE_UP


def _failed_result(
    edit_id: int,
    queue: PingQueue,
    outcome: PingQueueMessageEditOutcome,
    reason: str,
    now: datetime.datetime | None = None,
) -> RedrawResult:
    finish_edit(edit_id, outcome, now=now)
    logger.warning(
        "ping queue %s message edit failed: team=%s reason=%s",
        queue.id,
        queue.slack_team_id,
        reason,
    )
    state = get_edit_state(queue.id, now=now)
    if state is not None and state.given_up:
        return _give_up(state.queue, now=now)
    return RedrawResult.PENDING


def _send_edit(
    queue_id: int,
    edit_id: int,
    client: Any,
    now: datetime.datetime | None = None,
) -> RedrawResult | None:
    """Draw the record as it stands now and send it; None once accepted."""
    snapshot = get_queue_snapshot(queue_id)
    if snapshot is None or snapshot.queue.slack_message_ts is None:
        finish_edit(edit_id, _REFUSED, now=now)
        logger.warning(
            "ping queue %s message edit failed: reason=not_posted", queue_id
        )
        return RedrawResult.NOT_POSTED
    queue = snapshot.queue
    version = queue.redraw_version
    rendered_at = now if now is not None else _utc_now()
    try:
        _edit_client(client).chat_update(
            channel=queue.slack_channel_id,
            ts=queue.slack_message_ts,
            text=render_queue_text(snapshot, rendered_at),
            blocks=render_queue_blocks(snapshot, rendered_at),
        )
    except Exception as exc:
        outcome, retry_after, reason = _classify_edit_error(exc)
        if retry_after is not None:
            base = now if now is not None else _utc_now()
            set_workspace_wait(
                queue.slack_team_id,
                base + datetime.timedelta(seconds=retry_after),
            )
        return _failed_result(edit_id, queue, outcome, reason, now=now)
    finish_edit(edit_id, _ACCEPTED, drawn_version=version, now=now)
    return None


def redraw_queue_message(
    queue_id: int,
    client: Any,
    *,
    force: bool = False,
    wait_seconds: float = 0,
    now: datetime.datetime | None = None,
) -> RedrawResult:
    """Edit the queue's Slack message, drawing from the record after claiming the edit.

    `now` overrides the database clock for the decisions taken here (tests).
    """
    deadline = _monotonic() + max(0.0, float(wait_seconds or 0))
    pending_force = force
    for _ in range(MAX_REDRAW_ATTEMPTS):
        while True:
            state = get_edit_state(queue_id, now=now)
            if state is None or state.queue.slack_message_ts is None:
                return RedrawResult.NOT_POSTED
            if state.waiting:
                return RedrawResult.PENDING
            if state.given_up:
                return _give_up(state.queue, now=now)
            if not state.running:
                break
            if _monotonic() >= deadline:
                return RedrawResult.PENDING
            _sleep(WAIT_POLL_SECONDS)
        if state.up_to_date and not pending_force:
            return RedrawResult.UPDATED
        edit = begin_edit(queue_id, now=now)
        if edit is None:
            if _monotonic() >= deadline:
                return RedrawResult.PENDING
            _sleep(WAIT_POLL_SECONDS)
            continue
        result = _send_edit(queue_id, edit.id, client, now=now)
        if result is not None:
            return result
        pending_force = False
        after = get_edit_state(queue_id, now=now)
        if after is None or after.up_to_date or after.running:
            return RedrawResult.UPDATED
        # The record moved on while this edit was in flight; draw again.
    return RedrawResult.UPDATED


def run_due_queue_redraws(
    client_for_team: ClientForTeam,
    now: datetime.datetime,
) -> None:
    """Redraw every queue due at now; one failing queue does not stop the rest."""
    for queue in list_due_redraws(now):
        try:
            client = client_for_team(queue.slack_team_id)
            redraw_queue_message(queue.id, client, force=True, now=now)
        except Exception:
            logger.exception(
                "ping queue %s due redraw failed; continuing with other queues",
                queue.id,
            )

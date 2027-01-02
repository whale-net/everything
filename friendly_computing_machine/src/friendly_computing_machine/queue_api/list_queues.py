"""Lists the queues a person could join.

Reads only: listing never closes overdue queues and never writes a row.
Visibility comes from ping.queue_access.check_visibility; this module does not
reimplement it.

Outcome body shapes (JSON, passed through by the Go tool as its text):
- success: ``{"code": "ok", "items": [...], "message": "..."}`` where
  ``message`` is present only for the empty-list sentence and/or the general
  "Slack could not be checked" sentence.
- unlinked: ``{"code": "not_linked", "message": "..."}`` (never an empty list).
"""

import datetime
import logging
import time
from collections.abc import Callable, Sequence
from typing import Any, Optional

from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
    get_queue_snapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_dal import (
    get_slack_channel,
    get_slack_user_display_names,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import PingQueue
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackKeycloakIdentity,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_access import (
    check_visibility,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_reference import (
    make_queue_reference,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    _spots_text,
    minutes_left,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.person import (
    ToolOutcome,
    require_linked,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.user_text import (
    user_text,
)

logger = logging.getLogger(__name__)

# The one general sentence added when any Slack membership check failed.
SLACK_UNCHECKED_SENTENCE = (
    "Slack could not be checked, so this list may be incomplete."
)
# The sentence on an empty list, distinct from an error.
NO_QUEUES_SENTENCE = "There are no queues you can join right now."

UNKNOWN_PERSON = "unknown person"
UNKNOWN_CHANNEL = "unknown channel"

# Slack membership checks stop after this, leaving time for the rest of the
# 10-second call (and inside the Go client's shorter timeout).
SLACK_CHECK_BUDGET_SECONDS = 4.0

ANSWER_JOINED = "joined"
ANSWER_DECLINED = "declined"
ANSWER_LATE_INTEREST = "late_interest"
ANSWER_NONE = "none"


def _as_aware(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _no_slack_client(_team_id: str) -> None:
    return None


def _minutes_until(when: datetime.datetime, now: datetime.datetime) -> int:
    seconds = (_as_aware(when) - _as_aware(now)).total_seconds()
    return max(0, int(seconds / 60 + 0.5))


def _eligible_before_visibility(queue: PingQueue, now: datetime.datetime) -> bool:
    """Posted, not past close time, and either open or closed as full."""
    if not queue.slack_message_ts:
        return False
    if _as_aware(queue.close_at) <= _as_aware(now):
        return False
    if queue.closed_at is not None and queue.close_reason != "full":
        return False
    return True


def _answer_for(
    user_id: str,
    joined: set[str],
    declined: set[str],
    late_interest: set[str],
) -> str:
    if user_id in joined:
        return ANSWER_JOINED
    if user_id in declined:
        return ANSWER_DECLINED
    if user_id in late_interest:
        return ANSWER_LATE_INTEREST
    return ANSWER_NONE


def _entry(
    snapshot: PingQueueSnapshot,
    visible_user_ids: Sequence[str],
    identities: Sequence[SlackKeycloakIdentity],
    names: dict[str, str],
    channel_name: str | None,
    now: datetime.datetime,
) -> dict[str, Any]:
    queue = snapshot.queue
    signups = snapshot.signups

    def _name(user_id: str) -> str:
        return names.get(user_id) or UNKNOWN_PERSON

    coming = [
        {
            "display_name": user_text(_name(s.slack_user_id)),
            "minutes_until_arrival": (
                _minutes_until(s.eta_at, now) if s.eta_at is not None else None
            ),
            "note": user_text(s.eta_note),
        }
        for s in signups
    ]

    joined = {s.slack_user_id for s in signups}
    declined = {d.slack_user_id for d in snapshot.declines}
    late = {m.slack_user_id for m in snapshot.late_interests}

    if len(visible_user_ids) == 1:
        user_id = visible_user_ids[0]
        reference = make_queue_reference(queue.id, queue.slack_team_id, user_id)
        your_answer: Any = _answer_for(user_id, joined, declined, late)
    else:
        reference = make_queue_reference(queue.id)
        your_answer = [
            {
                "display_name": user_text(_name(user_id)),
                "answer": _answer_for(user_id, joined, declined, late),
            }
            for user_id in visible_user_ids
        ]

    if queue.capacity is None:
        places_left: int | str = "no limit"
    else:
        places_left = max(0, queue.capacity - len(signups))

    linked_user_ids = {
        i.slack_user_id for i in identities if i.slack_team_id == queue.slack_team_id
    }
    opener_takes_no_places = (
        queue.capacity is not None
        and queue.creator_slack_user_id in linked_user_ids
    )

    return {
        "reference": reference,
        "title": user_text(queue.title if queue.title else None),
        "channel_name": user_text(channel_name or UNKNOWN_CHANNEL),
        "opened_by": user_text(_name(queue.creator_slack_user_id)),
        "coming": coming,
        "places_left": places_left,
        "spots_text": _spots_text(queue, len(signups)),
        "minutes_until_close": minutes_left(queue, now),
        "your_answer": your_answer,
        "opener_takes_no_places": opener_takes_no_places,
    }


def _build_body(
    snapshots: Sequence[PingQueueSnapshot],
    identities: Sequence[SlackKeycloakIdentity],
    visibility: Any,
    session: Optional[Session],
    now: datetime.datetime,
) -> dict[str, Any]:
    included: list[tuple[PingQueueSnapshot, list[str]]] = []
    for snap in snapshots:
        visible = sorted(visibility.visible_user_ids.get(snap.queue.id, frozenset()))
        if visible:
            included.append((snap, visible))

    user_ids: set[str] = set()
    channel_keys: set[tuple[str, str]] = set()
    for snap, visible in included:
        user_ids.add(snap.queue.creator_slack_user_id)
        user_ids.update(s.slack_user_id for s in snap.signups)
        user_ids.update(visible)
        channel_keys.add((snap.queue.slack_team_id, snap.queue.slack_channel_id))

    with SessionManager(session) as db:
        names = (
            get_slack_user_display_names(user_ids, session=db) if user_ids else {}
        )
        channel_names: dict[tuple[str, str], str | None] = {}
        for team_id, channel_id in sorted(channel_keys):
            channel = get_slack_channel(
                slack_channel_slack_id=channel_id,
                slack_team_slack_id=team_id,
                session=db,
            )
            channel_names[(team_id, channel_id)] = channel.name if channel else None

    items = [
        _entry(
            snap,
            visible,
            identities,
            names,
            channel_names.get((snap.queue.slack_team_id, snap.queue.slack_channel_id)),
            now,
        )
        for snap, visible in included
    ]

    sentences: list[str] = []
    if not items:
        sentences.append(NO_QUEUES_SENTENCE)
    if visibility.slack_check_failed:
        sentences.append(SLACK_UNCHECKED_SENTENCE)

    body: dict[str, Any] = {"code": "ok", "items": items}
    if sentences:
        body["message"] = " ".join(sentences)
    return body


def list_queues(
    person: ActingPerson,
    config: QueueApiConfig,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
    session: Optional[Session] = None,
    now: Any = None,
) -> dict[str, Any]:
    """Return the JSON body for GET /internal/queue/v1/queues.

    Each entry carries a queue reference, user_text-marked title, channel,
    opener, who is coming and notes, places left, minutes until close and the
    person's own answer. See the task's Requirements for every rule.
    """
    # Looked up on every call, so linking mid-session works on the next call.
    identities = require_linked(person, config, session=session)
    if isinstance(identities, ToolOutcome):
        return {"code": identities.code, "message": identities.text}

    current = _as_aware(now) if now is not None else datetime.datetime.now(datetime.UTC)

    with SessionManager(session) as db:
        queues = list(
            db.exec(select(PingQueue).order_by(PingQueue.id)).all()
        )
        snapshots: list[PingQueueSnapshot] = []
        for queue in queues:
            if not _eligible_before_visibility(queue, current):
                continue
            snap = get_queue_snapshot(queue.id, session=db)
            if snap is None:
                continue
            if queue.closed_at is not None:
                # closed as full: list only when a linked user holds a place
                team_users = {
                    i.slack_user_id
                    for i in identities
                    if i.slack_team_id == queue.slack_team_id
                }
                if not any(s.slack_user_id in team_users for s in snap.signups):
                    continue
            snapshots.append(snap)
        if session is None:
            db.expunge_all()

    provider = client_for_team or _no_slack_client
    deadline = time.monotonic() + SLACK_CHECK_BUDGET_SECONDS
    visibility = check_visibility(snapshots, identities, provider, deadline)
    return _build_body(snapshots, identities, visibility, session, current)

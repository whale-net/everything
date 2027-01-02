"""Agent join and decline for a queue: request bodies, outcome codes and text.

Routes are POST /internal/queue/v1/queues/join and /queues/decline, behind the
service credential and the verified acting person. The person comes only from
the verified identity headers, never from the body.
"""

import datetime
import hashlib
import json
import logging
import time
from dataclasses import dataclass
from typing import Any, Callable, Optional

from opentelemetry import trace
from pydantic import BaseModel, ConfigDict, ValidationError, field_validator
from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
    get_queue_snapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.queue_answer_dal import (
    DECLINE_TOOL,
    JOIN_TOOL,
    AnswerCode,
    AnswerResult,
    agent_decline,
    agent_join,
    lookup_answer,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_dal import (
    get_slack_user_display_names,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.answer_limits import (
    Arrival,
    ArrivalRefused,
    validate_arrival,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_access import (
    NOT_FOUND_TEXT,
    ChooseSlackUser,
    Resolved,
    resolve_reference,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_full_reply import (
    post_queue_full_reply,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_message_edits import (
    RedrawResult,
    redraw_queue_message,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_reference import (
    make_queue_reference,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
    INVALID_INPUT,
    QueueApiRefused,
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

# Codes that are not an AnswerCode from the DAL.
QUEUE_NOT_FOUND = "queue_not_found"
WHICH_PERSON = "which_person"

UNKNOWN_PERSON = "unknown person"

# Budgets from the start of one queue API call, inside the Go tool's shorter timeout.
TOTAL_BUDGET_SECONDS = 5.0
VISIBILITY_BUDGET_SECONDS = 2.5
RECORD_BUDGET_SECONDS = 4.0
MAX_REDRAW_WAIT_SECONDS = 4.0

# Fixed sentences for outcomes the DAL or reference resolver reports as codes.
QUEUE_FULL_TEXT = "This queue is already full."
QUEUE_CLOSED_TEXT = (
    "This queue is already closed. "
    'Slack\'s "Late reply, interested" button still works to register interest.'
)
OPENER_TAKES_NO_PLACE_TEXT = (
    "As the creator, you don't take one of the limited places in this queue."
)
ALREADY_JOINED_TEXT = (
    "You're already in this queue, and no new arrival time was given."
)
ALREADY_DECLINED_TEXT = "You're already listed as unable to make it."
TOO_LATE_OPEN_TEXT = (
    "You joined this limited queue more than 15 minutes ago, so you still hold "
    'your place. Slack\'s "Can\'t make it" button still works.'
)
TOO_LATE_CLOSED_FULL_TEXT = (
    "You joined this limited queue more than 15 minutes ago, so you still hold "
    "your place. Tell the channel if you can't make it."
)
KEY_REUSED_TEXT = (
    "This repeat-safe key was already used for a different call; nothing was written."
)
UNCONFIRMED_TEXT = (
    "An answer may or may not have been recorded; list the queues before telling "
    "the person anything or trying again. If they cannot be read, or the queue is "
    "not shown, do not try again: say it cannot be confirmed and to check the "
    "queue's Slack message."
)
VISIBLE_SENTENCE = "The answer and note are visible to everyone in the channel."
CATCH_UP_SENTENCE = "The queue message will catch up."
WHICH_PERSON_TEXT = (
    "More than one of your Slack accounts can see this queue; choose one by "
    "reference and try again."
)


class JoinRequest(BaseModel):
    """Body for POST /queues/join: a queue reference, a key and optional arrival."""

    model_config = ConfigDict(extra="forbid")

    queue: str
    idempotency_key: str
    # Kept uncoerced so the arrival and note limits judge the real value.
    arrival_minutes: Any = None
    note: str | None = None

    @field_validator("idempotency_key")
    @classmethod
    def _key_not_blank(cls, value: str) -> str:
        if not value.strip():
            raise ValueError("idempotency_key must not be blank")
        return value


class DeclineRequest(BaseModel):
    """Body for POST /queues/decline: a queue reference and a key."""

    model_config = ConfigDict(extra="forbid")

    queue: str
    idempotency_key: str

    @field_validator("idempotency_key")
    @classmethod
    def _key_not_blank(cls, value: str) -> str:
        if not value.strip():
            raise ValueError("idempotency_key must not be blank")
        return value


@dataclass(frozen=True)
class WhichPersonChoice:
    """One of the person's Slack users who may answer, as a reference and name."""

    reference: str
    display_name: str


def _validate(model: type[BaseModel], raw: Any) -> Any:
    if not isinstance(raw, dict):
        raise QueueApiRefused(400, INVALID_INPUT)
    try:
        return model.model_validate(raw)
    except ValidationError:
        raise QueueApiRefused(400, INVALID_INPUT)


def parse_join_body(raw: Any) -> JoinRequest:
    """Validate a join body; unknown extra fields are refused as invalid_input."""
    return _validate(JoinRequest, raw)


def parse_decline_body(raw: Any) -> DeclineRequest:
    """Validate a decline body; unknown extra fields are refused as invalid_input."""
    return _validate(DeclineRequest, raw)


def _inputs_hash(
    tool: str,
    *,
    queue: str,
    arrival_minutes: int | None = None,
    note: str | None = None,
) -> str:
    """Stable hash of the cleaned request inputs, excluding the key itself."""
    payload = {
        "tool": tool,
        "queue": queue,
        "arrival_minutes": arrival_minutes,
        "note": note,
    }
    encoded = json.dumps(
        payload, sort_keys=True, separators=(",", ":"), ensure_ascii=False
    )
    return hashlib.sha256(encoded.encode("utf-8")).hexdigest()


def _as_aware(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _reference_now(now: Any) -> datetime.datetime:
    if isinstance(now, datetime.datetime):
        return _as_aware(now)
    return datetime.datetime.now(datetime.UTC)


def _minutes_until(when: datetime.datetime, now: datetime.datetime) -> int:
    seconds = (_as_aware(when) - _as_aware(now)).total_seconds()
    return max(0, int(seconds / 60 + 0.5))


def _slack_client(
    provider: Optional[Callable[[str], object | None]], team_id: str
) -> object | None:
    if provider is None:
        return None
    try:
        return provider(team_id)
    except Exception as exc:
        logger.warning(
            "queue answer slack client lookup failed: team=%s reason=%s",
            team_id,
            type(exc).__name__,
        )
        return None


def _redraw_wait_seconds(started: float) -> float:
    remaining = TOTAL_BUDGET_SECONDS - (time.monotonic() - started)
    return max(0.0, min(MAX_REDRAW_WAIT_SECONDS, remaining))


def _display_names(
    user_ids: set[str], session: Optional[Session]
) -> dict[str, str]:
    if not user_ids:
        return {}
    with SessionManager(session) as db:
        return get_slack_user_display_names(user_ids, session=db)


def _refusal(code: str, message: str) -> dict[str, Any]:
    return {"code": code, "message": message}


def _answer_refusal_text(result: AnswerResult) -> str:
    code = result.code
    if code == AnswerCode.QUEUE_FULL:
        return QUEUE_FULL_TEXT
    if code == AnswerCode.QUEUE_CLOSED:
        return QUEUE_CLOSED_TEXT
    if code == AnswerCode.OPENER_TAKES_NO_PLACE:
        return OPENER_TAKES_NO_PLACE_TEXT
    if code == AnswerCode.ALREADY_JOINED:
        return ALREADY_JOINED_TEXT
    if code == AnswerCode.ALREADY_DECLINED:
        return ALREADY_DECLINED_TEXT
    if code == AnswerCode.TOO_LATE_TO_LEAVE:
        if result.queue_closed_as_full:
            return TOO_LATE_CLOSED_FULL_TEXT
        return TOO_LATE_OPEN_TEXT
    if code == AnswerCode.KEY_REUSED:
        return KEY_REUSED_TEXT
    if code == AnswerCode.UNCONFIRMED:
        return UNCONFIRMED_TEXT
    return "The queue refused this answer; nothing was written."


def _success_body(
    result: AnswerResult,
    *,
    session: Optional[Session],
    now: Any,
    caught_up: bool | None,
) -> dict[str, Any]:
    names = _display_names(
        {result.slack_user_id} if result.slack_user_id else set(), session
    )
    display_name = (
        names.get(result.slack_user_id or "", UNKNOWN_PERSON)
        if result.slack_user_id
        else UNKNOWN_PERSON
    )
    now_dt = _reference_now(now)
    minutes = (
        _minutes_until(result.eta_at, now_dt)
        if result.eta_at is not None
        else None
    )
    sentences = [VISIBLE_SENTENCE]
    if caught_up is False:
        sentences.append(CATCH_UP_SENTENCE)
    return {
        "code": AnswerCode.OK.value,
        "queue_title": user_text(result.queue_title),
        "display_name": user_text(display_name),
        "answer": result.answer,
        "eta_at": result.eta_at.isoformat() if result.eta_at is not None else None,
        "minutes_until_arrival": minutes,
        "note": user_text(result.eta_note),
        "places_left": (
            result.places_left if result.places_left is not None else "no limit"
        ),
        "gave_up_place": result.gave_up_place,
        "queue_filled": result.queue_filled,
        "queue_reopened": result.queue_reopened,
        "message": " ".join(sentences),
    }


def _redraw(
    queue_id: int,
    client: object | None,
    *,
    started: float,
    now: Any,
) -> bool:
    """Redraw the queue message; True when it shows the record now."""
    try:
        result = redraw_queue_message(
            queue_id,
            client,
            wait_seconds=_redraw_wait_seconds(started),
            now=now,
        )
    except Exception as exc:
        logger.warning(
            "queue %s redraw after answer failed: reason=%s",
            queue_id,
            type(exc).__name__,
        )
        return False
    return result == RedrawResult.UPDATED


def _post_full_reply(
    queue_id: int, client: object | None, snapshot: PingQueueSnapshot | None
) -> None:
    if snapshot is None:
        return
    if client is None:
        logger.warning("queue %s full reply skipped: reason=no_slack_client", queue_id)
        return
    try:
        post_queue_full_reply(client, snapshot)
    except Exception as exc:
        logger.warning(
            "queue %s full reply failed: reason=%s", queue_id, type(exc).__name__
        )


def _was_open(queue_id: int, session: Optional[Session]) -> bool:
    snapshot = get_queue_snapshot(queue_id, session=session)
    return snapshot is not None and snapshot.queue.closed_at is None


def _answer_common(
    *,
    tool: str,
    person: ActingPerson,
    config: QueueApiConfig,
    queue_reference: str,
    idempotency_key: str,
    inputs_hash: str,
    client_for_team: Optional[Callable[[str], object | None]],
    session: Optional[Session],
    now: Any,
    call,
) -> dict[str, Any]:
    """Ordered answer pipeline shared by join and decline."""
    started = time.monotonic()

    identities = require_linked(person, config, session=session)
    if isinstance(identities, ToolOutcome):
        return _refusal(identities.code, identities.text)

    stored = lookup_answer(tool, person, idempotency_key, inputs_hash, session=session)
    if stored is not None:
        if stored.code == AnswerCode.KEY_REUSED:
            return _refusal(AnswerCode.KEY_REUSED.value, KEY_REUSED_TEXT)
        return _success_body(stored, session=session, now=now, caught_up=None)

    provider = client_for_team or (lambda _team: None)
    resolution = resolve_reference(
        queue_reference,
        identities,
        provider,
        time.monotonic() + VISIBILITY_BUDGET_SECONDS,
    )
    if isinstance(resolution, ChooseSlackUser):
        return _which_person_body(resolution, session=session)
    if not isinstance(resolution, Resolved):
        trace.get_current_span().set_attribute(
            "fcm.slack_check_failed",
            bool(getattr(resolution, "slack_check_failed", False)),
        )
        return _refusal(QUEUE_NOT_FOUND, NOT_FOUND_TEXT)

    queue_id = resolution.queue_id
    user = resolution.user
    was_open = _was_open(queue_id, session)
    result = call(
        slack_user=user,
        queue_id=queue_id,
        deadline=started + RECORD_BUDGET_SECONDS,
    )

    if result.code == AnswerCode.KEY_REUSED:
        return _refusal(AnswerCode.KEY_REUSED.value, KEY_REUSED_TEXT)

    if result.code == AnswerCode.OK:
        if result.is_repeat:
            return _success_body(result, session=session, now=now, caught_up=None)
        client = _slack_client(provider, user.slack_team_id)
        if result.queue_filled:
            snapshot = get_queue_snapshot(queue_id, session=session)
            _post_full_reply(queue_id, client, snapshot)
        caught_up = _redraw(queue_id, client, started=started, now=now)
        return _success_body(result, session=session, now=now, caught_up=caught_up)

    if result.code == AnswerCode.QUEUE_CLOSED and was_open:
        client = _slack_client(provider, user.slack_team_id)
        _redraw(queue_id, client, started=started, now=now)
    return _refusal(result.code.value, _answer_refusal_text(result))


def _which_person_body(
    resolution: ChooseSlackUser, *, session: Optional[Session]
) -> dict[str, Any]:
    names = _display_names(
        {candidate.slack_user_id for candidate in resolution.candidates}, session
    )
    choices = [
        {
            "reference": make_queue_reference(
                resolution.queue_id,
                candidate.slack_team_id,
                candidate.slack_user_id,
            ),
            "display_name": user_text(
                names.get(candidate.slack_user_id, UNKNOWN_PERSON)
            ),
        }
        for candidate in resolution.candidates
    ]
    return {
        "code": WHICH_PERSON,
        "message": WHICH_PERSON_TEXT,
        "choices": choices,
    }


def join_queue(
    person: ActingPerson,
    config: QueueApiConfig,
    body: JoinRequest,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
    session: Optional[Session] = None,
    now: Any = None,
) -> dict[str, Any]:
    """Answer join for the verified person."""
    arrival = validate_arrival(body.arrival_minutes, body.note)
    if isinstance(arrival, ArrivalRefused):
        return _refusal(arrival.code.value, arrival.text)
    assert isinstance(arrival, Arrival)
    join_inputs_hash = _inputs_hash(
        JOIN_TOOL,
        queue=body.queue,
        arrival_minutes=arrival.minutes,
        note=arrival.note,
    )

    def call(*, slack_user, queue_id: int, deadline: float) -> AnswerResult:
        return agent_join(
            person,
            slack_user,
            queue_id,
            arrival.minutes,
            arrival.note,
            body.idempotency_key,
            join_inputs_hash,
            deadline,
        )

    return _answer_common(
        tool=JOIN_TOOL,
        person=person,
        config=config,
        queue_reference=body.queue,
        idempotency_key=body.idempotency_key,
        inputs_hash=join_inputs_hash,
        client_for_team=client_for_team,
        session=session,
        now=now,
        call=call,
    )


def decline_queue(
    person: ActingPerson,
    config: QueueApiConfig,
    body: DeclineRequest,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
    session: Optional[Session] = None,
    now: Any = None,
) -> dict[str, Any]:
    """Answer decline for the verified person."""
    decline_inputs_hash = _inputs_hash(DECLINE_TOOL, queue=body.queue)

    def call(*, slack_user, queue_id: int, deadline: float) -> AnswerResult:
        return agent_decline(
            person,
            slack_user,
            queue_id,
            body.idempotency_key,
            decline_inputs_hash,
            deadline,
        )

    return _answer_common(
        tool=DECLINE_TOOL,
        person=person,
        config=config,
        queue_reference=body.queue,
        idempotency_key=body.idempotency_key,
        inputs_hash=decline_inputs_hash,
        client_for_team=client_for_team,
        session=session,
        now=now,
        call=call,
    )

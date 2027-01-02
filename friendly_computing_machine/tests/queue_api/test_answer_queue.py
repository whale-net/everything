"""Scaffold checks for the join/decline tools and the queue message redraw.

Behaviour is covered on real Postgres in the Implementation and Testing lanes.
"""

import pytest

from friendly_computing_machine.src.friendly_computing_machine.ping.queue_full_reply import (
    post_queue_full_reply,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.answer_queue import (
    DeclineRequest,
    JoinRequest,
    decline_queue,
    join_queue,
    parse_decline_body,
    parse_join_body,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    INVALID_INPUT,
    QueueApiRefused,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.routes import (
    QUEUE_API_PREFIX,
    router,
)


def test_join_and_decline_routes_are_mounted() -> None:
    paths = {(route.path, method) for route in router.routes for method in route.methods}
    assert (f"{QUEUE_API_PREFIX}/queues/join", "POST") in paths
    assert (f"{QUEUE_API_PREFIX}/queues/decline", "POST") in paths


def test_answer_queue_symbols_exist() -> None:
    assert callable(join_queue)
    assert callable(decline_queue)
    assert callable(post_queue_full_reply)


def test_join_body_accepts_reference_key_and_optional_arrival() -> None:
    parsed = parse_join_body(
        {
            "queue": "q-ref",
            "idempotency_key": "key-1",
            "arrival_minutes": 15,
            "note": "finishing dinner",
        }
    )
    assert isinstance(parsed, JoinRequest)
    assert parsed.arrival_minutes == 15
    assert parsed.note == "finishing dinner"


def test_decline_body_takes_reference_and_key_only() -> None:
    parsed = parse_decline_body({"queue": "q-ref", "idempotency_key": "key-2"})
    assert isinstance(parsed, DeclineRequest)


@pytest.mark.parametrize(
    "raw",
    [
        {"queue": "q-ref"},
        {"queue": "q-ref", "idempotency_key": "key-1", "slack_user_id": "U1"},
        {"queue": "q-ref", "idempotency_key": "key-1", "person": "alex"},
        ["not", "an", "object"],
    ],
)
def test_join_body_refuses_missing_key_and_undeclared_inputs(raw) -> None:
    with pytest.raises(QueueApiRefused) as exc:
        parse_join_body(raw)
    assert exc.value.code == INVALID_INPUT


def test_decline_body_refuses_note_and_unknown_inputs() -> None:
    with pytest.raises(QueueApiRefused) as exc:
        parse_decline_body(
            {"queue": "q-ref", "idempotency_key": "key-2", "note": "no"}
        )
    assert exc.value.code == INVALID_INPUT

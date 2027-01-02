"""Mounts the queue API routes under /internal/queue/v1 in the web app.

Endpoints added by later tasks go on ``router`` and take their person from
``acting_person``, never from the request body or query string.
"""

import functools
import logging
from collections.abc import Callable
from typing import Optional

from fastapi import APIRouter, Depends, FastAPI, Request
from fastapi.responses import JSONResponse, PlainTextResponse, Response
from opentelemetry import trace
from opentelemetry.propagate import extract
from starlette.concurrency import run_in_threadpool

from friendly_computing_machine.src.friendly_computing_machine.queue_api.answer_queue import (
    decline_queue,
    join_queue,
    parse_decline_body,
    parse_join_body,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
    INVALID_INPUT,
    QueueApiRefused,
    UNAUTHENTICATED,
    require_tool_server,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_reference import (
    parse_queue_reference,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.list_queues import (
    list_queues,
)

logger = logging.getLogger(__name__)
tracer = trace.get_tracer(__name__)


def _set_queue_id(span: trace.Span, reference: str) -> None:
    ref = parse_queue_reference(reference)
    if ref is not None:
        span.set_attribute("queue.id", ref.queue_id)


QUEUE_API_PREFIX = "/internal/queue/v1"

router = APIRouter(prefix=QUEUE_API_PREFIX)


def acting_person(request: Request) -> ActingPerson:
    """FastAPI dependency: the verified acting person for this call."""
    return require_tool_server(request, request.app.state.queue_api_config)


async def _refusal_response(request: Request, exc: QueueApiRefused) -> Response:
    if exc.code == UNAUTHENTICATED:
        return PlainTextResponse(UNAUTHENTICATED, status_code=exc.status_code)
    return JSONResponse({"code": exc.code}, status_code=exc.status_code)


@router.get("/queues")
async def list_queues_route(
    request: Request,
    person: ActingPerson = Depends(acting_person),
) -> JSONResponse:
    """List the open queues the verified person could join; changes nothing."""
    config: QueueApiConfig = request.app.state.queue_api_config
    provider = request.app.state.queue_api_client_for_team
    body = await run_in_threadpool(
        functools.partial(
            list_queues, person, config, client_for_team=provider
        )
    )
    span = trace.get_current_span()
    span.set_attribute("fcm.outcome", str(body.get("code", "ok")))
    return JSONResponse(body)


async def _json_body(request: Request) -> object:
    try:
        return await request.json()
    except Exception:
        raise QueueApiRefused(400, INVALID_INPUT)


@router.post("/queues/join")
async def join_queue_route(
    request: Request,
    person: ActingPerson = Depends(acting_person),
) -> JSONResponse:
    """Record a join for the verified person, optionally with arrival and note."""
    config: QueueApiConfig = request.app.state.queue_api_config
    provider = request.app.state.queue_api_client_for_team
    payload = parse_join_body(await _json_body(request))
    body = await run_in_threadpool(
        functools.partial(
            join_queue,
            person,
            config,
            payload,
            client_for_team=provider,
        )
    )
    span = trace.get_current_span()
    _set_queue_id(span, payload.queue)
    span.set_attribute("fcm.outcome", str(body.get("code", "ok")))
    return JSONResponse(body)


@router.post("/queues/decline")
async def decline_queue_route(
    request: Request,
    person: ActingPerson = Depends(acting_person),
) -> JSONResponse:
    """Record 'Can't make it' for the verified person, giving up any held place."""
    config: QueueApiConfig = request.app.state.queue_api_config
    provider = request.app.state.queue_api_client_for_team
    payload = parse_decline_body(await _json_body(request))
    body = await run_in_threadpool(
        functools.partial(
            decline_queue,
            person,
            config,
            payload,
            client_for_team=provider,
        )
    )
    span = trace.get_current_span()
    _set_queue_id(span, payload.queue)
    span.set_attribute("fcm.outcome", str(body.get("code", "ok")))
    return JSONResponse(body)


def mount_queue_api(
    app: FastAPI,
    config: QueueApiConfig,
    *,
    client_for_team: Optional[Callable[[str], object | None]] = None,
) -> None:
    """Attach the queue API routes, refusal responses and per-request spans.

    ``client_for_team`` resolves a workspace's Slack client; the web app passes
    its installed-app lookup. Without one, channel membership checks fail and
    listing says the list may be incomplete.
    """
    if not config.tool_server_token:
        raise RuntimeError("queue API requires a non-empty service credential")
    app.state.queue_api_config = config
    app.state.queue_api_client_for_team = client_for_team
    app.add_exception_handler(QueueApiRefused, _refusal_response)

    @app.middleware("http")
    async def _queue_api_span(request: Request, call_next):
        if not request.url.path.startswith(QUEUE_API_PREFIX):
            return await call_next(request)
        context = extract(dict(request.headers))
        name = f"queue_api {request.method} {request.url.path}"
        with tracer.start_as_current_span(name, context=context) as span:
            response = await call_next(request)
            span.set_attribute("http.route", request.url.path)
            span.set_attribute("http.response.status_code", response.status_code)
            return response

    app.include_router(router)

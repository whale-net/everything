"""Mounts the queue API routes under /internal/queue/v1 in the web app.

Endpoints added by later tasks go on ``router`` and take their person from
``acting_person``, never from the request body or query string.
"""

import logging

from fastapi import APIRouter, Depends, FastAPI, Request
from fastapi.responses import JSONResponse, PlainTextResponse, Response
from opentelemetry import trace
from opentelemetry.propagate import extract

from friendly_computing_machine.src.friendly_computing_machine.queue_api.auth import (
    ActingPerson,
    QueueApiRefused,
    UNAUTHENTICATED,
    require_tool_server,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.list_queues import (
    list_queues,
)

logger = logging.getLogger(__name__)
tracer = trace.get_tracer(__name__)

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
    # The Slack client provider is wired in the Implementation lane.
    body = list_queues(person, config)
    return JSONResponse(body)


def mount_queue_api(app: FastAPI, config: QueueApiConfig) -> None:
    """Attach the queue API routes, refusal responses and per-request spans."""
    if not config.tool_server_token:
        raise RuntimeError("queue API requires a non-empty service credential")
    app.state.queue_api_config = config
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

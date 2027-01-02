"""Worker-startup registration of the ping queue tick schedule.

The tick refreshes open queues and expires due ones from the stored
``close_at`` column, so expiry resumes after a restart without any
in-process timer.
"""

import datetime
import logging

from temporalio.client import (
    Client,
    Schedule,
    ScheduleActionStartWorkflow,
    ScheduleAlreadyRunningError,
    ScheduleIntervalSpec,
    ScheduleOverlapPolicy,
    SchedulePolicy,
    ScheduleSpec,
)
from temporalio.service import RPCError, RPCStatusCode

from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.workflow import (
    PingQueueTickWorkflow,
    QueueRedrawWorkflow,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.util import (
    get_app_env,
)

logger = logging.getLogger(__name__)

PING_QUEUE_TICK_INTERVAL = datetime.timedelta(seconds=60)
QUEUE_REDRAW_INTERVAL = datetime.timedelta(seconds=20)


def ping_queue_tick_schedule_id(app_env: str | None = None) -> str:
    return f"ping-queue-tick-{app_env or get_app_env()}"


def queue_redraw_schedule_id(app_env: str | None = None) -> str:
    return f"queue-redraw-{app_env or get_app_env()}"


async def register_queue_redraw_schedule(
    client: Client,
    task_queue: str,
    app_env: str | None = None,
) -> None:
    """Create the 20s due-redraw schedule; no-op if it already exists."""
    sid = queue_redraw_schedule_id(app_env)
    schedule = Schedule(
        action=ScheduleActionStartWorkflow(
            QueueRedrawWorkflow.run,
            id=sid,
            task_queue=task_queue,
        ),
        spec=ScheduleSpec(
            intervals=[ScheduleIntervalSpec(every=QUEUE_REDRAW_INTERVAL)]
        ),
        policy=SchedulePolicy(overlap=ScheduleOverlapPolicy.SKIP),
    )
    try:
        await client.create_schedule(sid, schedule)
    except ScheduleAlreadyRunningError:
        logger.debug("queue redraw schedule already registered: %s", sid)
    except RPCError as e:
        if e.status != RPCStatusCode.ALREADY_EXISTS:
            raise
        logger.debug("queue redraw schedule already registered: %s", sid)


async def register_ping_queue_tick_schedule(
    client: Client,
    task_queue: str,
    app_env: str | None = None,
) -> None:
    """Create the 60s tick schedule; no-op if it already exists."""
    sid = ping_queue_tick_schedule_id(app_env)
    schedule = Schedule(
        action=ScheduleActionStartWorkflow(
            PingQueueTickWorkflow.run,
            id=sid,
            task_queue=task_queue,
        ),
        spec=ScheduleSpec(
            intervals=[ScheduleIntervalSpec(every=PING_QUEUE_TICK_INTERVAL)]
        ),
        policy=SchedulePolicy(overlap=ScheduleOverlapPolicy.SKIP),
    )
    try:
        await client.create_schedule(sid, schedule)
    except ScheduleAlreadyRunningError:
        logger.debug("ping queue tick schedule already registered: %s", sid)
    except RPCError as e:
        if e.status != RPCStatusCode.ALREADY_EXISTS:
            raise
        logger.debug("ping queue tick schedule already registered: %s", sid)

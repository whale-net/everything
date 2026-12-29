"""Ping queue tick schedule registration."""

import datetime
import logging

logger = logging.getLogger(__name__)

PING_QUEUE_TICK_INTERVAL = datetime.timedelta(seconds=60)


def ping_queue_tick_schedule_id(app_env: str | None = None) -> str:
    return f"ping-queue-tick-{app_env}"


async def register_ping_queue_tick_schedule(client, task_queue, app_env=None) -> None:
    raise NotImplementedError

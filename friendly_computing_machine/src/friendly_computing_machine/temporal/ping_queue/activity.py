"""Ping queue tick activity (scaffold)."""

import datetime

from temporalio import activity


@activity.defn
async def tick_ping_queues_activity(now: datetime.datetime) -> None:
    raise NotImplementedError

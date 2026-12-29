"""Ping queue tick workflow (scaffold)."""

import datetime

from temporalio import workflow

from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    tick_ping_queues_activity,
)


@workflow.defn
class PingQueueTickWorkflow:
    @workflow.run
    async def run(self, now: datetime.datetime | None = None) -> None:
        raise NotImplementedError

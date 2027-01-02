"""Ping queue tick workflow: one tick per run."""

import datetime

from temporalio import workflow

from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    run_due_queue_redraws_activity,
    tick_ping_queues_activity,
)


@workflow.defn
class PingQueueTickWorkflow:
    @workflow.run
    async def run(self, now: datetime.datetime | None = None) -> None:
        effective = now if now is not None else workflow.now()
        await workflow.execute_activity(
            tick_ping_queues_activity,
            args=[effective],
            schedule_to_close_timeout=datetime.timedelta(minutes=5),
            start_to_close_timeout=datetime.timedelta(minutes=4),
        )


@workflow.defn
class QueueRedrawWorkflow:
    @workflow.run
    async def run(self, now: datetime.datetime | None = None) -> None:
        effective = now if now is not None else workflow.now()
        await workflow.execute_activity(
            run_due_queue_redraws_activity,
            args=[effective],
            schedule_to_close_timeout=datetime.timedelta(seconds=55),
            start_to_close_timeout=datetime.timedelta(seconds=45),
        )

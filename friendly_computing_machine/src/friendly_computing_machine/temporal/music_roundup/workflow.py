"""The Sunday music curator round-up schedule workflow (M11)."""

from __future__ import annotations

import datetime
from dataclasses import dataclass
from typing import Any, Awaitable, Callable

from temporalio import workflow
from temporalio.client import ScheduleSpec

from friendly_computing_machine.src.friendly_computing_machine.temporal.base import (
    AbstractScheduleWorkflow,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.db.music_poll_activity import (
    get_music_poll_channels_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.music_roundup.activity import (
    RoundupRunOutcome,
    RoundupRunParams,
    build_and_post_roundup_activity,
)

# Every Sunday 18:00 UTC.
WEEKLY_ROUNDUP_CRON = "0 18 * * SUN"

ExecuteActivity = Callable[..., Awaitable[Any]]


@dataclass
class WeeklyMusicRoundupParams:
    channel: str | None = None
    dry_run: bool = False


async def run_roundup_for_channels(
    execute: ExecuteActivity,
    run_identity: str,
    params: WeeklyMusicRoundupParams | None = None,
) -> list[RoundupRunOutcome]:
    """Fan out the Sunday curator round-up over one or all music-poll channels."""
    dry_run = params is not None and params.dry_run
    if params is not None and params.channel is not None:
        channels = [params.channel]
    else:
        channels = await execute(get_music_poll_channels_activity)

    outcomes: list[RoundupRunOutcome] = []
    for channel in channels:
        outcome = await execute(
            build_and_post_roundup_activity,
            RoundupRunParams(
                channel=channel,
                run_identity=run_identity,
                dry_run=dry_run,
            ),
        )
        outcomes.append(outcome)
    return outcomes


@workflow.defn
class WeeklyMusicRoundupWorkflow(AbstractScheduleWorkflow):
    """Weekly Sunday music curator round-up workflow."""

    def get_schedule_spec(self) -> ScheduleSpec:
        return ScheduleSpec(
            cron_expressions=[WEEKLY_ROUNDUP_CRON],
            time_zone_name="UTC",
        )

    @workflow.run
    async def run(
        self, params: WeeklyMusicRoundupParams | None = None
    ) -> list[RoundupRunOutcome]:
        info = workflow.info()
        run_identity = (
            info.workflow_start_time.isoformat()
            if params is None
            else info.run_id
        )
        return await run_roundup_for_channels(_execute_activity, run_identity, params)


async def _execute_activity(act: Any, *args: Any) -> Any:
    return await workflow.execute_activity(
        act,
        args=list(args),
        schedule_to_close_timeout=datetime.timedelta(minutes=5),
        start_to_close_timeout=datetime.timedelta(minutes=4),
    )

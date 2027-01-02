"""On-demand Temporal workflow to backfill metadata + research for closed polls."""

from __future__ import annotations

import datetime

from temporalio import workflow

from .activity import MusicBackfillParams, backfill_music_research_activity


@workflow.defn
class MusicBackfillWorkflow:
    """Run the retroactive metadata + research backfill for music-poll tracks."""

    @workflow.run
    async def run(self, params: MusicBackfillParams | None = None) -> dict:
        return await workflow.execute_activity(
            backfill_music_research_activity,
            params or MusicBackfillParams(),
            schedule_to_close_timeout=datetime.timedelta(hours=6),
            start_to_close_timeout=datetime.timedelta(hours=6),
        )

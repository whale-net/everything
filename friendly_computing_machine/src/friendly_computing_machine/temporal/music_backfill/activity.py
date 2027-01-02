"""Temporal activity that backfills metadata + research for closed music polls."""

from __future__ import annotations

import asyncio
from dataclasses import dataclass

from temporalio import activity

from friendly_computing_machine.src.friendly_computing_machine.music_metadata.backfill import (
    backfill_closed_poll_tracks,
)
from friendly_computing_machine.src.friendly_computing_machine.whagent.client import (
    get_whagent_client,
)


@dataclass
class MusicBackfillParams:
    channel: str | None = None
    limit: int | None = None
    force: bool = False
    process_messages: bool = True


@activity.defn
async def backfill_music_research_activity(params: MusicBackfillParams) -> dict:
    """Run the closed-poll metadata + research backfill (idempotent)."""
    if params.process_messages:
        from friendly_computing_machine.src.friendly_computing_machine.bot.task.musicpoll import (
            MusicPollProcessPoll,
        )

        await asyncio.to_thread(MusicPollProcessPoll()._run)

    outcome = await asyncio.to_thread(
        backfill_closed_poll_tracks,
        channel_slack_id=params.channel,
        limit=params.limit,
        force=params.force,
        whagent_client=get_whagent_client(),
    )
    result = outcome.as_dict()
    result["channel"] = params.channel
    return result

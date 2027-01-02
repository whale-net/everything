"""Backfill metadata + research for tracks shared in closed music polls.

New-link ingestion (``MusicPollProcessPoll``) only triggers research for response
rows it inserts, so responses recorded before the M11 pipeline have neither
``musictrackmetadata`` nor ``musictrackresearch`` rows. This walks the closed
polls' responses and runs the same metadata/research path idempotently.
"""

from __future__ import annotations

from dataclasses import asdict, dataclass
from typing import Any, Callable

from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_selection import (
    song_identity,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (
    MusicPoll,
    MusicPollInstance,
    MusicPollResponse,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.pipeline import (
    ensure_track_metadata,
    research_track,
)


@dataclass
class BackfillOutcome:
    """Counts from one backfill pass."""

    total: int = 0
    metadata_ok: int = 0
    metadata_failed: int = 0
    researched_ok: int = 0
    researched_failed: int = 0

    def as_dict(self) -> dict[str, int]:
        return asdict(self)


def closed_poll_song_urls(
    channel_slack_id: str | None = None,
    session: Session | None = None,
) -> list[str]:
    """Distinct song URLs recorded in responses of closed music-poll windows."""

    def _q(s: Session) -> list[str]:
        stmt = (
            select(MusicPollResponse.url)
            .join(
                MusicPollInstance,
                MusicPollResponse.music_poll_instance_id == MusicPollInstance.id,
            )
            .where(MusicPollInstance.next_instance_id.isnot(None))
            .distinct()
            .order_by(MusicPollResponse.url)
        )
        if channel_slack_id is not None:
            stmt = (
                stmt.join(MusicPoll, MusicPollInstance.music_poll_id == MusicPoll.id)
                .join(SlackChannel, MusicPoll.slack_channel_id == SlackChannel.id)
                .where(SlackChannel.slack_id == channel_slack_id)
            )
        return list(s.exec(stmt).all())

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)


def backfill_closed_poll_tracks(
    *,
    channel_slack_id: str | None = None,
    limit: int | None = None,
    force: bool = False,
    whagent_client: Any,
    session: Session | None = None,
    ensure_metadata: Callable[..., Any] = ensure_track_metadata,
    run_research: Callable[..., Any] = research_track,
) -> BackfillOutcome:
    """Ensure metadata + whagent research exist for every closed-poll submission.

    Idempotent: cached metadata and already-ok research are reused unless
    ``force`` is set. ``limit`` caps distinct songs processed per pass.
    """
    urls = closed_poll_song_urls(channel_slack_id=channel_slack_id, session=session)
    outcome = BackfillOutcome()
    seen: set[str] = set()

    for url in urls:
        ident = song_identity(url)
        if ident in seen:
            continue
        seen.add(ident)
        if limit is not None and outcome.total >= limit:
            break
        outcome.total += 1

        meta = ensure_metadata(url, force=force)
        if getattr(meta, "fetch_status", None) != "ok":
            outcome.metadata_failed += 1
            continue
        outcome.metadata_ok += 1

        row = run_research(ident, whagent_client=whagent_client, force=force)
        if getattr(row, "status", None) == "ok":
            outcome.researched_ok += 1
        else:
            outcome.researched_failed += 1

    return outcome

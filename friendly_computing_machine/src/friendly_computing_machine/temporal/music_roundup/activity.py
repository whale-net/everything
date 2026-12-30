"""Sunday music curator round-up Temporal activity and cut-over helper (M11)."""

from __future__ import annotations

import datetime
import logging
import random
import time
from collections import Counter
from dataclasses import dataclass
from typing import Any

from sqlalchemy.exc import IntegrityError
from sqlmodel import Session, select
from temporalio import activity

from friendly_computing_machine.src.friendly_computing_machine.bot.util import (
    slack_send_message,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_metadata_dal import (
    get_track_metadata_bulk,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_selection import (
    RECENT_WEEKS_MAX,
    RECENT_WEEKS_MIN,
    _as_utc,
    _closed_and_grace_instance_ids,
    _load_run_history,
    _load_submissions,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_research_dal import (
    get_track_research_bulk,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_dal import (
    get_slack_channel,
    get_slack_user_display_names,
    insert_thread_session,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (
    MusicPoll,
    MusicPollInstance,
)
from friendly_computing_machine.src.friendly_computing_machine.models.scheduled_poll import (
    ScheduledPollRun,
    ScheduledPollRunOption,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
    SlackMessage,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack_reaction import (
    SlackReaction,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.curator import (
    RoundupCandidate,
    select_roundup_tracks,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.pipeline import (
    MUSIC_CURATOR_AGENT_ID,
    build_roundup_prompt,
)
from friendly_computing_machine.src.friendly_computing_machine.whagent.client import (
    get_whagent_client,
)

logger = logging.getLogger(__name__)

# Mirrors whagent_net/protos/session.proto SessionState.RUNNING.
_SESSION_STATE_RUNNING = 1
_SESSION_STATE_DONE = 3
_DEFAULT_POLL_TIMEOUT_SECONDS = 90.0
_DEFAULT_POLL_INTERVAL_SECONDS = 2.0


@dataclass
class RoundupRunParams:
    channel: str
    run_identity: str
    dry_run: bool = False


@dataclass
class RoundupRunOutcome:
    channel: str
    status: str  # "posted" | "already_posted" | "dry_run" | "skipped" | "error"
    text: str | None = None
    slack_message_ts: str | None = None
    whagent_session_id: str | None = None
    error: str | None = None


def _load_reaction_counts_by_identity(
    session: Session,
    channel_slack_id: str,
    submissions: list[Any],
) -> Counter[str]:
    """Count active (non-removed) reactions per song identity for a channel."""
    if not submissions:
        return Counter()
    active_reactions = session.exec(
        select(SlackReaction).where(
            SlackReaction.slack_channel_slack_id == channel_slack_id,
            SlackReaction.removed_at.is_(None),
        )
    ).all()
    if not active_reactions:
        return Counter()

    counts_by_ts: Counter[str] = Counter(r.message_ts for r in active_reactions)
    # Match reactions to submitted messages via stored message.ts.
    msgs = session.exec(
        select(SlackMessage).where(
            SlackMessage.slack_channel_slack_id == channel_slack_id
        )
    ).all()
    ts_by_url: dict[str, str] = {}
    for msg in msgs:
        if not msg.ts:
            continue
        msg_ts = str(_as_utc(msg.ts).timestamp())
        for sub in submissions:
            if sub.song_link and sub.song_link in (msg.text or ""):
                ts_by_url[sub.song_identity] = msg_ts

    scores: Counter[str] = Counter()
    for ident, msg_ts in ts_by_url.items():
        if msg_ts in counts_by_ts:
            scores[ident] += counts_by_ts[msg_ts]
    return scores


def _load_channel_candidates(
    session: Session,
    channel_slack_id: str,
    now: datetime.datetime,
) -> tuple[
    list[RoundupCandidate],
    list[RoundupCandidate],
    list[RoundupCandidate],
    set[str],
    dict[str, Any],
    dict[str, int],
]:
    """Load eligible new/recent/historical candidates and LB8 no-repeat history."""
    polls = session.exec(
        select(MusicPoll)
        .join(SlackChannel, MusicPoll.slack_channel_id == SlackChannel.id)
        .where(SlackChannel.slack_id == channel_slack_id)
    ).all()

    closed_instance_ids: set[int] = set()
    grace_instance_ids: set[int] = set()
    for poll in polls:
        instances = session.exec(
            select(MusicPollInstance).where(
                MusicPollInstance.music_poll_id == poll.id
            )
        ).all()
        closed, grace = _closed_and_grace_instance_ids(instances)
        closed_instance_ids |= closed
        grace_instance_ids |= grace

    submissions = _load_submissions(session, closed_instance_ids)
    appearances, no_repeat = _load_run_history(session, channel_slack_id)
    reaction_scores = _load_reaction_counts_by_identity(
        session, channel_slack_id, submissions
    )

    by_identity: dict[str, list[Any]] = {}
    for sub in submissions:
        by_identity.setdefault(sub.song_identity, []).append(sub)
    songs = [min(group, key=lambda s: s.submission_date) for group in by_identity.values()]

    new_tracks: list[RoundupCandidate] = []
    recent_tracks: list[RoundupCandidate] = []
    historical_tracks: list[RoundupCandidate] = []
    song_by_id: dict[str, Any] = {}

    for song in songs:
        if song.music_poll_instance_id in grace_instance_ids:
            continue
        weeks = (now - song.submission_date) / datetime.timedelta(weeks=1)
        if weeks < RECENT_WEEKS_MIN:
            bucket = "new"
            target = new_tracks
        elif weeks <= RECENT_WEEKS_MAX:
            bucket = "recent"
            target = recent_tracks
        else:
            bucket = "historical"
            target = historical_tracks

        candidate = RoundupCandidate(
            song_identity=song.song_identity,
            url=song.song_link,
            submitter_id=song.submitter_slack_user_slack_id,
            bucket=bucket,
            appearance_count=appearances[song.song_identity],
            reaction_score=reaction_scores[song.song_identity],
        )
        target.append(candidate)
        song_by_id[song.song_identity] = song

    return (
        new_tracks,
        recent_tracks,
        historical_tracks,
        no_repeat,
        song_by_id,
        dict(reaction_scores),
    )


def _record_roundup_run(
    session: Session,
    *,
    run_identity: str,
    channel: str,
    run_at: datetime.datetime,
    slack_message_ts: str,
    selected: list[RoundupCandidate],
    song_by_id: dict[str, Any],
) -> None:
    """Persist ScheduledPollRun + ScheduledPollRunOption idempotently (LB8 shared history)."""
    try:
        run = ScheduledPollRun(
            run_identity=run_identity,
            slack_channel_slack_id=channel,
            run_at=run_at,
            slack_message_ts=slack_message_ts,
        )
        session.add(run)
        session.flush()
        for position, track in enumerate(selected):
            song = song_by_id.get(track.song_identity)
            submission_date = (
                song.submission_date if song is not None else run_at
            )
            session.add(
                ScheduledPollRunOption(
                    scheduled_poll_run_id=run.id,
                    position=position,
                    song_identity=track.song_identity,
                    song_link=track.url,
                    submitter_slack_user_slack_id=track.submitter_id,
                    submission_date=submission_date,
                )
            )
        session.commit()
    except IntegrityError:
        session.rollback()
        existing = session.exec(
            select(ScheduledPollRun).where(
                ScheduledPollRun.run_identity == run_identity,
                ScheduledPollRun.slack_channel_slack_id == channel,
            )
        ).first()
        if existing is not None and existing.slack_message_ts is None:
            existing.slack_message_ts = slack_message_ts
            session.add(existing)
            session.commit()


def _extract_session_id(started: Any) -> str:
    return str(getattr(started, "session_id", started))


def _extract_assistant_text(raw_reply: Any) -> str:
    if isinstance(raw_reply, tuple):
        return (raw_reply[0] or "").strip()
    return (raw_reply or "").strip()


def _message_ts_str(sent_message: Any) -> str:
    ts = getattr(sent_message, "ts", sent_message)
    if isinstance(ts, datetime.datetime):
        return str(ts.timestamp())
    return str(ts)


@activity.defn
async def build_and_post_roundup_activity(
    params: RoundupRunParams,
) -> RoundupRunOutcome:
    """Select tracks, ask `music-curator` for a blurb, and post the Sunday round-up."""
    now = datetime.datetime.now(datetime.UTC)

    with SessionManager() as session:
        if not params.dry_run:
            existing = session.exec(
                select(ScheduledPollRun).where(
                    ScheduledPollRun.run_identity == params.run_identity,
                    ScheduledPollRun.slack_channel_slack_id == params.channel,
                )
            ).first()
            if existing is not None and existing.slack_message_ts is not None:
                logger.info(
                    "weekly music roundup run %s already posted in %s",
                    params.run_identity,
                    params.channel,
                )
                return RoundupRunOutcome(
                    channel=params.channel,
                    status="already_posted",
                    slack_message_ts=existing.slack_message_ts,
                )

        (
            new_tracks,
            recent_tracks,
            historical_tracks,
            no_repeat,
            song_by_id,
            reaction_scores,
        ) = _load_channel_candidates(session, params.channel, now)

        selected = select_roundup_tracks(
            new_tracks=new_tracks,
            recent_tracks=recent_tracks,
            historical_tracks=historical_tracks,
            recently_featured_ids=no_repeat,
            rng=random.Random(),
        )
        if not selected:
            logger.info(
                "weekly music roundup skipped in %s: fewer than 3 pickable tracks",
                params.channel,
            )
            return RoundupRunOutcome(channel=params.channel, status="skipped")

        selected_ids = [track.song_identity for track in selected]
        metadata_by_id = get_track_metadata_bulk(selected_ids, session=session)
        research_by_id = get_track_research_bulk(selected_ids, session=session)
        submitter_ids = {t.submitter_id for t in selected if t.submitter_id}
        submitter_names = get_slack_user_display_names(
            submitter_ids, session=session
        )

    prompt, placeholders = build_roundup_prompt(
        tracks=selected,
        metadata_by_id=metadata_by_id,
        research_by_id=research_by_id,
        submitter_names=submitter_names,
        reaction_scores=reaction_scores,
    )

    try:
        whagent_client = get_whagent_client()
        if whagent_client is None:
            raise RuntimeError("whagent client not configured")
    except Exception as exc:
        logger.error(
            "weekly music roundup failed in %s: whagent client unavailable: %s",
            params.channel,
            exc,
        )
        return RoundupRunOutcome(
            channel=params.channel,
            status="error",
            error=f"whagent client unavailable: {exc}",
        )

    whagent_session_id: str | None = None
    try:
        started = whagent_client.start_session(
            agent_id=MUSIC_CURATOR_AGENT_ID,
            first_turn=prompt,
            on_behalf_of=None,
        )
        whagent_session_id = _extract_session_id(started)
        deadline = time.monotonic() + _DEFAULT_POLL_TIMEOUT_SECONDS
        while True:
            sess = whagent_client.get_session(whagent_session_id)
            state = getattr(sess, "state", _SESSION_STATE_DONE)
            if state != _SESSION_STATE_RUNNING:
                break
            if time.monotonic() >= deadline:
                raise TimeoutError(
                    f"whagent session {whagent_session_id} timed out"
                )
            time.sleep(_DEFAULT_POLL_INTERVAL_SECONDS)

        raw_reply = whagent_client.latest_assistant_message(whagent_session_id)
        reply = _extract_assistant_text(raw_reply)
        if not reply:
            raise RuntimeError("music-curator returned an empty reply")
    except Exception as exc:
        logger.error(
            "weekly music roundup whagent call failed in %s (session=%s): %s",
            params.channel,
            whagent_session_id,
            exc,
        )
        return RoundupRunOutcome(
            channel=params.channel,
            status="error",
            whagent_session_id=whagent_session_id,
            error=str(exc),
        )

    rendered_text = placeholders.apply(reply)

    if params.dry_run:
        return RoundupRunOutcome(
            channel=params.channel,
            status="dry_run",
            text=rendered_text,
            whagent_session_id=whagent_session_id,
        )

    sent_message = slack_send_message(params.channel, message=rendered_text)
    if sent_message is None:
        logger.error(
            "weekly music roundup Slack post returned None for %s",
            params.channel,
        )
        return RoundupRunOutcome(
            channel=params.channel,
            status="error",
            whagent_session_id=whagent_session_id,
            error="slack_send_message returned None",
        )
    slack_message_ts = _message_ts_str(sent_message)

    with SessionManager() as session:
        _record_roundup_run(
            session,
            run_identity=params.run_identity,
            channel=params.channel,
            run_at=now,
            slack_message_ts=slack_message_ts,
            selected=selected,
            song_by_id=song_by_id,
        )
        slack_channel = get_slack_channel(
            slack_channel_slack_id=params.channel, session=session
        )
        if slack_channel is not None:
            try:
                insert_thread_session(
                    slack_channel_id=slack_channel.id,
                    thread_ts=slack_message_ts,
                    whagent_session_id=whagent_session_id,
                    session=session,
                )
            except Exception:
                logger.exception(
                    "failed linking thread session for roundup channel=%s ts=%s session=%s",
                    params.channel,
                    slack_message_ts,
                    whagent_session_id,
                )

    return RoundupRunOutcome(
        channel=params.channel,
        status="posted",
        text=rendered_text,
        slack_message_ts=slack_message_ts,
        whagent_session_id=whagent_session_id,
    )


async def cutover_legacy_vote_schedule(
    temporal_client: Any,
    schedule_id: str,
) -> None:
    """Delete the legacy weekly music vote schedule without touching user /wpoll polls."""
    handle = temporal_client.get_schedule_handle(schedule_id)
    await handle.delete()
    logger.info("deleted legacy weekly music vote schedule %s", schedule_id)

"""End-to-end orchestration helpers for M11 metadata caching, research, and round-up prompts."""

from __future__ import annotations

import logging
import time
from typing import Any, Callable

from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_metadata_dal import (
    get_track_metadata,
    upsert_track_metadata,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_selection import (
    song_identity as normalize_song_identity,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_research_dal import (
    get_track_research,
    search_context_index,
    upsert_track_research,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.curator import (
    PlaceholderMap,
    RoundupCandidate,
    parse_research_output,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.fetcher import (
    NormalizedTrackMetadata,
    fetch_track_metadata,
)

logger = logging.getLogger(__name__)

MUSIC_RESEARCHER_AGENT_ID = "music-researcher"
MUSIC_CURATOR_AGENT_ID = "music-curator"

# Mirrors whagent_net/protos/session.proto SessionState enum values.
_SESSION_STATE_RUNNING = 1
_SESSION_STATE_DONE = 3
_SESSION_STATE_AWAITING_INPUT = 2


def ensure_track_metadata(
    url: str,
    *,
    force: bool = False,
    fetcher: Callable[[str], NormalizedTrackMetadata] = fetch_track_metadata,
    getter: Callable[[str], Any] = get_track_metadata,
    upserter: Callable[..., Any] = upsert_track_metadata,
) -> Any:
    """Return cached metadata for a song URL, fetching only on cache miss or force=True.

    Never raises: fetch failures are recorded on the metadata row so message
    ingestion is never blocked or dropped.
    """
    ident = normalize_song_identity(url)
    if not force:
        existing = getter(ident)
        if existing is not None and getattr(existing, "fetch_status", None) == "ok":
            return existing

    try:
        meta = fetcher(url)
        return upserter(
            song_identity=meta.song_identity,
            platform=meta.platform,
            canonical_url=meta.canonical_url,
            provider_track_id=meta.provider_track_id,
            title=meta.title,
            artist=meta.artist,
            album=meta.album,
            thumbnail_url=meta.thumbnail_url,
            source_provider=meta.source_provider,
            fetch_status=meta.fetch_status,
            fetch_error=meta.fetch_error,
        )
    except Exception as exc:
        logger.warning("metadata fetch failed for %s: %s", ident, exc)
        return upserter(
            song_identity=ident,
            platform="generic",
            canonical_url=url.strip(),
            fetch_status="error",
            fetch_error=str(exc),
        )


def _extract_keywords(meta: Any) -> list[str]:
    kws: list[str] = []
    for attr in ("artist", "title", "album", "platform"):
        val = getattr(meta, attr, None)
        if val and isinstance(val, str):
            kws.append(val.strip())
    return kws


def build_research_prompt(meta: Any, prior_context: list[Any]) -> str:
    """Build a privacy-safe research turn containing metadata and index entries only.

    Member names and raw chat text are intentionally excluded (LB3 / M11 NFR).
    """
    lines = [
        "Research this shared music track and return the requested JSON object:",
        f"- platform: {getattr(meta, 'platform', 'unknown')}",
        f"- title: {getattr(meta, 'title', None) or 'unknown'}",
        f"- artist: {getattr(meta, 'artist', None) or 'unknown'}",
    ]
    album = getattr(meta, "album", None)
    if album:
        lines.append(f"- album: {album}")

    if prior_context:
        lines.append("")
        lines.append("Related entries already in our community topic/theme index:")
        for entry in prior_context[:5]:
            topics = ", ".join(getattr(entry, "topics", []) or [])
            themes = ", ".join(getattr(entry, "themes", []) or [])
            blurb = (getattr(entry, "research_blurb", "") or "").strip()
            lines.append(
                f"- [{getattr(entry, 'song_identity', '?')}] "
                f"topics=[{topics}] themes=[{themes}] {blurb[:160]}"
            )
    return "\n".join(lines)


def research_track(
    song_identity: str,
    *,
    whagent_client: Any,
    force: bool = False,
    meta_getter: Callable[[str], Any] = get_track_metadata,
    research_getter: Callable[[str], Any] = get_track_research,
    research_upserter: Callable[..., Any] = upsert_track_research,
    context_searcher: Callable[..., list[Any]] = search_context_index,
    poll_timeout_seconds: float = 90.0,
    poll_interval_seconds: float = 2.0,
    sleep_fn: Callable[[float], None] = time.sleep,
) -> Any:
    """Run one `music-researcher` whagent_net session for a single track.

    Uses FCM's service subject (`on_behalf_of=None`, LB3) and stores only the
    normalized topic/theme/context index entry + session ID pointer (LB2).
    """
    if not force:
        existing = research_getter(song_identity)
        if existing is not None and getattr(existing, "status", None) == "ok":
            return existing

    meta = meta_getter(song_identity)
    if meta is None:
        return research_upserter(
            song_identity=song_identity,
            status="error",
            error="missing track metadata",
        )

    prior = context_searcher(
        keywords=_extract_keywords(meta),
        exclude_song_identities={song_identity},
        limit=5,
    )
    prompt = build_research_prompt(meta, prior)

    session_id: str | None = None
    try:
        # Scheduled research always runs as FCM's service subject (no on_behalf_of).
        started = whagent_client.start_session(
            agent_id=MUSIC_RESEARCHER_AGENT_ID,
            first_turn=prompt,
            on_behalf_of=None,
        )
        session_id = getattr(started, "session_id", started)
        deadline = time.monotonic() + poll_timeout_seconds
        while True:
            session = whagent_client.get_session(session_id)
            state = getattr(session, "state", _SESSION_STATE_DONE)
            if state != _SESSION_STATE_RUNNING:
                break
            if time.monotonic() >= deadline:
                raise TimeoutError(f"whagent session {session_id} timed out")
            sleep_fn(poll_interval_seconds)

        raw_reply = whagent_client.latest_assistant_message(session_id)
        if isinstance(raw_reply, tuple):
            reply = raw_reply[0] or ""
        else:
            reply = raw_reply or ""
        parsed = parse_research_output(reply)
        return research_upserter(
            song_identity=song_identity,
            whagent_session_id=session_id,
            topics=parsed.topics,
            themes=parsed.themes,
            genres=parsed.genres,
            connections=parsed.connections,
            research_blurb=parsed.research_blurb,
            status="ok",
            error=None,
        )
    except Exception as exc:
        logger.warning("research failed for %s: %s", song_identity, exc)
        return research_upserter(
            song_identity=song_identity,
            whagent_session_id=session_id,
            status="error",
            error=str(exc),
        )


def build_roundup_prompt(
    *,
    tracks: list[RoundupCandidate],
    metadata_by_id: dict[str, Any],
    research_by_id: dict[str, Any],
    submitter_names: dict[str, str],
    reaction_scores: dict[str, int] | None = None,
) -> tuple[str, PlaceholderMap]:
    """Build the Sunday curator prompt using opaque member/URL placeholders."""
    placeholders = PlaceholderMap()
    scores = reaction_scores or {}
    lines = [
        "Write this Sunday's short whale-themed music curator round-up.",
        "Keep it punchy like a newspaper blurb for Slack, tying the tracks together.",
        "Use the exact {{MEMBER_N}} and {{TRACK_URL_N}} tokens verbatim — never invent names or URLs.",
        "",
        "Selected tracks:",
    ]
    for idx, track in enumerate(tracks, start=1):
        meta = metadata_by_id.get(track.song_identity)
        research = research_by_id.get(track.song_identity)
        url_token = placeholders.url(track.url)
        title = getattr(meta, "title", None) or track.song_identity
        artist = getattr(meta, "artist", None) or "unknown artist"
        line = f"{idx}. [{track.bucket}] \"{title}\" by {artist} ({url_token})"
        if track.submitter_id:
            display = submitter_names.get(track.submitter_id, "a community member")
            member_token = placeholders.member(track.submitter_id, display)
            line += f" — shared by {member_token}"
        score = scores.get(track.song_identity, track.reaction_score)
        if score:
            line += f" | community reaction score: {score}"
        lines.append(line)

        if research is not None:
            blurb = (getattr(research, "research_blurb", "") or "").strip()
            topics = ", ".join(getattr(research, "topics", []) or [])
            connections = ", ".join(getattr(research, "connections", []) or [])
            if blurb:
                lines.append(f"   research: {blurb}")
            if topics or connections:
                lines.append(f"   tags: [{topics}] links: [{connections}]")

    return "\n".join(lines), placeholders

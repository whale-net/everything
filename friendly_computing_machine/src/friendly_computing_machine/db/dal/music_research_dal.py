"""DAL for the structured topic/theme/context research index (M11 MP2).

Preserves LB2: stores only normalized tags, short blurb, cross-track
connections, and the whagent_net session ID pointer — never raw transcripts.
"""

import datetime
from typing import Optional

from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_research import (
    MusicTrackResearch,
)


def get_track_research(
    song_identity: str, session: Optional[Session] = None
) -> MusicTrackResearch | None:
    def _q(s: Session) -> MusicTrackResearch | None:
        return s.exec(
            select(MusicTrackResearch).where(
                MusicTrackResearch.song_identity == song_identity
            )
        ).first()

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)


def get_track_research_bulk(
    song_identities: list[str], session: Optional[Session] = None
) -> dict[str, MusicTrackResearch]:
    if not song_identities:
        return {}

    def _q(s: Session) -> dict[str, MusicTrackResearch]:
        rows = s.exec(
            select(MusicTrackResearch).where(
                MusicTrackResearch.song_identity.in_(song_identities)
            )
        ).all()
        return {row.song_identity: row for row in rows}

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)


def upsert_track_research(
    *,
    song_identity: str,
    whagent_session_id: str | None = None,
    topics: list[str] | None = None,
    themes: list[str] | None = None,
    genres: list[str] | None = None,
    connections: list[str] | None = None,
    research_blurb: str | None = None,
    status: str = "ok",
    error: str | None = None,
    researched_at: datetime.datetime | None = None,
    session: Optional[Session] = None,
) -> MusicTrackResearch:
    now = datetime.datetime.now(datetime.timezone.utc)

    def _write(s: Session) -> MusicTrackResearch:
        row = s.exec(
            select(MusicTrackResearch).where(
                MusicTrackResearch.song_identity == song_identity
            )
        ).first()
        if row is None:
            row = MusicTrackResearch(
                song_identity=song_identity,
                whagent_session_id=whagent_session_id,
                topics=topics or [],
                themes=themes or [],
                genres=genres or [],
                connections=connections or [],
                research_blurb=research_blurb,
                status=status,
                error=error,
                researched_at=researched_at or (now if status == "ok" else None),
                created_at=now,
                updated_at=now,
            )
            s.add(row)
        else:
            if whagent_session_id is not None:
                row.whagent_session_id = whagent_session_id
            if topics is not None:
                row.topics = topics
            if themes is not None:
                row.themes = themes
            if genres is not None:
                row.genres = genres
            if connections is not None:
                row.connections = connections
            if research_blurb is not None:
                row.research_blurb = research_blurb
            row.status = status
            row.error = error
            row.researched_at = researched_at or (now if status == "ok" else row.researched_at)
            row.updated_at = now
        s.flush()
        s.refresh(row)
        return row

    if session is not None:
        return _write(session)
    with SessionManager() as s:
        row = _write(s)
        s.commit()
        s.refresh(row)
        return row


def list_failed_track_research(
    limit: int = 20, session: Optional[Session] = None
) -> list[MusicTrackResearch]:
    def _q(s: Session) -> list[MusicTrackResearch]:
        return list(
            s.exec(
                select(MusicTrackResearch)
                .where(MusicTrackResearch.status == "error")
                .order_by(MusicTrackResearch.updated_at.desc())
                .limit(limit)
            ).all()
        )

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)


def search_context_index(
    *,
    keywords: list[str] | None = None,
    exclude_song_identities: set[str] | None = None,
    limit: int = 8,
    session: Optional[Session] = None,
) -> list[MusicTrackResearch]:
    """Return prior completed research entries ranked by tag/theme/genre overlap."""
    terms = {k.strip().lower() for k in (keywords or []) if k and k.strip()}
    excluded = exclude_song_identities or set()

    def _q(s: Session) -> list[MusicTrackResearch]:
        rows = list(
            s.exec(
                select(MusicTrackResearch)
                .where(MusicTrackResearch.status == "ok")
                .order_by(MusicTrackResearch.researched_at.desc())
                .limit(200)
            ).all()
        )
        rows = [r for r in rows if r.song_identity not in excluded]
        if not terms:
            return rows[:limit]

        scored: list[tuple[int, MusicTrackResearch]] = []
        for row in rows:
            haystack = set()
            for bucket in (row.topics, row.themes, row.genres, row.connections):
                for item in bucket or []:
                    haystack.add(item.strip().lower())
            blurb = (row.research_blurb or "").lower()
            score = sum(
                2 if t in haystack else (1 if t in blurb else 0)
                for t in terms
            )
            if score > 0:
                scored.append((score, row))
        scored.sort(key=lambda pair: pair[0], reverse=True)
        if not scored:
            return rows[:limit]
        return [row for _, row in scored[:limit]]

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)

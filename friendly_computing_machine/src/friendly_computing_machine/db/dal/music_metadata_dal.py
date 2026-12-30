"""DAL for normalized track metadata cached by canonical song identity."""

import datetime
from typing import Optional

from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_metadata import (
    MusicTrackMetadata,
)


def get_track_metadata(
    song_identity: str, session: Optional[Session] = None
) -> MusicTrackMetadata | None:
    def _q(s: Session) -> MusicTrackMetadata | None:
        return s.exec(
            select(MusicTrackMetadata).where(
                MusicTrackMetadata.song_identity == song_identity
            )
        ).first()

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)


def get_track_metadata_bulk(
    song_identities: list[str], session: Optional[Session] = None
) -> dict[str, MusicTrackMetadata]:
    if not song_identities:
        return {}

    def _q(s: Session) -> dict[str, MusicTrackMetadata]:
        rows = s.exec(
            select(MusicTrackMetadata).where(
                MusicTrackMetadata.song_identity.in_(song_identities)
            )
        ).all()
        return {row.song_identity: row for row in rows}

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)


def upsert_track_metadata(
    *,
    song_identity: str,
    platform: str,
    canonical_url: str,
    provider_track_id: str | None = None,
    title: str | None = None,
    artist: str | None = None,
    album: str | None = None,
    thumbnail_url: str | None = None,
    source_provider: str | None = None,
    fetch_status: str = "ok",
    fetch_error: str | None = None,
    fetched_at: datetime.datetime | None = None,
    session: Optional[Session] = None,
) -> MusicTrackMetadata:
    now = datetime.datetime.now(datetime.timezone.utc)

    def _write(s: Session) -> MusicTrackMetadata:
        row = s.exec(
            select(MusicTrackMetadata).where(
                MusicTrackMetadata.song_identity == song_identity
            )
        ).first()
        if row is None:
            row = MusicTrackMetadata(
                song_identity=song_identity,
                platform=platform,
                provider_track_id=provider_track_id,
                title=title,
                artist=artist,
                album=album,
                canonical_url=canonical_url,
                thumbnail_url=thumbnail_url,
                source_provider=source_provider,
                fetch_status=fetch_status,
                fetch_error=fetch_error,
                fetched_at=fetched_at or now,
                created_at=now,
                updated_at=now,
            )
            s.add(row)
        else:
            row.platform = platform
            row.provider_track_id = provider_track_id
            row.title = title if title is not None else row.title
            row.artist = artist if artist is not None else row.artist
            row.album = album if album is not None else row.album
            row.canonical_url = canonical_url
            row.thumbnail_url = (
                thumbnail_url if thumbnail_url is not None else row.thumbnail_url
            )
            row.source_provider = source_provider
            row.fetch_status = fetch_status
            row.fetch_error = fetch_error
            row.fetched_at = fetched_at or now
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


def list_failed_track_metadata(
    limit: int = 20, session: Optional[Session] = None
) -> list[MusicTrackMetadata]:
    def _q(s: Session) -> list[MusicTrackMetadata]:
        return list(
            s.exec(
                select(MusicTrackMetadata)
                .where(MusicTrackMetadata.fetch_status == "error")
                .order_by(MusicTrackMetadata.updated_at.desc())
                .limit(limit)
            ).all()
        )

    if session is not None:
        return _q(session)
    with SessionManager() as s:
        return _q(s)

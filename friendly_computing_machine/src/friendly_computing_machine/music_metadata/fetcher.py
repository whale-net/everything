"""Free, no-API-key track metadata fetcher and platform normalizer (M11 MP1).

Supports Spotify, YouTube, SoundCloud, Bandcamp, Apple Music, and generic URLs
using unauthenticated oEmbed endpoints with HTML OpenGraph/<title> fallback.
"""

from __future__ import annotations

import html
import logging
import random
import re
import time
from dataclasses import dataclass
from typing import Any, Callable
from urllib.parse import quote, urlsplit

import requests

from friendly_computing_machine.src.friendly_computing_machine.db.dal.music_poll_selection import (
    song_identity as normalize_song_identity,
)

logger = logging.getLogger(__name__)

DEFAULT_TIMEOUT_SECONDS = 8.0
DEFAULT_MAX_RETRIES = 2
USER_AGENT = "friendly-computing-machine/1.0 (metadata-fetcher)"

_OEMBED_ENDPOINTS: dict[str, str] = {
    "youtube": "https://www.youtube.com/oembed?format=json&url=",
    "spotify": "https://open.spotify.com/oembed?url=",
    "soundcloud": "https://soundcloud.com/oembed?format=json&url=",
}

_META_TAG_RE = re.compile(
    r"<meta\s+[^>]*?(?:property|name)=[\"'](?P<key>[^\"']+)[\"'][^>]*?content=[\"'](?P<val>[^\"']*)[\"'][^>]*?/?>",
    re.IGNORECASE,
)
_META_TAG_REV_RE = re.compile(
    r"<meta\s+[^>]*?content=[\"'](?P<val>[^\"']*)[\"'][^>]*?(?:property|name)=[\"'](?P<key>[^\"']+)[\"'][^>]*?/?>",
    re.IGNORECASE,
)
_TITLE_TAG_RE = re.compile(r"<title[^>]*>(?P<title>.*?)</title>", re.IGNORECASE | re.DOTALL)


@dataclass(frozen=True)
class NormalizedTrackMetadata:
    song_identity: str
    platform: str
    provider_track_id: str | None
    title: str | None
    artist: str | None
    album: str | None
    canonical_url: str
    thumbnail_url: str | None
    source_provider: str | None
    fetch_status: str  # "ok" | "error"
    fetch_error: str | None = None


def detect_platform(url: str) -> tuple[str, str | None]:
    """Return (platform, provider_track_id) for a music URL."""
    ident = normalize_song_identity(url)
    if ident.startswith("spotify:"):
        return ("spotify", ident.split(":", 1)[1] or None)
    if ident.startswith("youtube:"):
        return ("youtube", ident.split(":", 1)[1] or None)

    parts = urlsplit(url.strip())
    host = (parts.hostname or "").lower()
    if host.endswith("soundcloud.com"):
        track_id = parts.path.strip("/") or None
        return ("soundcloud", track_id)
    if host.endswith("bandcamp.com"):
        track_id = parts.path.strip("/") or None
        return ("bandcamp", track_id)
    if host in {"music.apple.com", "itunes.apple.com"}:
        # e.g. /us/album/song-name/123456?i=7890
        track_id = parts.path.strip("/") or None
        return ("apple_music", track_id)
    return ("generic", None)


def split_artist_title(raw_title: str | None, fallback_artist: str | None = None) -> tuple[str | None, str | None]:
    """Best-effort split of 'Artist - Title' strings without overwriting a known artist."""
    if not raw_title:
        return (None, fallback_artist)
    cleaned = html.unescape(raw_title).strip()
    if fallback_artist:
        return (cleaned, html.unescape(fallback_artist).strip())
    for sep in (" - ", " – ", " — ", " by "):
        if sep in cleaned:
            left, right = cleaned.split(sep, 1)
            if left.strip() and right.strip():
                if sep == " by ":
                    return (right.strip(), left.strip())
                return (right.strip(), left.strip())
    return (cleaned, None)


def parse_html_meta(body: str) -> dict[str, str]:
    """Extract OpenGraph/standard meta tags and <title> from HTML."""
    meta: dict[str, str] = {}
    for pattern in (_META_TAG_RE, _META_TAG_REV_RE):
        for match in pattern.finditer(body):
            key = match.group("key").strip().lower()
            val = html.unescape(match.group("val")).strip()
            if key and val and key not in meta:
                meta[key] = val
    title_match = _TITLE_TAG_RE.search(body)
    if title_match and "title" not in meta:
        meta["title"] = html.unescape(re.sub(r"\s+", " ", title_match.group("title"))).strip()
    return meta


def _request_with_backoff(
    url: str,
    *,
    http_get: Callable[..., Any],
    timeout: float,
    max_retries: int,
    sleep_fn: Callable[[float], None],
) -> Any:
    last_exc: Exception | None = None
    for attempt in range(max_retries + 1):
        try:
            resp = http_get(
                url,
                timeout=timeout,
                headers={"User-Agent": USER_AGENT},
                allow_redirects=True,
            )
            status = getattr(resp, "status_code", 200)
            if status in (429,) or 500 <= status < 600:
                if attempt < max_retries:
                    delay = (0.5 * (2**attempt)) + random.uniform(0.0, 0.25)
                    sleep_fn(delay)
                    continue
            return resp
        except Exception as exc:
            last_exc = exc
            if attempt < max_retries:
                delay = (0.5 * (2**attempt)) + random.uniform(0.0, 0.25)
                sleep_fn(delay)
                continue
            raise
    if last_exc is not None:
        raise last_exc
    raise RuntimeError(f"failed to fetch {url}")


def _fetch_oembed(
    platform: str,
    url: str,
    *,
    http_get: Callable[..., Any],
    timeout: float,
    max_retries: int,
    sleep_fn: Callable[[float], None],
) -> dict[str, Any] | None:
    endpoint = _OEMBED_ENDPOINTS.get(platform)
    if not endpoint:
        return None
    resp = _request_with_backoff(
        endpoint + quote(url, safe=""),
        http_get=http_get,
        timeout=timeout,
        max_retries=max_retries,
        sleep_fn=sleep_fn,
    )
    if getattr(resp, "status_code", 0) != 200:
        return None
    data = resp.json()
    if not isinstance(data, dict):
        return None
    return data


def _fetch_html_meta(
    url: str,
    *,
    http_get: Callable[..., Any],
    timeout: float,
    max_retries: int,
    sleep_fn: Callable[[float], None],
) -> tuple[dict[str, str], str]:
    resp = _request_with_backoff(
        url,
        http_get=http_get,
        timeout=timeout,
        max_retries=max_retries,
        sleep_fn=sleep_fn,
    )
    status = getattr(resp, "status_code", 0)
    if status != 200:
        raise RuntimeError(f"HTTP {status} fetching {url}")
    final_url = getattr(resp, "url", None) or url
    body = getattr(resp, "text", "") or ""
    return parse_html_meta(body), final_url


def fetch_track_metadata(
    url: str,
    *,
    http_get: Callable[..., Any] = requests.get,
    timeout: float = DEFAULT_TIMEOUT_SECONDS,
    max_retries: int = DEFAULT_MAX_RETRIES,
    sleep_fn: Callable[[float], None] = time.sleep,
) -> NormalizedTrackMetadata:
    """Resolve normalized metadata for a track URL using free/no-key sources.

    Tries platform oEmbed first when available, then falls back to HTML
    OpenGraph/<title> meta tags. Never raises on fetch errors — returns a
    NormalizedTrackMetadata record with fetch_status='error'.
    """
    raw_url = url.strip()
    ident = normalize_song_identity(raw_url)
    platform, provider_track_id = detect_platform(raw_url)

    errors: list[str] = []

    if platform in _OEMBED_ENDPOINTS:
        try:
            payload = _fetch_oembed(
                platform,
                raw_url,
                http_get=http_get,
                timeout=timeout,
                max_retries=max_retries,
                sleep_fn=sleep_fn,
            )
            if payload:
                title, artist = split_artist_title(
                    payload.get("title"), payload.get("author_name")
                )
                return NormalizedTrackMetadata(
                    song_identity=ident,
                    platform=platform,
                    provider_track_id=provider_track_id,
                    title=title,
                    artist=artist,
                    album=None,
                    canonical_url=raw_url,
                    thumbnail_url=payload.get("thumbnail_url"),
                    source_provider=f"{platform}_oembed",
                    fetch_status="ok",
                )
        except Exception as exc:
            errors.append(f"oembed: {exc}")
            logger.debug("oembed failed for %s (%s): %s", platform, raw_url, exc)

    try:
        meta, final_url = _fetch_html_meta(
            raw_url,
            http_get=http_get,
            timeout=timeout,
            max_retries=max_retries,
            sleep_fn=sleep_fn,
        )
        raw_title = meta.get("og:title") or meta.get("twitter:title") or meta.get("title")
        raw_artist = (
            meta.get("music:musician")
            or meta.get("music:musician_description")
            or meta.get("author")
        )
        album = meta.get("music:album")
        title, artist = split_artist_title(raw_title, raw_artist)
        canonical_url = meta.get("og:url") or final_url or raw_url
        return NormalizedTrackMetadata(
            song_identity=ident,
            platform=platform,
            provider_track_id=provider_track_id,
            title=title,
            artist=artist,
            album=album,
            canonical_url=canonical_url,
            thumbnail_url=meta.get("og:image") or meta.get("twitter:image"),
            source_provider="html_opengraph",
            fetch_status="ok",
        )
    except Exception as exc:
        errors.append(f"html: {exc}")
        return NormalizedTrackMetadata(
            song_identity=ident,
            platform=platform,
            provider_track_id=provider_track_id,
            title=None,
            artist=None,
            album=None,
            canonical_url=raw_url,
            thumbnail_url=None,
            source_provider=None,
            fetch_status="error",
            fetch_error="; ".join(errors),
        )

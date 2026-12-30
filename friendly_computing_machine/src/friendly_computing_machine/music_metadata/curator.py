"""Sunday curator round-up helpers: placeholders, selection, <skip-reply>, and research parsing (M11 MP2)."""

from __future__ import annotations

import json
import random
import re
from collections import Counter
from dataclasses import dataclass, field
from typing import Any, Callable

import requests

SKIP_REPLY_SENTINEL = "<skip-reply>"
MIN_ROUNDUP_TRACKS = 3
MAX_ROUNDUP_TRACKS = 5
MAX_PER_SUBMITTER = 2
DEFAULT_LINK_CHECK_TIMEOUT = 5.0

_FENCE_RE = re.compile(r"^```(?:json)?\s*|\s*```$", re.IGNORECASE)


def is_skip_reply(text: str | None) -> bool:
    """Return True when the agent output signals a silent thread turn."""
    return (text or "").strip() == SKIP_REPLY_SENTINEL


@dataclass
class PlaceholderMap:
    """Opaque tokens passed to LLMs instead of real member names or URLs."""

    member_tokens: dict[str, str] = field(default_factory=dict)  # {{MEMBER_N}} -> display name
    url_tokens: dict[str, str] = field(default_factory=dict)  # {{TRACK_URL_N}} -> canonical URL
    _member_reverse: dict[str, str] = field(default_factory=dict)
    _url_reverse: dict[str, str] = field(default_factory=dict)

    def member(self, user_key: str, display_name: str) -> str:
        if user_key in self._member_reverse:
            return self._member_reverse[user_key]
        token = f"{{{{MEMBER_{len(self.member_tokens) + 1}}}}}"
        # Strip leading @ to guarantee no Slack pings are ever emitted.
        safe_name = display_name.strip().lstrip("@") or "a community member"
        self.member_tokens[token] = safe_name
        self._member_reverse[user_key] = token
        return token

    def url(self, canonical_url: str) -> str:
        if canonical_url in self._url_reverse:
            return self._url_reverse[canonical_url]
        token = f"{{{{TRACK_URL_{len(self.url_tokens) + 1}}}}}"
        self.url_tokens[token] = canonical_url
        self._url_reverse[canonical_url] = token
        return token

    def apply(self, text: str) -> str:
        """Substitute verified display names and canonical URLs into LLM output."""
        out = text
        for token, value in self.member_tokens.items():
            out = out.replace(token, value)
        for token, value in self.url_tokens.items():
            out = out.replace(token, value)
        return out


@dataclass(frozen=True)
class ParsedResearchOutput:
    topics: list[str]
    themes: list[str]
    genres: list[str]
    connections: list[str]
    research_blurb: str


def _clean_str_list(value: Any, limit: int = 6) -> list[str]:
    if not isinstance(value, list):
        return []
    out: list[str] = []
    seen: set[str] = set()
    for item in value:
        if not isinstance(item, str):
            continue
        cleaned = item.strip().lower()
        if cleaned and cleaned not in seen:
            seen.add(cleaned)
            out.append(cleaned)
        if len(out) >= limit:
            break
    return out


def parse_research_output(raw_text: str) -> ParsedResearchOutput:
    """Parse structured JSON returned by music-researcher with a safe text fallback."""
    cleaned = _FENCE_RE.sub("", (raw_text or "").strip()).strip()
    try:
        data = json.loads(cleaned)
        if isinstance(data, dict):
            blurb = data.get("research_blurb")
            return ParsedResearchOutput(
                topics=_clean_str_list(data.get("topics")),
                themes=_clean_str_list(data.get("themes")),
                genres=_clean_str_list(data.get("genres")),
                connections=_clean_str_list(data.get("connections")),
                research_blurb=str(blurb).strip() if blurb else "",
            )
    except Exception:
        pass
    return ParsedResearchOutput(
        topics=[],
        themes=[],
        genres=[],
        connections=[],
        research_blurb=cleaned[:1000],
    )


def verify_url_reachable(
    url: str,
    *,
    http_head: Callable[..., Any] = requests.head,
    timeout: float = DEFAULT_LINK_CHECK_TIMEOUT,
) -> bool:
    """Return True if a recommended track URL responds with HTTP < 400."""
    try:
        resp = http_head(url, timeout=timeout, allow_redirects=True)
        return int(getattr(resp, "status_code", 500)) < 400
    except Exception:
        return False


@dataclass(frozen=True)
class RoundupCandidate:
    """One candidate track for the Sunday round-up."""

    song_identity: str
    url: str
    submitter_id: str  # empty string for new recommended tracks
    bucket: str  # "new" | "recent" | "historical"
    appearance_count: int = 0
    reaction_score: int = 0


def select_roundup_tracks(
    *,
    new_tracks: list[RoundupCandidate],
    recent_tracks: list[RoundupCandidate],
    historical_tracks: list[RoundupCandidate],
    recently_featured_ids: set[str] | None = None,
    max_tracks: int = MAX_ROUNDUP_TRACKS,
    min_tracks: int = MIN_ROUNDUP_TRACKS,
    rng: random.Random | None = None,
) -> list[RoundupCandidate]:
    """Select up to 5 tracks: >=1 new, >=1 recent, >=1 historical.

    Returns an empty list (skip cleanly) when fewer than min_tracks eligible
    tracks exist. Honors LB8 no-repeat history and the 2-per-submitter cap.
    """
    picker = rng or random.Random()
    blocked = set(recently_featured_ids or set())
    picked: list[RoundupCandidate] = []
    picked_ids: set[str] = set()
    submitter_counts: Counter[str] = Counter()

    def _rank(items: list[RoundupCandidate]) -> list[RoundupCandidate]:
        eligible = [c for c in items if c.song_identity not in blocked and c.song_identity not in picked_ids]
        # Prefer least-featured first, then higher reaction score, random tie-break.
        keyed = [(c.appearance_count, -c.reaction_score, picker.random(), c) for c in eligible]
        keyed.sort(key=lambda t: (t[0], t[1], t[2]))
        return [t[3] for t in keyed]

    def _can_take(c: RoundupCandidate) -> bool:
        if c.song_identity in picked_ids or c.song_identity in blocked:
            return False
        if c.submitter_id and submitter_counts[c.submitter_id] >= MAX_PER_SUBMITTER:
            return False
        return True

    def _take(c: RoundupCandidate) -> None:
        picked.append(c)
        picked_ids.add(c.song_identity)
        if c.submitter_id:
            submitter_counts[c.submitter_id] += 1

    # Guarantee >=1 from each required bucket when available.
    for pool in (new_tracks, recent_tracks, historical_tracks):
        for candidate in _rank(pool):
            if _can_take(candidate):
                _take(candidate)
                break

    # Fill remaining slots up to max_tracks across all remaining pools.
    remaining = _rank(recent_tracks + historical_tracks + new_tracks)
    # First pass prefers distinct submitters; second pass allows up to cap.
    for require_distinct in (True, False):
        if len(picked) >= max_tracks:
            break
        for candidate in remaining:
            if len(picked) >= max_tracks:
                break
            if not _can_take(candidate):
                continue
            if require_distinct and candidate.submitter_id and submitter_counts[candidate.submitter_id] >= 1:
                continue
            _take(candidate)

    if len(picked) < min_tracks:
        return []
    return picked

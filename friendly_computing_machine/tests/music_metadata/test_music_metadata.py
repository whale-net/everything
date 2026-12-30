"""Unit tests for M11 music metadata fetcher, curator helpers, and /whale-admin music."""

import random
from unittest.mock import MagicMock

from friendly_computing_machine.src.friendly_computing_machine.music_metadata import (
    PlaceholderMap,
    RoundupCandidate,
    detect_platform,
    fetch_track_metadata,
    is_skip_reply,
    parse_html_meta,
    parse_research_output,
    select_roundup_tracks,
    split_artist_title,
)


class _FakeResp:
    def __init__(self, status_code=200, json_data=None, text="", url=""):
        self.status_code = status_code
        self._json_data = json_data
        self.text = text
        self.url = url

    def json(self):
        return self._json_data


def test_detect_platform_all_supported():
    assert detect_platform("https://open.spotify.com/track/4uLU6hMCjMI75M1A2tKUQC") == (
        "spotify",
        "4uLU6hMCjMI75M1A2tKUQC",
    )
    assert detect_platform("https://youtu.be/dQw4w9WgXcQ") == ("youtube", "dQw4w9WgXcQ")
    assert detect_platform("https://soundcloud.com/artist/song") == (
        "soundcloud",
        "artist/song",
    )
    assert detect_platform("https://artist.bandcamp.com/track/cool-song") == (
        "bandcamp",
        "track/cool-song",
    )
    assert detect_platform("https://music.apple.com/us/album/foo/12345") == (
        "apple_music",
        "us/album/foo/12345",
    )
    assert detect_platform("https://example.com/song") == ("generic", None)


def test_split_artist_title():
    assert split_artist_title("Daft Punk - One More Time") == (
        "One More Time",
        "Daft Punk",
    )
    assert split_artist_title("Track Name", "Explicit Artist") == (
        "Track Name",
        "Explicit Artist",
    )


def test_parse_html_meta_opengraph_and_title():
    html = """
    <html><head>
      <meta property="og:title" content="Cool Song &amp; Friends" />
      <meta name="music:musician" content="The Band" />
      <meta property="og:image" content="https://img.example/cover.jpg" />
      <title>Fallback Title</title>
    </head></html>
    """
    meta = parse_html_meta(html)
    assert meta["og:title"] == "Cool Song & Friends"
    assert meta["music:musician"] == "The Band"
    assert meta["og:image"] == "https://img.example/cover.jpg"
    assert meta["title"] == "Fallback Title"


def test_fetch_track_metadata_oembed_youtube():
    def fake_get(url, **kwargs):
        assert "youtube.com/oembed" in url
        return _FakeResp(
            200,
            json_data={
                "title": "Never Gonna Give You Up",
                "author_name": "Rick Astley",
                "thumbnail_url": "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg",
            },
        )

    res = fetch_track_metadata(
        "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
        http_get=fake_get,
        sleep_fn=lambda _: None,
    )
    assert res.fetch_status == "ok"
    assert res.platform == "youtube"
    assert res.source_provider == "youtube_oembed"
    assert res.title == "Never Gonna Give You Up"
    assert res.artist == "Rick Astley"


def test_fetch_track_metadata_falls_back_to_opengraph_and_retries_429():
    calls = {"n": 0}

    def fake_get(url, **kwargs):
        calls["n"] += 1
        if calls["n"] == 1:
            return _FakeResp(429)
        return _FakeResp(
            200,
            text='<meta property="og:title" content="Bandcamp Artist - Deep Cut" />',
            url=url,
        )

    res = fetch_track_metadata(
        "https://band.bandcamp.com/track/deep-cut",
        http_get=fake_get,
        sleep_fn=lambda _: None,
    )
    assert calls["n"] == 2
    assert res.fetch_status == "ok"
    assert res.platform == "bandcamp"
    assert res.source_provider == "html_opengraph"
    assert res.title == "Deep Cut"
    assert res.artist == "Bandcamp Artist"


def test_fetch_track_metadata_error_never_raises():
    def boom(url, **kwargs):
        raise ConnectionError("network down")

    res = fetch_track_metadata(
        "https://example.com/track",
        http_get=boom,
        max_retries=1,
        sleep_fn=lambda _: None,
    )
    assert res.fetch_status == "error"
    assert "network down" in (res.fetch_error or "")


def test_placeholders_strip_at_and_substitute_urls():
    pm = PlaceholderMap()
    m1 = pm.member("U1", "@Alice")
    u1 = pm.url("https://open.spotify.com/track/abc")
    assert m1 == "{{MEMBER_1}}"
    assert u1 == "{{TRACK_URL_1}}"
    # Same key reuses token
    assert pm.member("U1", "@Alice") == m1
    rendered = pm.apply(f"Shoutout {m1} for {u1}!")
    assert rendered == "Shoutout Alice for https://open.spotify.com/track/abc!"
    assert "@" not in rendered


def test_is_skip_reply():
    assert is_skip_reply("<skip-reply>")
    assert is_skip_reply("  <skip-reply>\n")
    assert not is_skip_reply("Great track!")
    assert not is_skip_reply("")
    assert not is_skip_reply(None)


def test_parse_research_output_json_and_fallback():
    parsed = parse_research_output(
        '```json\n{"topics":["Synth-Pop","80s"],"themes":["nostalgia"],"genres":["pop"],"connections":["a-ha"],"research_blurb":"Classic synth anthem."}\n```'
    )
    assert parsed.topics == ["synth-pop", "80s"]
    assert parsed.genres == ["pop"]
    assert parsed.research_blurb == "Classic synth anthem."

    fallback = parse_research_output("plain text note")
    assert fallback.topics == []
    assert fallback.research_blurb == "plain text note"


def test_select_roundup_tracks_guarantees_mix_and_skips_under_min():
    new = [RoundupCandidate("new:1", "https://ex/n1", "", "new")]
    recent = [
        RoundupCandidate("rec:1", "https://ex/r1", "U1", "recent", reaction_score=5),
        RoundupCandidate("rec:2", "https://ex/r2", "U2", "recent"),
    ]
    hist = [
        RoundupCandidate("his:1", "https://ex/h1", "U3", "historical"),
        RoundupCandidate("his:2", "https://ex/h2", "U4", "historical"),
        RoundupCandidate("his:3", "https://ex/h3", "U5", "historical"),
    ]
    picked = select_roundup_tracks(
        new_tracks=new,
        recent_tracks=recent,
        historical_tracks=hist,
        recently_featured_ids={"his:3"},
        rng=random.Random(42),
    )
    assert len(picked) == 5
    buckets = {c.bucket for c in picked}
    assert {"new", "recent", "historical"}.issubset(buckets)
    assert "his:3" not in {c.song_identity for c in picked}

    # Under MIN_ROUNDUP_TRACKS (3) skips cleanly
    empty = select_roundup_tracks(
        new_tracks=new,
        recent_tracks=recent[:1],
        historical_tracks=[],
        rng=random.Random(42),
    )
    assert empty == []

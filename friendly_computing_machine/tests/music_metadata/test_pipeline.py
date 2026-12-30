"""Unit tests for M11 metadata caching, per-post research pipeline, and round-up prompt builder."""

from types import SimpleNamespace

from friendly_computing_machine.src.friendly_computing_machine.music_metadata import (
    MUSIC_RESEARCHER_AGENT_ID,
    NormalizedTrackMetadata,
    RoundupCandidate,
    build_research_prompt,
    build_roundup_prompt,
    ensure_track_metadata,
    research_track,
)


def test_ensure_track_metadata_uses_cache_and_force_refetches():
    calls = {"n": 0}
    store = {}

    def fake_fetcher(url):
        calls["n"] += 1
        return NormalizedTrackMetadata(
            song_identity="spotify:abc",
            platform="spotify",
            provider_track_id="abc",
            title="Track",
            artist="Artist",
            album=None,
            canonical_url=url,
            thumbnail_url=None,
            source_provider="spotify_oembed",
            fetch_status="ok",
        )

    def fake_get(ident):
        return store.get(ident)

    def fake_upsert(**kwargs):
        row = SimpleNamespace(**kwargs)
        store[kwargs["song_identity"]] = row
        return row

    url = "https://open.spotify.com/track/abc"
    r1 = ensure_track_metadata(url, fetcher=fake_fetcher, getter=fake_get, upserter=fake_upsert)
    assert r1.fetch_status == "ok"
    assert calls["n"] == 1

    # Cache hit skips fetcher.
    r2 = ensure_track_metadata(url, fetcher=fake_fetcher, getter=fake_get, upserter=fake_upsert)
    assert r2.title == "Track"
    assert calls["n"] == 1

    # force=True bypasses cache.
    ensure_track_metadata(url, force=True, fetcher=fake_fetcher, getter=fake_get, upserter=fake_upsert)
    assert calls["n"] == 2


def test_research_track_uses_service_subject_and_seeds_context():
    recorded_call = {}

    class _FakeWhagent:
        def start_session(self, *, agent_id, first_turn, on_behalf_of):
            recorded_call["agent_id"] = agent_id
            recorded_call["first_turn"] = first_turn
            recorded_call["on_behalf_of"] = on_behalf_of
            return "sess-123"

        def get_session(self, session_id):
            return SimpleNamespace(state=3)  # DONE

        def latest_assistant_message(self, session_id):
            return (
                '{"topics":["indie","synth"],"themes":["late night"],'
                '"genres":["dream pop"],"connections":["beach house"],'
                '"research_blurb":"Lush atmospheric single."}'
            )

    meta = SimpleNamespace(
        song_identity="spotify:xyz",
        platform="spotify",
        title="Space Song",
        artist="Beach House",
        album="Depression Cherry",
    )
    prior = [
        SimpleNamespace(
            song_identity="spotify:old1",
            topics=["dream pop"],
            themes=["nostalgia"],
            research_blurb="Hazy guitar lines.",
        )
    ]
    saved = {}

    row = research_track(
        "spotify:xyz",
        whagent_client=_FakeWhagent(),
        meta_getter=lambda _: meta,
        research_getter=lambda _: None,
        research_upserter=lambda **kw: saved.update(kw) or SimpleNamespace(**kw),
        context_searcher=lambda **_: prior,
        sleep_fn=lambda _: None,
    )

    assert recorded_call["agent_id"] == MUSIC_RESEARCHER_AGENT_ID
    # Scheduled research runs as FCM service subject with no on_behalf_of (LB3).
    assert recorded_call["on_behalf_of"] is None
    assert "spotify:old1" in recorded_call["first_turn"]
    assert "Beach House" in recorded_call["first_turn"]
    assert row.status == "ok"
    assert row.whagent_session_id == "sess-123"
    assert row.topics == ["indie", "synth"]
    assert saved["research_blurb"] == "Lush atmospheric single."


def test_build_roundup_prompt_never_leaks_member_names_or_urls():
    tracks = [
        RoundupCandidate("spotify:1", "https://open.spotify.com/track/1", "U1", "recent", reaction_score=4),
        RoundupCandidate("spotify:2", "https://open.spotify.com/track/2", "", "new"),
    ]
    meta = {
        "spotify:1": SimpleNamespace(title="Midnight City", artist="M83"),
        "spotify:2": SimpleNamespace(title="Fresh Cut", artist="New Artist"),
    }
    research = {
        "spotify:1": SimpleNamespace(
            research_blurb="Iconic sax riff.",
            topics=["synthwave"],
            connections=["kavinsky"],
        )
    }
    prompt, pm = build_roundup_prompt(
        tracks=tracks,
        metadata_by_id=meta,
        research_by_id=research,
        submitter_names={"U1": "@SecretRealName"},
    )
    assert "SecretRealName" not in prompt
    assert "https://open.spotify.com/track/1" not in prompt
    assert "https://open.spotify.com/track/2" not in prompt
    assert "{{MEMBER_1}}" in prompt
    assert "{{TRACK_URL_1}}" in prompt
    assert "{{TRACK_URL_2}}" in prompt
    rendered = pm.apply("Pick: {{MEMBER_1}} -> {{TRACK_URL_1}}")
    assert rendered == "Pick: SecretRealName -> https://open.spotify.com/track/1"
    assert "@" not in rendered


def test_build_research_prompt_excludes_non_metadata_fields():
    meta = SimpleNamespace(platform="youtube", title="Cool Song", artist="Cool Band", album=None)
    prompt = build_research_prompt(meta, [])
    assert "Cool Song" in prompt
    assert "Cool Band" in prompt
    assert "platform: youtube" in prompt

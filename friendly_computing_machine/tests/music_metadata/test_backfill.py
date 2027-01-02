"""Unit tests for the closed-poll metadata + research backfill."""

import datetime
from types import SimpleNamespace

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.models.base import (
    Base,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (
    MusicPoll,
    MusicPollInstance,
    MusicPollResponse,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
    SlackMessage,
    SlackUser,
)
from friendly_computing_machine.src.friendly_computing_machine.music_metadata.backfill import (
    backfill_closed_poll_tracks,
    closed_poll_song_urls,
)

TABLES = [
    SlackChannel.__table__,
    SlackUser.__table__,
    SlackMessage.__table__,
    MusicPoll.__table__,
    MusicPollInstance.__table__,
    MusicPollResponse.__table__,
]

CHANNEL_SLACK_ID = "C_MUSIC"
ANNOUNCEMENT = ":catjam: any cat jammers? :catjam:"


@pytest.fixture
def session():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(engine, tables=TABLES)
    with Session(engine) as s:
        yield s


def _seed_channel(session, channel_slack_id=CHANNEL_SLACK_ID):
    channel = SlackChannel(
        slack_id=channel_slack_id,
        slack_team_slack_id="T1",
        name="cat-jams",
        channel_type="public_channel",
    )
    session.add(channel)
    session.commit()
    session.refresh(channel)

    user = session.exec(select(SlackUser).where(SlackUser.slack_id == "U1")).first()
    if user is None:
        user = SlackUser(slack_id="U1", name="U1", is_bot=False)
        session.add(user)
        session.commit()
        session.refresh(user)

    poll = MusicPoll(
        slack_channel_id=channel.id,
        start_date=datetime.datetime(2024, 11, 30),
        name="weekly",
    )
    session.add(poll)
    session.commit()
    session.refresh(poll)
    return channel, user, poll


def _window(session, poll, channel, user, ts, next_instance_id=None):
    announcement = SlackMessage(
        slack_id=None,
        slack_team_slack_id="T1",
        slack_channel_slack_id=channel.slack_id,
        slack_user_slack_id=user.slack_id,
        text=ANNOUNCEMENT,
        ts=ts,
        thread_ts=None,
        parent_user_slack_id=None,
        processed_date=None,
        slack_team_id=None,
        slack_channel_id=channel.id,
        slack_user_id=user.id,
        slack_parent_user_id=None,
    )
    session.add(announcement)
    session.commit()
    session.refresh(announcement)
    instance = MusicPollInstance(
        music_poll_id=poll.id,
        slack_message_id=announcement.id,
        created_at=ts,
        next_instance_id=next_instance_id,
    )
    session.add(instance)
    session.commit()
    session.refresh(instance)
    return instance


def _share(session, instance, channel, user, url):
    message = SlackMessage(
        slack_id=None,
        slack_team_slack_id="T1",
        slack_channel_slack_id=channel.slack_id,
        slack_user_slack_id=user.slack_id,
        text=url,
        ts=datetime.datetime(2026, 1, 1, tzinfo=datetime.UTC),
        thread_ts=None,
        parent_user_slack_id=None,
        processed_date=None,
        slack_team_id=None,
        slack_channel_id=channel.id,
        slack_user_id=user.id,
        slack_parent_user_id=None,
    )
    session.add(message)
    session.commit()
    session.refresh(message)
    response = MusicPollResponse(
        music_poll_instance_id=instance.id,
        slack_user_id=user.id,
        slack_message_id=message.id,
        created_at=datetime.datetime(2026, 1, 1, tzinfo=datetime.UTC),
        url=url,
    )
    session.add(response)
    session.commit()
    return response


def test_closed_poll_song_urls_only_includes_closed_windows_and_filters_channel(session):
    channel, user, poll = _seed_channel(session)
    other_channel, other_user, other_poll = _seed_channel(session, "C_OTHER")

    closed = _window(session, poll, channel, user, datetime.datetime(2025, 12, 1, tzinfo=datetime.UTC))
    open_window = _window(session, poll, channel, user, datetime.datetime(2025, 12, 8, tzinfo=datetime.UTC))
    closed.next_instance_id = open_window.id
    session.add(closed)
    session.commit()

    _share(session, closed, channel, user, "https://open.spotify.com/track/AAA?utm_source=x")
    _share(session, closed, channel, user, "https://open.spotify.com/track/AAA")
    _share(session, open_window, channel, user, "https://open.spotify.com/track/OPEN")
    other_closed = _window(session, other_poll, other_channel, other_user, datetime.datetime(2025, 12, 1, tzinfo=datetime.UTC))
    other_open = _window(session, other_poll, other_channel, other_user, datetime.datetime(2025, 12, 8, tzinfo=datetime.UTC))
    other_closed.next_instance_id = other_open.id
    session.add(other_closed)
    session.commit()
    _share(session, other_closed, other_channel, other_user, "https://open.spotify.com/track/OTHER")

    urls = closed_poll_song_urls(session=session)
    assert any("AAA" in u for u in urls)
    assert not any("OPEN" in u for u in urls)

    scoped = closed_poll_song_urls(channel_slack_id=CHANNEL_SLACK_ID, session=session)
    assert all("OTHER" not in u for u in scoped)


def test_backfill_dedupes_identities_and_counts_failures(session):
    channel, user, poll = _seed_channel(session)
    closed = _window(session, poll, channel, user, datetime.datetime(2025, 12, 1, tzinfo=datetime.UTC))
    open_window = _window(session, poll, channel, user, datetime.datetime(2025, 12, 8, tzinfo=datetime.UTC))
    closed.next_instance_id = open_window.id
    session.add(closed)
    session.commit()

    _share(session, closed, channel, user, "https://open.spotify.com/track/AAA?utm_source=x")
    _share(session, closed, channel, user, "https://open.spotify.com/track/AAA")
    _share(session, closed, channel, user, "https://www.youtube.com/watch?v=BBB")
    _share(session, closed, channel, user, "https://www.youtube.com/watch?v=FAIL")

    ensure_calls = []
    research_calls = []

    def fake_ensure(url, force=False):
        ensure_calls.append((url, force))
        if "FAIL" in url:
            return SimpleNamespace(fetch_status="error")
        return SimpleNamespace(fetch_status="ok")

    def fake_research(ident, *, whagent_client, force=False):
        research_calls.append((ident, force))
        return SimpleNamespace(status="ok")

    outcome = backfill_closed_poll_tracks(
        whagent_client=SimpleNamespace(),
        session=session,
        ensure_metadata=fake_ensure,
        run_research=fake_research,
    )

    assert outcome.total == 3  # AAA deduped across tracking params, plus two YT
    assert outcome.metadata_failed == 1
    assert outcome.researched_ok == 2
    assert len(research_calls) == 2
    assert research_calls[0][0].startswith("spotify:")
    assert all(not force for _, force in ensure_calls)


def test_backfill_limit_and_force(session):
    channel, user, poll = _seed_channel(session)
    closed = _window(session, poll, channel, user, datetime.datetime(2025, 12, 1, tzinfo=datetime.UTC))
    open_window = _window(session, poll, channel, user, datetime.datetime(2025, 12, 8, tzinfo=datetime.UTC))
    closed.next_instance_id = open_window.id
    session.add(closed)
    session.commit()

    _share(session, closed, channel, user, "https://open.spotify.com/track/AAA")
    _share(session, closed, channel, user, "https://open.spotify.com/track/BBB")

    def fake_ensure(url, force=False):
        return SimpleNamespace(fetch_status="ok")

    def fake_research(ident, *, whagent_client, force=False):
        return SimpleNamespace(status="ok")

    outcome = backfill_closed_poll_tracks(
        whagent_client=SimpleNamespace(),
        limit=1,
        force=True,
        session=session,
        ensure_metadata=fake_ensure,
        run_research=fake_research,
    )
    assert outcome.total == 1
    assert outcome.researched_ok == 1

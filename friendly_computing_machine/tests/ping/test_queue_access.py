"""Queue visibility and reference resolution: row answers first, Slack only for the rest."""

import datetime
import inspect
import logging
import time

import pytest
from sqlalchemy import event
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine

from friendly_computing_machine.src.friendly_computing_machine.db import util as db_util
from friendly_computing_machine.src.friendly_computing_machine.db.dal.identity_dal import (
    list_slack_identities_for_person,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    add_member,
    create_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    DeclineOutcome,
    JoinOutcome,
    LateInterestOutcome,
    WithdrawOutcome,
    close_queue,
    get_queue_snapshot,
    join_queue,
    open_queue,
    record_decline,
    record_late_interest,
    record_mentions,
    set_queue_message,
    withdraw_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.models.base import Base
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingGroup,
    PingGroupMember,
    PingQueue,
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueSignup,
    PingQueueTag,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackKeycloakIdentity,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_access import (
    NOT_FOUND_TEXT,
    ChooseSlackUser,
    NotFound,
    Resolved,
    SlackUserRef,
    check_visibility,
    resolve_reference,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_reference import (
    make_queue_reference,
)

TEAM = "T0PING"
OTHER_TEAM = "T0OTHER"
CHANNEL = "C0GENERAL"
CREATOR = "U0CREATOR"
ISS = "https://keycloak.example/realms/fcm"
NOW = datetime.datetime(2027, 1, 2, 12, 0, tzinfo=datetime.UTC)
LATER = NOW + datetime.timedelta(minutes=5)
ACCESS_LOGGER = "friendly_computing_machine.src.friendly_computing_machine.ping.queue_access"


class FakeSlack:
    """Serves channel members in pages; can fail a channel or sleep on it."""

    def __init__(self, pages=None, errors=None, sleep_seconds=0.0):
        self.pages = dict(pages or {})
        self.errors = dict(errors or {})
        self.sleep_seconds = sleep_seconds
        self.calls: list[tuple[str, str | None]] = []

    def conversations_members(self, channel=None, cursor=None):
        self.calls.append((channel, cursor))
        if self.sleep_seconds:
            time.sleep(self.sleep_seconds)
        if channel in self.errors:
            raise self.errors[channel]
        pages = self.pages.get(channel, [[]])
        index = 0 if cursor is None else int(cursor)
        next_cursor = str(index + 1) if index + 1 < len(pages) else ""
        return {"members": pages[index], "response_metadata": {"next_cursor": next_cursor}}


def _clients(slack, team=TEAM):
    """client_for_team that serves one workspace and knows no other."""
    return lambda team_id: slack if team_id == team else None


def _deadline(seconds=5.0):
    return time.monotonic() + seconds


@pytest.fixture
def db(monkeypatch):
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    Base.metadata.create_all(
        engine,
        tables=[
            PingGroup.__table__,
            PingGroupMember.__table__,
            PingQueue.__table__,
            PingQueueDecline.__table__,
            PingQueueLateInterest.__table__,
            PingQueueSignup.__table__,
            PingQueueTag.__table__,
            PingQueueMention.__table__,
            SlackKeycloakIdentity.__table__,
        ],
    )
    monkeypatch.setitem(db_util.__GLOBALS, "engine", engine)
    yield engine


def _identity(team, user, sub="sub-alice"):
    return SlackKeycloakIdentity(
        slack_team_id=team, slack_user_id=user, keycloak_iss=ISS, keycloak_sub=sub
    )


def _queue(channel=CHANNEL, team=TEAM, posted=True, now=NOW):
    queue = open_queue(team, channel, CREATOR, datetime.timedelta(minutes=30), now)
    if posted:
        set_queue_message(queue.id, "111.222")
    return queue.id


def _mention(queue_id, user, team=TEAM, reached=True):
    group = create_ping_group(team, f"group-{queue_id}-{user}", CREATOR)
    record_mentions(queue_id, [(group.id, team, user, reached)])


def _signup(queue_id, user, team=TEAM):
    assert join_queue(queue_id, team, user, NOW) == JoinOutcome.JOINED


def _withdrawn_signup(queue_id, user, team=TEAM):
    _signup(queue_id, user, team)
    outcome, _, _ = withdraw_queue(queue_id, team, user, NOW)
    assert outcome == WithdrawOutcome.WITHDRAWN


def _decline(queue_id, user, team=TEAM):
    outcome, _ = record_decline(queue_id, team, user, NOW)
    assert outcome == DeclineOutcome.RECORDED


def _late_interest(queue_id, user, team=TEAM):
    close_queue(queue_id, "creator", CREATOR, LATER)
    outcome, _ = record_late_interest(queue_id, team, user, LATER)
    assert outcome == LateInterestOutcome.RECORDED


def _visible(queue_id, result):
    return set(result.visible_user_ids.get(queue_id, frozenset()))


def _check(queue_id, identities, slack, team=TEAM, deadline=None):
    snap = get_queue_snapshot(queue_id)
    return check_visibility(
        [snap], identities, _clients(slack, team), deadline or _deadline()
    )


def _resolve(text, identities, slack, team=TEAM, deadline=None):
    return resolve_reference(
        text, identities, _clients(slack, team), deadline or _deadline()
    )


# --- rule 2 and 3: a posted message and who may see it ---------------------------


def test_row_answers_settle_each_user_without_asking_slack(db):
    queue_id = _queue()
    _mention(queue_id, "U0MENTION")
    _mention(queue_id, "U0UNREACHED", reached=False)
    _signup(queue_id, "U0SIGNUP")
    _withdrawn_signup(queue_id, "U0WITHDRAWN")
    _decline(queue_id, "U0DECLINE")
    _late_interest(queue_id, "U0LATE")
    identities = [
        _identity(TEAM, u)
        for u in ("U0MENTION", "U0UNREACHED", "U0SIGNUP", "U0WITHDRAWN", "U0DECLINE", "U0LATE")
    ]
    slack = FakeSlack()

    result = _check(queue_id, identities, slack)

    assert _visible(queue_id, result) == {
        "U0MENTION",
        "U0UNREACHED",
        "U0SIGNUP",
        "U0WITHDRAWN",
        "U0DECLINE",
        "U0LATE",
    }
    assert slack.calls == []
    assert result.slack_check_failed == frozenset()


def test_unposted_queue_is_visible_to_nobody(db):
    queue_id = _queue(posted=False)
    _mention(queue_id, "U0MENTION")
    _signup(queue_id, "U0SIGNUP")
    slack = FakeSlack(pages={CHANNEL: [["U0SIGNUP"]]})

    result = _check(queue_id, [_identity(TEAM, "U0MENTION"), _identity(TEAM, "U0SIGNUP")], slack)

    assert _visible(queue_id, result) == set()
    assert slack.calls == []


def test_other_workspace_user_never_sees_queue(db):
    queue_id = _queue()
    _mention(queue_id, "U0SHARED")
    slack = FakeSlack(pages={CHANNEL: [["U0SHARED", "U0BOB"]]})
    identities = [_identity(OTHER_TEAM, "U0SHARED"), _identity(OTHER_TEAM, "U0BOB")]

    result = _check(queue_id, identities, slack)

    assert _visible(queue_id, result) == set()


def test_channel_member_right_now_may_see_queue(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0MEMBER", "U0OTHER"]]})

    result = _check(queue_id, [_identity(TEAM, "U0MEMBER")], slack)

    assert _visible(queue_id, result) == {"U0MEMBER"}


def test_non_member_without_answer_is_not_visible(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0SOMEONE"]]})
    identities = [_identity(TEAM, "U0NOTIN")]

    result = _check(queue_id, identities, slack)

    assert _visible(queue_id, result) == set()
    assert result.slack_check_failed == frozenset()


def test_same_workspace_public_channel_is_not_enough(db):
    # same workspace and a public channel are not the rule; membership or an answer is
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [[]]})

    result = _check(queue_id, [_identity(TEAM, "U0LURKER")], slack)

    assert _visible(queue_id, result) == set()


def test_opening_the_queue_does_not_count(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0ELSE"]]})

    result = _check(queue_id, [_identity(TEAM, CREATOR)], slack)

    assert _visible(queue_id, result) == set()


def test_joining_a_ping_group_after_open_does_not_count(db):
    queue_id = _queue()
    group = create_ping_group(TEAM, "late-group", CREATOR)
    assert add_member(group.id, TEAM, "U0LATEJOIN", CREATOR)
    slack = FakeSlack(pages={CHANNEL: [["U0ELSE"]]})

    result = _check(queue_id, [_identity(TEAM, "U0LATEJOIN")], slack)

    assert _visible(queue_id, result) == set()


# --- Slack is asked only for what rows do not settle -----------------------------


def test_slack_is_asked_only_for_unsettled_users(db):
    queue_id = _queue()
    _signup(queue_id, "U0SETTLED")
    slack = FakeSlack(pages={CHANNEL: [["U0UNSETTLED"]]})
    identities = [_identity(TEAM, "U0SETTLED"), _identity(TEAM, "U0UNSETTLED")]

    result = _check(queue_id, identities, slack)

    assert _visible(queue_id, result) == {"U0SETTLED", "U0UNSETTLED"}
    assert len(slack.calls) == 1


def test_one_channel_is_asked_once_per_call_over_several_pages(db):
    first = _queue()
    second = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0X"], ["U0Y"], ["U0ALICE"]]})
    identities = [_identity(TEAM, "U0ALICE")]
    snaps = [get_queue_snapshot(first), get_queue_snapshot(second)]

    result = check_visibility(snaps, identities, _clients(slack), _deadline())

    assert _visible(first, result) == {"U0ALICE"}
    assert _visible(second, result) == {"U0ALICE"}
    assert slack.calls == [(CHANNEL, None), (CHANNEL, "1"), (CHANNEL, "2")]


def test_membership_lost_between_two_calls_is_not_remembered(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0FLAKY"]]})
    identities = [_identity(TEAM, "U0FLAKY")]

    first = _check(queue_id, identities, slack)
    slack.pages[CHANNEL] = [["U0SOMEONE"]]
    second = _check(queue_id, identities, slack)

    assert _visible(queue_id, first) == {"U0FLAKY"}
    assert _visible(queue_id, second) == set()
    assert len(slack.calls) == 2


# --- a failed Slack check: not a member, logged as a failed check ----------------


def test_private_channel_bot_not_in_is_a_failed_check(db, caplog):
    queue_id = _queue()
    _signup(queue_id, "U0SIGNED")
    slack = FakeSlack(errors={CHANNEL: RuntimeError("channel_not_found")})
    identities = [_identity(TEAM, "U0SIGNED"), _identity(TEAM, "U0NEEDSSLACK")]

    with caplog.at_level(logging.WARNING, logger=ACCESS_LOGGER):
        result = _check(queue_id, identities, slack)

    assert result.slack_check_failed == frozenset({queue_id})
    assert _visible(queue_id, result) == {"U0SIGNED"}
    warnings = [r for r in caplog.records if r.levelno == logging.WARNING]
    assert any(str(queue_id) in r.getMessage() and "failed" in r.getMessage() for r in warnings)


def test_failed_check_is_not_reported_as_not_a_member(db, caplog):
    queue_id = _queue()
    slack = FakeSlack(errors={CHANNEL: RuntimeError("ratelimited")})

    with caplog.at_level(logging.WARNING, logger=ACCESS_LOGGER):
        result = _check(queue_id, [_identity(TEAM, "U0ANY")], slack)

    assert queue_id in result.slack_check_failed
    assert not any(
        "not a member" in r.getMessage() for r in caplog.records
    ), "a failed check must not be logged as not a member"


def test_rate_limited_channel_is_read_once_not_retried(db):
    queue_id = _queue()
    slack = FakeSlack(errors={CHANNEL: RuntimeError("ratelimited")})

    result = _check(queue_id, [_identity(TEAM, "U0ANY")], slack)

    assert queue_id in result.slack_check_failed
    assert slack.calls == [(CHANNEL, None)]


def test_missing_slack_client_is_a_failed_check(db):
    queue_id = _queue()
    snap = get_queue_snapshot(queue_id)

    result = check_visibility([snap], [_identity(TEAM, "U0ANY")], lambda _t: None, _deadline())

    assert result.slack_check_failed == frozenset({queue_id})
    assert _visible(queue_id, result) == set()


def test_client_lookup_error_is_a_failed_check(db):
    queue_id = _queue()
    snap = get_queue_snapshot(queue_id)

    def uninstalled(_team):
        raise LookupError("workspace uninstalled")

    result = check_visibility([snap], [_identity(TEAM, "U0ANY")], uninstalled, _deadline())

    assert result.slack_check_failed == frozenset({queue_id})


def test_slow_slack_times_out_and_returns_by_the_deadline(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0ANY"]]}, sleep_seconds=2.0)
    started = time.monotonic()

    result = _check(queue_id, [_identity(TEAM, "U0ANY")], slack, deadline=_deadline(0.2))

    assert time.monotonic() - started < 1.5
    assert result.slack_check_failed == frozenset({queue_id})
    assert _visible(queue_id, result) == set()


def test_passed_deadline_makes_no_slack_call(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0ANY"]]})

    result = _check(queue_id, [_identity(TEAM, "U0ANY")], slack, deadline=time.monotonic() - 1)

    assert result.slack_check_failed == frozenset({queue_id})
    assert slack.calls == []


# --- resolve_reference ----------------------------------------------------------


def test_queue_only_reference_with_one_visible_user_resolves(db):
    queue_id = _queue()
    _signup(queue_id, "U0ALICE")
    ref = make_queue_reference(queue_id)

    result = _resolve(ref, [_identity(TEAM, "U0ALICE")], FakeSlack())

    assert result == Resolved(queue_id, SlackUserRef(TEAM, "U0ALICE"))


def test_queue_only_reference_with_several_users_returns_them_all(db):
    queue_id = _queue()
    _signup(queue_id, "U0BBB")
    _mention(queue_id, "U0AAA")
    ref = make_queue_reference(queue_id)
    identities = [_identity(TEAM, "U0BBB"), _identity(TEAM, "U0AAA")]

    result = _resolve(ref, identities, FakeSlack())

    assert result == ChooseSlackUser(
        queue_id,
        (SlackUserRef(TEAM, "U0AAA"), SlackUserRef(TEAM, "U0BBB")),
    )


def test_queue_only_reference_with_nobody_visible_is_not_found(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0SOMEONE"]]})

    result = _resolve(make_queue_reference(queue_id), [_identity(TEAM, "U0ALICE")], slack)

    assert result == NotFound()


def test_named_user_linked_and_allowed_resolves(db):
    queue_id = _queue()
    _signup(queue_id, "U0ALICE")
    ref = make_queue_reference(queue_id, TEAM, "U0ALICE")

    result = _resolve(ref, [_identity(TEAM, "U0ALICE")], FakeSlack())

    assert result == Resolved(queue_id, SlackUserRef(TEAM, "U0ALICE"))


def test_named_user_not_linked_to_this_person_is_not_found(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0BOB"]]})
    ref = make_queue_reference(queue_id, TEAM, "U0BOB")

    # U0BOB may see the queue, but is linked to someone else, not to this person
    result = _resolve(ref, [_identity(TEAM, "U0ALICE")], slack)

    assert result == NotFound()


def test_another_linked_user_passing_does_not_rescue_named_user(db):
    queue_id = _queue()
    _signup(queue_id, "U0BOB")
    slack = FakeSlack(pages={CHANNEL: [["U0STRANGER"]]})
    ref = make_queue_reference(queue_id, TEAM, "U0ALICE")
    # U0ALICE is linked to this person but not allowed; U0BOB is allowed but not named
    identities = [_identity(TEAM, "U0ALICE"), _identity(TEAM, "U0BOB")]

    result = _resolve(ref, identities, slack)

    assert result == NotFound()


def test_person_with_two_users_one_may_see_queue(db):
    queue_id = _queue()
    _signup(queue_id, "U0BOB")
    identities = [_identity(TEAM, "U0ALICE"), _identity(TEAM, "U0BOB")]

    by_queue = _resolve(make_queue_reference(queue_id), identities, FakeSlack())
    by_name = _resolve(make_queue_reference(queue_id, TEAM, "U0BOB"), identities, FakeSlack())

    assert by_queue == Resolved(queue_id, SlackUserRef(TEAM, "U0BOB"))
    assert by_name == Resolved(queue_id, SlackUserRef(TEAM, "U0BOB"))


def test_reference_naming_another_workspace_is_not_found(db):
    queue_id = _queue()
    _signup(queue_id, "U0ALICE")
    ref = make_queue_reference(queue_id, OTHER_TEAM, "U0ALICE")

    result = _resolve(ref, [_identity(OTHER_TEAM, "U0ALICE")], FakeSlack(), team=OTHER_TEAM)

    assert result == NotFound()


def test_unknown_queue_is_not_found(db):
    result = _resolve(make_queue_reference(9999), [_identity(TEAM, "U0ALICE")], FakeSlack())

    assert result == NotFound()


@pytest.mark.parametrize("text", ["", "garbage", "42", "353118", "qr1-aaaa-000000"])
def test_unreadable_text_is_not_found(db, text):
    assert _resolve(text, [_identity(TEAM, "U0ALICE")], FakeSlack()) == NotFound()


def test_closed_queue_still_resolves(db):
    queue_id = _queue()
    _mention(queue_id, "U0ALICE")
    close_queue(queue_id, "creator", CREATOR, LATER)

    result = _resolve(make_queue_reference(queue_id), [_identity(TEAM, "U0ALICE")], FakeSlack())

    assert result == Resolved(queue_id, SlackUserRef(TEAM, "U0ALICE"))


def test_past_close_queue_still_resolves(db):
    old = NOW - datetime.timedelta(days=2)
    queue = open_queue(TEAM, CHANNEL, CREATOR, datetime.timedelta(minutes=1), old)
    set_queue_message(queue.id, "111.222")
    assert join_queue(queue.id, TEAM, "U0ALICE", old) == JoinOutcome.JOINED

    result = _resolve(make_queue_reference(queue.id), [_identity(TEAM, "U0ALICE")], FakeSlack())

    assert result == Resolved(queue.id, SlackUserRef(TEAM, "U0ALICE"))


def test_failed_slack_check_on_named_user_is_not_found(db, caplog):
    queue_id = _queue()
    slack = FakeSlack(errors={CHANNEL: RuntimeError("channel_not_found")})
    ref = make_queue_reference(queue_id, TEAM, "U0ALICE")

    with caplog.at_level(logging.WARNING, logger=ACCESS_LOGGER):
        result = _resolve(ref, [_identity(TEAM, "U0ALICE")], slack)

    assert result == NotFound()
    assert any(str(queue_id) in r.getMessage() for r in caplog.records if r.levelno >= logging.WARNING)


def test_membership_lost_between_two_resolutions(db):
    queue_id = _queue()
    slack = FakeSlack(pages={CHANNEL: [["U0ALICE"]]})
    ref = make_queue_reference(queue_id)
    identities = [_identity(TEAM, "U0ALICE")]

    first = _resolve(ref, identities, slack)
    slack.pages[CHANNEL] = [[]]
    second = _resolve(ref, identities, slack)

    assert first == Resolved(queue_id, SlackUserRef(TEAM, "U0ALICE"))
    assert second == NotFound()


def test_every_not_found_case_gives_the_same_answer(db):
    queue_id = _queue()
    _signup(queue_id, "U0BOB")
    other_workspace = _queue(team=OTHER_TEAM, channel="C0OTHER")
    cases = [
        "garbage",
        make_queue_reference(9999),
        make_queue_reference(queue_id, OTHER_TEAM, "U0ALICE"),
        make_queue_reference(queue_id, TEAM, "U0NOTLINKED"),
        make_queue_reference(queue_id, TEAM, "U0BOB"),
        make_queue_reference(other_workspace),
    ]
    identities = [_identity(TEAM, "U0ALICE")]
    results = [_resolve(text, identities, FakeSlack(errors={CHANNEL: RuntimeError("x")})) for text in cases]

    assert all(r == NotFound() for r in results)
    assert {r.text for r in results} == {NOT_FOUND_TEXT}


# --- the person's links and the dependency rule ---------------------------------


def test_list_slack_identities_for_person_returns_every_workspace(db):
    with Session(db) as session:
        session.add(_identity(TEAM, "U0ALICE"))
        session.add(_identity(OTHER_TEAM, "U0ALICE2"))
        session.add(_identity(TEAM, "U0STRANGER", sub="sub-someone-else"))
        session.commit()

    found = list_slack_identities_for_person(ISS, "sub-alice")

    assert [(i.slack_team_id, i.slack_user_id) for i in found] == [
        (TEAM, "U0ALICE"),
        (OTHER_TEAM, "U0ALICE2"),
    ]


def test_ping_does_not_import_bot():
    import friendly_computing_machine.src.friendly_computing_machine.ping.queue_access as module

    source = inspect.getsource(module)
    assert "import bot" not in source
    assert ".bot" not in source

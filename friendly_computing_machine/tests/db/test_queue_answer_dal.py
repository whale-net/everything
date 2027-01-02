"""Agent join/decline DAL: migration head, model fields and public names.

Scaffold: single migration head, model defaults and the shared modules'
public names. Database behaviour runs on real Postgres in the Implementation
and Testing lanes.
"""

import datetime
import importlib.util
import os
import time
from pathlib import Path
from types import SimpleNamespace

import pytest
from alembic.operations import Operations
from alembic.runtime.migration import MigrationContext
from alembic.script import ScriptDirectory
from sqlalchemy import event, func, inspect, text
from sqlalchemy.exc import IntegrityError
from sqlalchemy.pool import StaticPool
from sqlmodel import Session, create_engine, select

from friendly_computing_machine.src.friendly_computing_machine.db import (
    util as db_util,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    close_queue,
    join_queue_atomic,
    open_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.queue_answer_dal import (
    AnswerCode,
    AnswerResult,
    agent_decline,
    agent_join,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueDecline,
    PingQueueSignup,
    QueueToolCall,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.answer_limits import (
    MAX_ARRIVAL_MINUTES,
    MAX_NOTE_LENGTH,
    MIN_ARRIVAL_MINUTES,
    Arrival,
    ArrivalLimit,
    ArrivalRefused,
    validate_arrival,
)
from friendly_computing_machine.tests.postgres_support import (
    pg_engine,  # noqa: F401
    run_concurrently,
)

REVISION = "e2f4a6b8c0d1"
PARENT = "d9e1f3a5c7b2"
_VERSIONS_REL = "friendly_computing_machine/src/migrations/versions"
_TOOL_CALL_COLUMNS = {
    "id",
    "tool",
    "keycloak_iss",
    "keycloak_sub",
    "idempotency_key",
    "inputs_hash",
    "queue_id",
    "result",
    "created_at",
}


def _versions_dir() -> Path:
    candidates = []
    runfiles = os.environ.get("TEST_SRCDIR")
    if runfiles:
        candidates.append(
            Path(runfiles, os.environ.get("TEST_WORKSPACE", "")) / _VERSIONS_REL
        )
    candidates.extend(
        parent / _VERSIONS_REL for parent in Path(__file__).resolve().parents
    )
    for candidate in candidates:
        if candidate.is_dir():
            return candidate
    raise RuntimeError(f"could not locate {_VERSIONS_REL}")


def _load_migration_by_suffix(suffix: str):
    matches = sorted(_versions_dir().glob(f"*{suffix}"))
    assert len(matches) == 1, f"expected 1 migration matching *{suffix}, got {matches}"
    path = matches[0]
    spec = importlib.util.spec_from_file_location(path.stem, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_chain_has_one_head_and_correct_parent() -> None:
    script = ScriptDirectory(str(_versions_dir().parent))
    assert len(script.get_heads()) == 1
    assert script.get_revision(REVISION).down_revision == PARENT


def test_limits_and_public_names() -> None:
    assert MIN_ARRIVAL_MINUTES == 1
    assert MAX_ARRIVAL_MINUTES == 180
    assert MAX_NOTE_LENGTH == 120
    assert [limit.value for limit in ArrivalLimit] == [
        "arrival_minutes",
        "note_requires_arrival",
        "note_line_break",
        "note_too_long",
    ]
    assert Arrival(minutes=15, note=None).note is None
    assert ArrivalRefused(
        code=ArrivalLimit.MINUTES, text="Enter a whole number from 1 to 180."
    ).code == ArrivalLimit.MINUTES
    assert callable(validate_arrival)
    assert callable(agent_join)
    assert callable(agent_decline)


def test_answer_codes_and_result_defaults() -> None:
    assert [code.value for code in AnswerCode] == [
        "ok",
        "queue_full",
        "queue_closed",
        "opener_takes_no_place",
        "already_joined",
        "already_declined",
        "too_late_to_leave",
        "key_reused",
        "unconfirmed",
    ]
    result = AnswerResult(code=AnswerCode.OK)
    assert result.places_left is None
    assert result.gave_up_place is False
    assert result.queue_filled is False
    assert result.queue_reopened is False


def test_model_fields() -> None:
    now = datetime.datetime(2027, 1, 2, 12, 0, tzinfo=datetime.UTC)
    signup = PingQueueSignup(
        queue_id=1,
        slack_team_id="T1",
        slack_user_id="U1",
        signed_up_at=now,
    )
    assert signup.eta_note_plain is False
    assert "eta_note_plain" in PingQueueSignup.__table__.c

    assert _TOOL_CALL_COLUMNS <= set(QueueToolCall.__table__.c.keys())
    unique = {
        tuple(sorted(constraint.columns.keys()))
        for constraint in QueueToolCall.__table__.constraints
        if constraint.name == "uq_queue_tool_call_key"
    }
    assert unique == {
        ("idempotency_key", "keycloak_iss", "keycloak_sub", "tool")
    }


@pytest.fixture
def sqlite_engine():
    engine = create_engine(
        "sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool
    )

    @event.listens_for(engine, "connect")
    def _attach_schema(dbapi_conn, _):
        dbapi_conn.execute("ATTACH DATABASE ':memory:' AS fcm")

    return engine


def _run(migration, name, engine):
    with engine.begin() as conn:
        with Operations.context(MigrationContext.configure(conn)):
            getattr(migration, name)()


def test_migration_round_trip_and_old_release_insert(sqlite_engine) -> None:
    base = _load_migration_by_suffix("_ping_queue.py")
    migration = _load_migration_by_suffix("_queue_answer_tool_call.py")
    _run(base, "upgrade", sqlite_engine)
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue "
            "(slack_team_id, slack_channel_id, creator_slack_user_id, opened_at, close_at) "
            "VALUES ('T1', 'C1', 'U1', '2027-01-02 12:00:00+00:00', '2027-01-02 13:00:00+00:00')"
        )
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue_signup "
            "(queue_id, slack_team_id, slack_user_id, signed_up_at) "
            "VALUES (1, 'T1', 'U1', '2027-01-02 12:05:00+00:00')"
        )

    _run(migration, "upgrade", sqlite_engine)

    columns = {
        c["name"]: c
        for c in inspect(sqlite_engine).get_columns(
            "ping_queue_signup", schema="fcm"
        )
    }
    assert "eta_note_plain" in columns
    assert columns["eta_note_plain"]["nullable"] is False
    with sqlite_engine.connect() as conn:
        row = conn.exec_driver_sql(
            "SELECT eta_note_plain FROM fcm.ping_queue_signup WHERE slack_user_id = 'U1'"
        ).one()
    assert row[0] == 0

    # An old release's INSERT without the new column still works.
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.ping_queue_signup "
            "(queue_id, slack_team_id, slack_user_id, signed_up_at) "
            "VALUES (1, 'T1', 'U2', '2027-01-02 12:06:00+00:00')"
        )
    with sqlite_engine.connect() as conn:
        plain = conn.exec_driver_sql(
            "SELECT eta_note_plain FROM fcm.ping_queue_signup WHERE slack_user_id = 'U2'"
        ).one()[0]
    assert plain == 0

    tool_columns = {
        c["name"]
        for c in inspect(sqlite_engine).get_columns("queue_tool_call", schema="fcm")
    }
    assert _TOOL_CALL_COLUMNS <= tool_columns
    with sqlite_engine.begin() as conn:
        conn.exec_driver_sql(
            "INSERT INTO fcm.queue_tool_call "
            "(tool, keycloak_iss, keycloak_sub, idempotency_key, inputs_hash, queue_id, result) "
            "VALUES ('join_queue', 'iss', 'sub', 'key-1', 'hash-1', 1, '{\"code\": \"ok\"}')"
        )
    with pytest.raises(IntegrityError):
        with sqlite_engine.begin() as conn:
            conn.exec_driver_sql(
                "INSERT INTO fcm.queue_tool_call "
                "(tool, keycloak_iss, keycloak_sub, idempotency_key, inputs_hash, queue_id, result) "
                "VALUES ('join_queue', 'iss', 'sub', 'key-1', 'hash-2', 1, '{}')"
            )

    _run(migration, "downgrade", sqlite_engine)
    remaining = {
        c["name"]
        for c in inspect(sqlite_engine).get_columns(
            "ping_queue_signup", schema="fcm"
        )
    }
    assert "eta_note_plain" not in remaining
    assert "queue_tool_call" not in set(
        inspect(sqlite_engine).get_table_names(schema="fcm")
    )


# --- Implementation behaviour on real Postgres ---

TEAM = "T_ANSWER"
CHANNEL = "C_ANSWER"
CREATOR = "U_ANSWER_CREATOR"
PERSON = SimpleNamespace(keycloak_iss="iss-answer", keycloak_sub="sub-answer")
OTHER_PERSON = SimpleNamespace(keycloak_iss="iss-answer", keycloak_sub="sub-other")


def _aware(when: datetime.datetime) -> datetime.datetime:
    if when.tzinfo is None:
        return when.replace(tzinfo=datetime.UTC)
    return when


def _user(slack_user_id: str = "U_ANSWER_1") -> SimpleNamespace:
    return SimpleNamespace(slack_team_id=TEAM, slack_user_id=slack_user_id)


def _deadline(seconds: float = 10.0) -> float:
    return time.monotonic() + seconds


def _db_now(engine) -> datetime.datetime:
    with Session(engine) as session:
        return _aware(session.exec(select(func.now())).one())


def _open_answer_queue(engine, *, capacity=None, minutes=30, title="Dinner") -> int:
    queue = open_queue(
        TEAM,
        CHANNEL,
        CREATOR,
        datetime.timedelta(minutes=minutes),
        _db_now(engine),
        title=title,
        capacity=capacity,
    )
    return queue.id


@pytest.fixture
def answer_engine(pg_engine, monkeypatch):
    monkeypatch.setitem(db_util.__GLOBALS, "engine", pg_engine)
    return pg_engine


def _signups(engine, queue_id: int) -> list[PingQueueSignup]:
    with Session(engine) as session:
        return list(
            session.exec(
                select(PingQueueSignup)
                .where(PingQueueSignup.queue_id == queue_id)
                .order_by(PingQueueSignup.id)
            ).all()
        )


def _active_signups(engine, queue_id: int) -> list[PingQueueSignup]:
    return [s for s in _signups(engine, queue_id) if s.withdrawn_at is None]


def _declines(engine, queue_id: int) -> list[PingQueueDecline]:
    with Session(engine) as session:
        return list(
            session.exec(
                select(PingQueueDecline).where(PingQueueDecline.queue_id == queue_id)
            ).all()
        )


def _tool_calls(engine) -> list[QueueToolCall]:
    with Session(engine) as session:
        return list(session.exec(select(QueueToolCall)).all())


def _queue(engine, queue_id: int) -> PingQueue:
    with Session(engine) as session:
        row = session.get(PingQueue, queue_id)
        assert row is not None
        session.expunge(row)
        return row


def test_validate_arrival_limits() -> None:
    assert validate_arrival(15, "  coming soon  ") == Arrival(
        minutes=15, note="coming soon"
    )
    assert validate_arrival(15, "   ") == Arrival(minutes=15, note=None)
    assert validate_arrival(None, None) == Arrival(minutes=None, note=None)
    assert validate_arrival(None, "") == Arrival(minutes=None, note=None)
    for bad in ("15", True, False, 0, 181, 1.5, 15.0):
        result = validate_arrival(bad, None)
        assert isinstance(result, ArrivalRefused)
        assert result.code == ArrivalLimit.MINUTES
    result = validate_arrival(None, "note without a time")
    assert isinstance(result, ArrivalRefused)
    assert result.code == ArrivalLimit.NOTE_NEEDS_ARRIVAL
    for break_char in ("\n", "\r", "\x0b", "\x0c", "\x85", "\u2028", "\u2029"):
        result = validate_arrival(15, f"line one{break_char}line two")
        assert isinstance(result, ArrivalRefused)
        assert result.code == ArrivalLimit.NOTE_LINE_BREAK
    assert validate_arrival(15, "x" * MAX_NOTE_LENGTH) == Arrival(
        minutes=15, note="x" * MAX_NOTE_LENGTH
    )
    result = validate_arrival(15, "x" * (MAX_NOTE_LENGTH + 1))
    assert isinstance(result, ArrivalRefused)
    assert result.code == ArrivalLimit.NOTE_TOO_LONG


def test_agent_join_and_update_place(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=2, title="Dinner")
    slack = _user()

    first = agent_join(
        PERSON, slack, queue_id, None, None, "join-1", "hash-join-1", _deadline()
    )
    assert first.code == AnswerCode.OK
    assert first.queue_title == "Dinner"
    assert (first.slack_team_id, first.slack_user_id) == (TEAM, slack.slack_user_id)
    assert first.answer == "joined"
    assert first.eta_at is None and first.eta_note is None
    assert first.places_left == 1
    assert first.gave_up_place is False
    assert first.queue_filled is False

    before_update = _db_now(answer_engine)
    updated = agent_join(
        PERSON,
        slack,
        queue_id,
        15,
        "running late",
        "join-2",
        "hash-join-2",
        _deadline(),
    )
    after_update = _db_now(answer_engine)
    assert updated.code == AnswerCode.OK
    assert updated.answer == "joined"
    assert updated.eta_note == "running late"
    assert updated.eta_at is not None
    assert before_update + datetime.timedelta(
        minutes=15
    ) <= updated.eta_at <= after_update + datetime.timedelta(minutes=15)
    assert updated.places_left == 1
    signups = _active_signups(answer_engine, queue_id)
    assert len(signups) == 1
    assert signups[0].eta_note_plain is True
    signed_up_at = signups[0].signed_up_at

    # A later Slack-form answer clears the plain-text flag and changes the note.
    outcome, _, _ = join_queue_atomic(
        queue_id,
        TEAM,
        slack.slack_user_id,
        _db_now(answer_engine),
        eta_at=_db_now(answer_engine) + datetime.timedelta(minutes=20),
        eta_note="slack note",
        update_existing_eta=True,
    )
    assert outcome.value == "eta_updated"
    with Session(answer_engine) as session:
        row = session.exec(select(PingQueueSignup)).one()
        assert row.eta_note == "slack note"
        assert row.eta_note_plain is False
    with Session(answer_engine) as session:
        row = session.exec(select(PingQueueSignup)).one()
        assert _aware(row.signed_up_at) == _aware(signed_up_at)

    # Already joined without a new arrival time is refused and changes nothing.
    refused = agent_join(
        PERSON, slack, queue_id, None, None, "join-3", "hash-join-3", _deadline()
    )
    assert refused.code == AnswerCode.ALREADY_JOINED
    with Session(answer_engine) as session:
        row = session.exec(select(PingQueueSignup)).one()
        assert row.eta_note == "slack note"


def test_agent_join_refusals_and_prior_decline(answer_engine) -> None:
    limited_id = _open_answer_queue(answer_engine, capacity=1)
    creator = _user(CREATOR)
    refused = agent_join(
        PERSON, creator, limited_id, None, None, "creator-1", "h1", _deadline()
    )
    assert refused.code == AnswerCode.OPENER_TAKES_NO_PLACE

    other = _user("U_ANSWER_OTHER")
    assert (
        agent_join(PERSON, other, limited_id, None, None, "fill-1", "h2", _deadline()).code
        == AnswerCode.OK
    )
    full = agent_join(
        PERSON, _user("U_ANSWER_3"), limited_id, None, None, "full-1", "h3", _deadline()
    )
    assert full.code == AnswerCode.QUEUE_FULL
    assert len(_active_signups(answer_engine, limited_id)) == 1

    # A held place can still get a new arrival time in a full queue before close.
    update_full = agent_join(
        PERSON, other, limited_id, 10, "on my way", "update-full", "h4", _deadline()
    )
    assert update_full.code == AnswerCode.OK
    assert update_full.eta_note == "on my way"

    # Joining after a decline removes the decline in the same step.
    open_id = _open_answer_queue(answer_engine)
    person = _user("U_ANSWER_DECLINER")
    assert (
        agent_decline(PERSON, person, open_id, "dec-1", "hd1", _deadline()).code
        == AnswerCode.OK
    )
    assert len(_declines(answer_engine, open_id)) == 1
    rejoin = agent_join(
        PERSON, person, open_id, 20, "made it", "rejoin-1", "hj1", _deadline()
    )
    assert rejoin.code == AnswerCode.OK
    assert rejoin.eta_note == "made it"
    assert _declines(answer_engine, open_id) == []
    assert [s.slack_user_id for s in _active_signups(answer_engine, open_id)] == [
        person.slack_user_id
    ]

    # Creator can join a queue with no place limit.
    unlimited_id = _open_answer_queue(answer_engine, capacity=None)
    assert (
        agent_join(
            PERSON, creator, unlimited_id, None, None, "unlimited-creator", "hu", _deadline()
        ).code
        == AnswerCode.OK
    )

    # Closed by the opener refuses and writes no answer.
    before_close = [s.slack_user_id for s in _active_signups(answer_engine, open_id)]
    close_queue(open_id, "creator", CREATOR, _db_now(answer_engine))
    closed = agent_join(
        PERSON, _user("U_ANSWER_LATE"), open_id, None, None, "closed-1", "hc", _deadline()
    )
    assert closed.code == AnswerCode.QUEUE_CLOSED
    assert [s.slack_user_id for s in _active_signups(answer_engine, open_id)] == before_close
    assert all(call.idempotency_key != "closed-1" for call in _tool_calls(answer_engine))

    # Past close time and still open is closed as expired on the attempt.
    expiring_id = _open_answer_queue(answer_engine, minutes=0)
    before_version = _queue(answer_engine, expiring_id).redraw_version
    expired = agent_join(
        PERSON, _user("U_ANSWER_EXP"), expiring_id, None, None, "exp-1", "he", _deadline()
    )
    assert expired.code == AnswerCode.QUEUE_CLOSED
    row = _queue(answer_engine, expiring_id)
    assert row.closed_at is not None
    assert row.close_reason == "expired"
    assert row.redraw_version == before_version + 1
    # A refusal stores no key, so a repeat is judged afresh.
    assert all(call.idempotency_key != "exp-1" for call in _tool_calls(answer_engine))
    again = agent_join(
        PERSON, _user("U_ANSWER_EXP"), expiring_id, None, None, "exp-1", "he", _deadline()
    )
    assert again.code == AnswerCode.QUEUE_CLOSED


def test_agent_decline_outcomes(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=2)
    person = _user("U_ANSWER_A")

    no_place = agent_decline(PERSON, person, queue_id, "d1", "hd1", _deadline())
    assert no_place.code == AnswerCode.OK
    assert no_place.answer == "declined"
    assert no_place.gave_up_place is False
    assert no_place.queue_reopened is False
    assert no_place.places_left == 2
    repeat_other_key = agent_decline(PERSON, person, queue_id, "d2", "hd2", _deadline())
    assert repeat_other_key.code == AnswerCode.ALREADY_DECLINED

    other = _user("U_ANSWER_B")
    assert (
        agent_join(PERSON, other, queue_id, None, None, "j-b", "hj-b", _deadline()).code
        == AnswerCode.OK
    )
    declined = agent_decline(PERSON, other, queue_id, "d-b", "hd-b", _deadline())
    assert declined.code == AnswerCode.OK
    assert declined.gave_up_place is True
    assert declined.queue_reopened is False
    assert declined.places_left == 2
    assert _active_signups(answer_engine, queue_id) == []
    assert len(_signups(answer_engine, queue_id)) == 1

    # A queue closed as full reopens when the holder declines.
    full_id = _open_answer_queue(answer_engine, capacity=1)
    holder = _user("U_ANSWER_HOLDER")
    result = agent_join(PERSON, holder, full_id, None, None, "j-h", "hj-h", _deadline())
    assert result.code == AnswerCode.OK and result.queue_filled is True
    assert _queue(answer_engine, full_id).close_reason == "full"

    not_holder = agent_decline(
        PERSON, _user("U_ANSWER_NOBODY"), full_id, "d-nobody", "hd-n", _deadline()
    )
    assert not_holder.code == AnswerCode.QUEUE_FULL

    reopened = agent_decline(PERSON, holder, full_id, "d-h", "hd-h", _deadline())
    assert reopened.code == AnswerCode.OK
    assert reopened.gave_up_place is True
    assert reopened.queue_reopened is True
    assert reopened.places_left == 1
    opened = _queue(answer_engine, full_id)
    assert opened.closed_at is None and opened.close_reason is None
    assert [d.slack_user_id for d in _declines(answer_engine, full_id)] == ["U_ANSWER_HOLDER"]

    # Closed by its opener refuses.
    closed_id = _open_answer_queue(answer_engine, capacity=2)
    close_queue(closed_id, "creator", CREATOR, _db_now(answer_engine))
    assert (
        agent_decline(PERSON, _user("U_ANSWER_X"), closed_id, "d-c", "hd-c", _deadline()).code
        == AnswerCode.QUEUE_CLOSED
    )

    # Past close time but still open is stamped expired like a button press.
    expired_id = _open_answer_queue(answer_engine, capacity=2, minutes=0)
    version = _queue(answer_engine, expired_id).redraw_version
    assert (
        agent_decline(
            PERSON, _user("U_ANSWER_Y"), expired_id, "d-e", "hd-e", _deadline()
        ).code
        == AnswerCode.QUEUE_CLOSED
    )
    row = _queue(answer_engine, expired_id)
    assert row.close_reason == "expired" and row.closed_at is not None
    assert row.redraw_version == version + 1


def test_agent_decline_fifteen_minute_rule_and_unlimited(answer_engine) -> None:
    limited_id = _open_answer_queue(answer_engine, capacity=2)
    holder = _user("U_ANSWER_OLD")
    assert (
        agent_join(PERSON, holder, limited_id, None, None, "j-old", "hj-old", _deadline()).code
        == AnswerCode.OK
    )
    with Session(answer_engine) as session:
        signup = session.exec(
            select(PingQueueSignup).where(PingQueueSignup.queue_id == limited_id)
        ).one()
        signup.signed_up_at = _db_now(answer_engine) - datetime.timedelta(minutes=16)
        session.commit()

    too_late = agent_decline(PERSON, holder, limited_id, "d-old", "hd-old", _deadline())
    assert too_late.code == AnswerCode.TOO_LATE_TO_LEAVE
    assert too_late.queue_closed_as_full is False
    assert len(_active_signups(answer_engine, limited_id)) == 1
    assert _declines(answer_engine, limited_id) == []

    # Changing the arrival time does not restart the 15 minutes.
    updated = agent_join(
        PERSON, holder, limited_id, 10, "later", "j-old-eta", "hj-old-eta", _deadline()
    )
    assert updated.code == AnswerCode.OK
    still_late = agent_decline(PERSON, holder, limited_id, "d-old-2", "hd-old-2", _deadline())
    assert still_late.code == AnswerCode.TOO_LATE_TO_LEAVE

    # Closed as full says so in the refusal.
    full_id = _open_answer_queue(answer_engine, capacity=1)
    assert (
        agent_join(PERSON, holder, full_id, None, None, "j-full-old", "hj-fo", _deadline()).code
        == AnswerCode.OK
    )
    with Session(answer_engine) as session:
        signup = session.exec(
            select(PingQueueSignup).where(PingQueueSignup.queue_id == full_id)
        ).one()
        signup.signed_up_at = _db_now(answer_engine) - datetime.timedelta(minutes=16)
        session.commit()
    too_late_full = agent_decline(
        PERSON, holder, full_id, "d-full-old", "hd-fo", _deadline()
    )
    assert too_late_full.code == AnswerCode.TOO_LATE_TO_LEAVE
    assert too_late_full.queue_closed_as_full is True
    assert _queue(answer_engine, full_id).close_reason == "full"

    # No cut-off when places are unlimited.
    unlimited_id = _open_answer_queue(answer_engine, capacity=None)
    assert (
        agent_join(PERSON, holder, unlimited_id, None, None, "j-unl", "hj-unl", _deadline()).code
        == AnswerCode.OK
    )
    with Session(answer_engine) as session:
        signup = session.exec(
            select(PingQueueSignup).where(PingQueueSignup.queue_id == unlimited_id)
        ).one()
        signup.signed_up_at = _db_now(answer_engine) - datetime.timedelta(hours=3)
        session.commit()
    declined = agent_decline(PERSON, holder, unlimited_id, "d-unl", "hd-unl", _deadline())
    assert declined.code == AnswerCode.OK
    assert declined.gave_up_place is True
    assert declined.places_left is None


def test_agent_answer_repeats_return_first_result(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=2)
    slack = _user()
    first = agent_join(
        PERSON, slack, queue_id, 10, "first note", "key-1", "hash-1", _deadline()
    )
    assert first.code == AnswerCode.OK
    version = _queue(answer_engine, queue_id).redraw_version

    repeated = agent_join(
        PERSON, slack, queue_id, 10, "first note", "key-1", "hash-1", _deadline()
    )
    assert repeated == first
    assert len(_active_signups(answer_engine, queue_id)) == 1
    assert _queue(answer_engine, queue_id).redraw_version == version

    reused = agent_join(
        PERSON, slack, queue_id, 10, "different", "key-1", "hash-other", _deadline()
    )
    assert reused.code == AnswerCode.KEY_REUSED
    assert len(_tool_calls(answer_engine)) == 1

    # A later decline does not change what the first join key returns.
    declined = agent_decline(PERSON, slack, queue_id, "dec-1", "hash-dec", _deadline())
    assert declined.code == AnswerCode.OK
    after_decline = agent_join(
        PERSON, slack, queue_id, 10, "first note", "key-1", "hash-1", _deadline()
    )
    assert after_decline == first
    assert _active_signups(answer_engine, queue_id) == []
    assert len(_declines(answer_engine, queue_id)) == 1

    # Even after the queue closes, the stored result wins.
    close_queue(queue_id, "creator", CREATOR, _db_now(answer_engine))
    after_close = agent_join(
        PERSON, slack, queue_id, 10, "first note", "key-1", "hash-1", _deadline()
    )
    assert after_close == first
    assert _active_signups(answer_engine, queue_id) == []

    # A refusal stores no key, so the same key can succeed later.
    full_id = _open_answer_queue(answer_engine, capacity=1)
    winner = _user("U_ANSWER_WINNER")
    assert (
        agent_join(PERSON, winner, full_id, None, None, "w", "hw", _deadline()).code
        == AnswerCode.OK
    )
    refused = agent_join(
        PERSON, _user("U_ANSWER_WAITER"), full_id, None, None, "wait-key", "h-wait", _deadline()
    )
    assert refused.code == AnswerCode.QUEUE_FULL
    assert all(call.idempotency_key != "wait-key" for call in _tool_calls(answer_engine))
    agent_decline(PERSON, winner, full_id, "w-dec", "hw-dec", _deadline())
    retried = agent_join(
        PERSON, _user("U_ANSWER_WAITER"), full_id, None, None, "wait-key", "h-wait", _deadline()
    )
    assert retried.code == AnswerCode.OK


def test_concurrent_identical_calls_once(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=1)
    slack = _user()

    def call():
        return agent_join(
            PERSON, slack, queue_id, None, None, "same-key", "same-hash", _deadline(10)
        )

    results = run_concurrently(call, call)
    assert not [r for r in results if isinstance(r, BaseException)], results
    assert results[0] == results[1]
    assert results[0].code == AnswerCode.OK
    assert results[0].queue_filled is True
    assert len(_signups(answer_engine, queue_id)) == 1
    assert len(_tool_calls(answer_engine)) == 1


def test_decline_racing_join_for_freed_place(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=1)
    holder = _user("U_ANSWER_H")
    joiner = _user("U_ANSWER_J")
    assert (
        agent_join(PERSON, holder, queue_id, None, None, "j-h", "hj-h", _deadline()).code
        == AnswerCode.OK
    )

    def decline():
        return agent_decline(PERSON, holder, queue_id, "d-h", "hd-h", _deadline(10))

    def join():
        return agent_join(PERSON, joiner, queue_id, None, None, "j-j", "hj-j", _deadline(10))

    results = run_concurrently(decline, join)
    assert not [r for r in results if isinstance(r, BaseException)], results
    decline_result, join_result = results
    assert decline_result.code == AnswerCode.OK
    assert join_result.code in (AnswerCode.OK, AnswerCode.QUEUE_FULL)
    active = _active_signups(answer_engine, queue_id)
    assert len(active) <= 1
    assert [d.slack_user_id for d in _declines(answer_engine, queue_id)] == [
        holder.slack_user_id
    ]
    if join_result.code == AnswerCode.OK:
        assert [s.slack_user_id for s in active] == [joiner.slack_user_id]
        assert _queue(answer_engine, queue_id).close_reason == "full"
    else:
        assert active == []


def test_agent_decline_repeats_and_concurrent_key(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=2)
    holder = _user("U_ANSWER_DEC_REPEAT")
    assert (
        agent_join(PERSON, holder, queue_id, None, None, "j-drep", "hj-drep", _deadline()).code
        == AnswerCode.OK
    )
    first = agent_decline(PERSON, holder, queue_id, "d-rep", "hd-rep", _deadline())
    assert first.code == AnswerCode.OK and first.gave_up_place is True
    version = _queue(answer_engine, queue_id).redraw_version

    repeated = agent_decline(PERSON, holder, queue_id, "d-rep", "hd-rep", _deadline())
    assert repeated == first
    assert _queue(answer_engine, queue_id).redraw_version == version
    assert len(_declines(answer_engine, queue_id)) == 1

    reused = agent_decline(PERSON, holder, queue_id, "d-rep", "hd-other", _deadline())
    assert reused.code == AnswerCode.KEY_REUSED

    # A later join is not undone by repeating the earlier decline key.
    assert (
        agent_join(PERSON, holder, queue_id, None, None, "j-drep-2", "hj-drep-2", _deadline()).code
        == AnswerCode.OK
    )
    after_rejoin = agent_decline(PERSON, holder, queue_id, "d-rep", "hd-rep", _deadline())
    assert after_rejoin == first
    assert [s.slack_user_id for s in _active_signups(answer_engine, queue_id)] == [
        holder.slack_user_id
    ]

    # Two identical decline calls at once have one effect.
    race_queue = _open_answer_queue(answer_engine, capacity=1)
    racer = _user("U_ANSWER_DEC_RACE")
    assert (
        agent_join(PERSON, racer, race_queue, None, None, "j-drace", "hj-drace", _deadline()).code
        == AnswerCode.OK
    )

    def decline():
        return agent_decline(PERSON, racer, race_queue, "same-dec", "h-same", _deadline(10))

    results = run_concurrently(decline, decline)
    assert not [r for r in results if isinstance(r, BaseException)], results
    assert results[0] == results[1]
    assert results[0].code == AnswerCode.OK
    assert results[0].gave_up_place is True
    assert results[0].queue_reopened is True
    assert len(_declines(answer_engine, race_queue)) == 1
    assert len(_tool_calls(answer_engine)) == 5


def test_agent_decline_lock_past_deadline_is_unconfirmed(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=2)
    holder = _user("U_ANSWER_DEC_SLOW")
    assert (
        agent_join(PERSON, holder, queue_id, None, None, "j-dslow", "hj-dslow", _deadline()).code
        == AnswerCode.OK
    )
    version = _queue(answer_engine, queue_id).redraw_version
    with answer_engine.begin() as blocker:
        blocker.execute(
            text("SELECT id FROM fcm.ping_queue WHERE id = :queue_id FOR UPDATE"),
            {"queue_id": queue_id},
        )
        started = time.monotonic()
        result = agent_decline(
            PERSON, holder, queue_id, "d-slow", "hd-slow", _deadline(0.25)
        )
        elapsed = time.monotonic() - started
    assert result.code == AnswerCode.UNCONFIRMED
    assert elapsed < 2.0
    time.sleep(0.1)
    assert len(_active_signups(answer_engine, queue_id)) == 1
    assert _declines(answer_engine, queue_id) == []
    assert len(_tool_calls(answer_engine)) == 1
    assert _queue(answer_engine, queue_id).redraw_version == version


def test_lock_past_deadline_is_unconfirmed_and_nothing_saved(answer_engine) -> None:
    queue_id = _open_answer_queue(answer_engine, capacity=2)
    slack = _user()
    version = _queue(answer_engine, queue_id).redraw_version
    with answer_engine.begin() as blocker:
        blocker.execute(
            text("SELECT id FROM fcm.ping_queue WHERE id = :queue_id FOR UPDATE"),
            {"queue_id": queue_id},
        )
        started = time.monotonic()
        result = agent_join(
            PERSON, slack, queue_id, 15, "too slow", "deadline-key", "h-deadline", _deadline(0.25)
        )
        elapsed = time.monotonic() - started
    assert result.code == AnswerCode.UNCONFIRMED
    assert elapsed < 2.0
    time.sleep(0.1)
    assert _signups(answer_engine, queue_id) == []
    assert _tool_calls(answer_engine) == []
    assert _queue(answer_engine, queue_id).redraw_version == version

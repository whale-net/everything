"""Queue fixtures shared by the queue tool tests.

make_queue(...) builds a posted queue with a snapshot for listing and answering
tests. Call it after installing a test engine (db_util.__GLOBALS["engine"]).
"""

import datetime
from collections.abc import Iterable, Mapping
from typing import Any

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    create_ping_group,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
    close_queue,
    get_queue_snapshot,
    join_queue_atomic,
    open_queue,
    record_decline,
    record_late_interest,
    record_mentions,
    set_queue_message,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.slack_dal import (
    upsert_slack_users,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
    SlackUserCreate,
)

QUEUE_FIXTURE_TEAM = "T0QTEST"
QUEUE_FIXTURE_CHANNEL = "C0QTEST"
QUEUE_FIXTURE_CREATOR = "U0QCREATOR"
QUEUE_FIXTURE_NOW = datetime.datetime(2027, 1, 2, 12, 0, tzinfo=datetime.UTC)
QUEUE_FIXTURE_MESSAGE_TS = "1700000000.000100"


def _join_spec(item: Any) -> tuple[str, Any, str | None]:
    """Normalise a joined item: a user id or (user, eta_at, eta_note)."""
    if isinstance(item, Mapping):
        return (
            item.get("slack_user_id") or item["user"],
            item.get("eta_at"),
            item.get("eta_note"),
        )
    if isinstance(item, tuple):
        user_id = item[0]
        eta_at = item[1] if len(item) > 1 else None
        eta_note = item[2] if len(item) > 2 else None
        return user_id, eta_at, eta_note
    return item, None, None


def make_queue(
    *,
    team_id: str = QUEUE_FIXTURE_TEAM,
    channel_id: str = QUEUE_FIXTURE_CHANNEL,
    creator: str = QUEUE_FIXTURE_CREATOR,
    now: datetime.datetime = QUEUE_FIXTURE_NOW,
    duration: datetime.timedelta = datetime.timedelta(minutes=30),
    title: str | None = None,
    capacity: int | None = None,
    posted: bool = True,
    message_ts: str = QUEUE_FIXTURE_MESSAGE_TS,
    joined: Iterable[Any] = (),
    mentions: Iterable[Any] = (),
    declines: Iterable[str] = (),
    late_interests: Iterable[str] = (),
    close_reason: str | None = None,
    closed_at: datetime.datetime | None = None,
) -> PingQueueSnapshot:
    """Create a queue in the test database and return its PingQueueSnapshot.

    ``joined`` items are a Slack user id or ``(user_id, eta_at, eta_note)``
    (eta_at may be a datetime or a timedelta from ``now``). ``mentions`` items
    are a user id (reached) or ``(user_id, reached)``. The PingQueue is
    ``snapshot.queue``.
    """
    queue = open_queue(
        team_id,
        channel_id,
        creator,
        duration,
        now,
        title=title,
        capacity=capacity,
    )
    if posted:
        set_queue_message(queue.id, message_ts)

    mention_rows: list[tuple[Any, ...]] = []
    for item in mentions:
        if isinstance(item, tuple):
            user_id, reached = item
        else:
            user_id, reached = item, True
        mention_rows.append((user_id, reached))
    if mention_rows:
        group = create_ping_group(team_id, f"fixture-{queue.id}", creator)
        record_mentions(
            queue.id,
            [
                (group.id, team_id, user_id, reached)
                for user_id, reached in mention_rows
            ],
        )

    for user_id in declines:
        record_decline(queue.id, team_id, user_id, now)

    for item in joined:
        user_id, eta_at, eta_note = _join_spec(item)
        if isinstance(eta_at, datetime.timedelta):
            eta_at = now + eta_at
        join_queue_atomic(
            queue.id, team_id, user_id, now, eta_at=eta_at, eta_note=eta_note
        )

    if close_reason is not None or closed_at is not None:
        close_queue(
            queue.id,
            close_reason or "creator",
            creator,
            closed_at or now,
        )

    for user_id in late_interests:
        record_late_interest(queue.id, team_id, user_id, closed_at or now)

    snapshot = get_queue_snapshot(queue.id)
    assert snapshot is not None, "fixture queue disappeared"
    return snapshot


def seed_slack_users(users: Mapping[str, str], team_id: str = QUEUE_FIXTURE_TEAM) -> None:
    """Store display names for Slack ids so listing renders them instead of unknown person."""
    upsert_slack_users(
        [
            SlackUserCreate(
                slack_id=slack_id,
                name=name,
                slack_team_slack_id=team_id,
            )
            for slack_id, name in users.items()
        ]
    )


def seed_slack_channel(
    channel_id: str = QUEUE_FIXTURE_CHANNEL,
    name: str = "general",
    team_id: str = QUEUE_FIXTURE_TEAM,
    channel_type: str = "public",
) -> None:
    """Store one Slack channel name for listing tests."""
    with SessionManager() as session:
        session.add(
            SlackChannel(
                slack_id=channel_id,
                slack_team_slack_id=team_id,
                name=name,
                channel_type=channel_type,
            )
        )
        session.commit()

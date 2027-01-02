"""Who may see a ping queue, and resolving a queue reference for one person.

Bolt-free: the Slack client for a workspace is passed in as client_for_team.
Every rule is checked on each call; nothing is cached between calls.
"""

import concurrent.futures
import logging
import time
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field

from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_access_dal import (
    answered_or_mentioned_user_ids,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    PingQueueSnapshot,
    get_queue_snapshot,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackKeycloakIdentity,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_reference import (
    parse_queue_reference,
)

logger = logging.getLogger(__name__)

# the one answer for every case in which a reference does not yield a user
NOT_FOUND_TEXT = "not found, or it could not be checked just now"

_MAX_SLACK_WORKERS = 8


@dataclass(frozen=True)
class VisibilityResult:
    # queue id -> Slack user ids (in the queue's workspace) who may see it
    visible_user_ids: dict[int, frozenset[str]] = field(default_factory=dict)
    # queue ids for which a Slack membership check failed or timed out
    slack_check_failed: frozenset[int] = frozenset()


@dataclass(frozen=True)
class SlackUserRef:
    slack_team_id: str
    slack_user_id: str


@dataclass(frozen=True)
class Resolved:
    queue_id: int
    user: SlackUserRef


@dataclass(frozen=True)
class ChooseSlackUser:
    queue_id: int
    candidates: tuple[SlackUserRef, ...]


@dataclass(frozen=True)
class NotFound:
    text: str = NOT_FOUND_TEXT
    # True when a Slack membership check failed or timed out for this queue.
    slack_check_failed: bool = field(default=False, compare=False)


Resolution = Resolved | ChooseSlackUser | NotFound


def check_visibility(
    snapshots: Sequence[PingQueueSnapshot],
    identities: Sequence[SlackKeycloakIdentity],
    client_for_team: Callable[[str], object | None],
    deadline: float,
) -> VisibilityResult:
    """Return, per queue, the linked Slack users who may see it.

    deadline is a time.monotonic() instant; every Slack call must finish by it.
    """
    visible: dict[int, frozenset[str]] = {}
    unsettled_by_queue: list[tuple[PingQueueSnapshot, list[str]]] = []
    for snap in snapshots:
        queue = snap.queue
        visible[queue.id] = frozenset()
        # an unposted queue has no message anyone could have answered
        if queue.slack_message_ts is None:
            continue
        candidates = sorted(
            {i.slack_user_id for i in identities if i.slack_team_id == queue.slack_team_id}
        )
        if not candidates:
            continue
        settled = answered_or_mentioned_user_ids(queue.id, queue.slack_team_id, candidates)
        visible[queue.id] = frozenset(settled)
        unsettled = [u for u in candidates if u not in settled]
        if unsettled:
            unsettled_by_queue.append((snap, unsettled))

    failed: set[int] = set()
    if unsettled_by_queue:
        channels = {
            (snap.queue.slack_team_id, snap.queue.slack_channel_id)
            for snap, _ in unsettled_by_queue
        }
        members, failures = _fetch_channel_members(channels, client_for_team, deadline)
        for snap, unsettled in unsettled_by_queue:
            queue = snap.queue
            key = (queue.slack_team_id, queue.slack_channel_id)
            if key in failures:
                failed.add(queue.id)
                logger.warning(
                    "ping queue %s: slack membership check failed (%s)",
                    queue.id,
                    failures[key],
                )
                continue
            present = [u for u in unsettled if u in members[key]]
            visible[queue.id] = visible[queue.id] | frozenset(present)

    return VisibilityResult(
        visible_user_ids=visible,
        slack_check_failed=frozenset(failed),
    )


def resolve_reference(
    text: str,
    identities: Sequence[SlackKeycloakIdentity],
    client_for_team: Callable[[str], object | None],
    deadline: float,
) -> Resolution:
    """Resolve reference text for one person. Unknown or unreadable text is NotFound."""
    ref = parse_queue_reference(text)
    if ref is None:
        logger.info("queue reference did not parse")
        return NotFound()
    snap = get_queue_snapshot(ref.queue_id)
    if snap is None:
        logger.info("queue %s does not exist", ref.queue_id)
        return NotFound()
    queue = snap.queue

    if ref.slack_user_id is None:
        result = check_visibility([snap], identities, client_for_team, deadline)
        users = sorted(result.visible_user_ids.get(queue.id, frozenset()))
        if not users:
            logger.info("queue %s: no linked user may see it", queue.id)
            return NotFound(
                slack_check_failed=queue.id in result.slack_check_failed
            )
        if len(users) == 1:
            return Resolved(queue.id, SlackUserRef(queue.slack_team_id, users[0]))
        return ChooseSlackUser(
            queue.id,
            tuple(SlackUserRef(queue.slack_team_id, u) for u in users),
        )

    if ref.slack_team_id != queue.slack_team_id:
        logger.info("queue %s: reference names another workspace", queue.id)
        return NotFound()
    named = [
        i
        for i in identities
        if i.slack_team_id == ref.slack_team_id and i.slack_user_id == ref.slack_user_id
    ]
    if not named:
        logger.info("queue %s: named user is not linked to this person", queue.id)
        return NotFound()
    result = check_visibility([snap], named, client_for_team, deadline)
    if ref.slack_user_id in result.visible_user_ids.get(queue.id, frozenset()):
        return Resolved(queue.id, SlackUserRef(ref.slack_team_id, ref.slack_user_id))
    logger.info("queue %s: named user may not see it", queue.id)
    return NotFound(slack_check_failed=queue.id in result.slack_check_failed)


def _channel_member_ids_before(
    client: object, channel_id: str, deadline: float
) -> frozenset[str]:
    """Return every member id of a channel, reading pages until the deadline."""
    member_ids: set[str] = set()
    cursor = None
    seen_cursors: set[str] = set()
    while True:
        if time.monotonic() >= deadline:
            raise TimeoutError("membership read ran past its deadline")
        response = client.conversations_members(channel=channel_id, cursor=cursor)
        member_ids.update(response.get("members", []) or [])
        metadata = response.get("response_metadata", {}) or {}
        cursor = metadata.get("next_cursor") or None
        if not cursor or cursor in seen_cursors:
            break
        seen_cursors.add(cursor)
    return frozenset(member_ids)


def _fetch_channel_members(
    channels: set[tuple[str, str]],
    client_for_team: Callable[[str], object | None],
    deadline: float,
) -> tuple[dict[tuple[str, str], frozenset[str]], dict[tuple[str, str], str]]:
    """Read each channel's members once, in parallel, within the deadline.

    Returns (members by channel, failure reason by channel). A channel that
    cannot be read in time is a failure, not an empty membership.
    """
    members: dict[tuple[str, str], frozenset[str]] = {}
    failures: dict[tuple[str, str], str] = {}
    futures: dict[tuple[str, str], concurrent.futures.Future] = {}
    executor = concurrent.futures.ThreadPoolExecutor(
        max_workers=min(len(channels), _MAX_SLACK_WORKERS)
    )
    try:
        for key in sorted(channels):
            team_id, channel_id = key
            try:
                client = client_for_team(team_id)
            except Exception as exc:
                failures[key] = type(exc).__name__
                continue
            if client is None:
                failures[key] = "no slack client"
                continue
            futures[key] = executor.submit(_channel_member_ids_before, client, channel_id, deadline)
        done, _ = concurrent.futures.wait(
            futures.values(), timeout=max(0.0, deadline - time.monotonic())
        )
        for key, future in futures.items():
            if future not in done:
                failures[key] = "timeout"
                continue
            try:
                members[key] = future.result()
            except Exception as exc:
                failures[key] = type(exc).__name__
    finally:
        # stragglers are abandoned, not awaited: the caller must not wait past the deadline
        executor.shutdown(wait=False, cancel_futures=True)
    return members, failures

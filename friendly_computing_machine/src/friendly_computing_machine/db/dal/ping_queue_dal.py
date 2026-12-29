"""Ping queue DAL functions (scaffold)."""

import datetime
from dataclasses import dataclass, field
from enum import StrEnum

from sqlmodel import Session

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
    PingQueueSignup,
)


class JoinOutcome(StrEnum):
    JOINED = "joined"
    ALREADY_JOINED = "already_joined"
    NOT_OPEN = "not_open"
    NOT_FOUND = "not_found"


@dataclass
class PingQueueSnapshot:
    queue: PingQueue
    signups: list[PingQueueSignup] = field(default_factory=list)

    @property
    def joined_count(self) -> int:
        return len(self.signups)


def open_queue(team_id, channel_id, creator_user_id, duration, now, session=None, title=None) -> PingQueue:
    raise NotImplementedError


def set_queue_message(queue_id, message_ts, session=None) -> None:
    raise NotImplementedError


def join_queue(queue_id, team_id, user_id, now, session=None) -> JoinOutcome:
    raise NotImplementedError


def close_queue(queue_id, reason, actor_user_id, now, session=None) -> PingQueue | None:
    raise NotImplementedError


def get_queue_snapshot(queue_id, session=None) -> PingQueueSnapshot | None:
    raise NotImplementedError


def list_open_queues(session=None) -> list[PingQueue]:
    raise NotImplementedError

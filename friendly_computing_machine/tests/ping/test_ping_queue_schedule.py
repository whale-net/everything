"""Ping queue tick schedule registration: 60s, SKIP, idempotent.

The Temporal time-skipping test server does not implement CreateSchedule,
so registration runs against an in-memory client that reproduces the
server's ALREADY_EXISTS response, as in test_brain_schedules.py.
"""

import asyncio
import datetime
import logging

from temporalio.client import ScheduleAlreadyRunningError, ScheduleOverlapPolicy
from temporalio.service import RPCError, RPCStatusCode

from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.schedule import (
    PING_QUEUE_TICK_INTERVAL,
    QUEUE_REDRAW_INTERVAL,
    ping_queue_tick_schedule_id,
    queue_redraw_schedule_id,
    register_ping_queue_tick_schedule,
    register_queue_redraw_schedule,
)

APP_ENV = "test"
TASK_QUEUE = "fcm-ping-queue-schedule-test"
SCHEDULE_ID = "ping-queue-tick-test"


class _FakeScheduleClient:
    def __init__(self):
        self.schedules = {}
        self.create_attempts = 0

    async def create_schedule(self, sid, schedule):
        self.create_attempts += 1
        if sid in self.schedules:
            raise RPCError("schedule already exists", RPCStatusCode.ALREADY_EXISTS, b"")
        self.schedules[sid] = schedule


class _SdkScheduleClient(_FakeScheduleClient):
    async def create_schedule(self, sid, schedule):
        self.create_attempts += 1
        if sid in self.schedules:
            raise ScheduleAlreadyRunningError()
        self.schedules[sid] = schedule


def _run(coro):
    return asyncio.run(coro)


def test_register_creates_schedule_once():
    client = _FakeScheduleClient()
    _run(register_ping_queue_tick_schedule(client, TASK_QUEUE, APP_ENV))
    assert set(client.schedules) == {SCHEDULE_ID}
    assert client.create_attempts == 1
    assert ping_queue_tick_schedule_id(APP_ENV) == SCHEDULE_ID
    sched = client.schedules[SCHEDULE_ID]
    assert sched.action.task_queue == TASK_QUEUE


def test_register_is_noop_when_schedule_exists(caplog):
    for client_cls in (_FakeScheduleClient, _SdkScheduleClient):
        client = client_cls()
        _run(register_ping_queue_tick_schedule(client, TASK_QUEUE, APP_ENV))
        first = client.schedules[SCHEDULE_ID]
        with caplog.at_level(logging.WARNING):
            _run(register_ping_queue_tick_schedule(client, TASK_QUEUE, APP_ENV))
        assert set(client.schedules) == {SCHEDULE_ID}
        assert client.schedules[SCHEDULE_ID] is first
        assert client.create_attempts == 2
    assert not [r for r in caplog.records if r.levelno >= logging.WARNING]


def test_schedule_interval_60s_overlap_skip():
    client = _FakeScheduleClient()
    _run(register_ping_queue_tick_schedule(client, TASK_QUEUE, APP_ENV))
    sched = client.schedules[SCHEDULE_ID]
    assert PING_QUEUE_TICK_INTERVAL == datetime.timedelta(seconds=60)
    assert len(sched.spec.intervals) == 1
    assert sched.spec.intervals[0].every == datetime.timedelta(seconds=60)
    assert sched.policy.overlap == ScheduleOverlapPolicy.SKIP


REDRAW_SCHEDULE_ID = "queue-redraw-test"


def test_queue_redraw_schedule_is_20s_skip_and_idempotent():
    client = _FakeScheduleClient()
    _run(register_queue_redraw_schedule(client, TASK_QUEUE, APP_ENV))
    assert set(client.schedules) == {REDRAW_SCHEDULE_ID}
    assert client.create_attempts == 1
    assert queue_redraw_schedule_id(APP_ENV) == REDRAW_SCHEDULE_ID
    sched = client.schedules[REDRAW_SCHEDULE_ID]
    assert sched.action.task_queue == TASK_QUEUE
    assert QUEUE_REDRAW_INTERVAL == datetime.timedelta(seconds=20)
    assert len(sched.spec.intervals) == 1
    assert sched.spec.intervals[0].every == datetime.timedelta(seconds=20)
    assert sched.policy.overlap == ScheduleOverlapPolicy.SKIP

    _run(register_queue_redraw_schedule(client, TASK_QUEUE, APP_ENV))
    assert client.create_attempts == 2
    assert client.schedules[REDRAW_SCHEDULE_ID] is sched

    sdk_client = _SdkScheduleClient()
    _run(register_queue_redraw_schedule(sdk_client, TASK_QUEUE, APP_ENV))
    _run(register_queue_redraw_schedule(sdk_client, TASK_QUEUE, APP_ENV))
    assert sdk_client.create_attempts == 2
    assert set(sdk_client.schedules) == {REDRAW_SCHEDULE_ID}

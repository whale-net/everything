"""Every queue message edit goes through the shared module, with a final redraw.

Scaffold: the new workflow, activity and schedule names exist and are wired.
Behaviour runs on real Postgres in the Implementation and Testing lanes.
"""

import datetime

from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.activity import (
    run_due_queue_redraws_activity,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.schedule import (
    QUEUE_REDRAW_INTERVAL,
    queue_redraw_schedule_id,
    register_queue_redraw_schedule,
)
from friendly_computing_machine.src.friendly_computing_machine.temporal.ping_queue.workflow import (
    QueueRedrawWorkflow,
)


def test_queue_redraw_interval_is_twenty_seconds() -> None:
    assert QUEUE_REDRAW_INTERVAL == datetime.timedelta(seconds=20)


def test_queue_redraw_schedule_id_names_the_environment() -> None:
    assert queue_redraw_schedule_id("prod") == "queue-redraw-prod"


def test_queue_redraw_symbols_are_registered() -> None:
    assert callable(register_queue_redraw_schedule)
    assert callable(run_due_queue_redraws_activity)
    assert QueueRedrawWorkflow is not None

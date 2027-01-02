"""Listing the queues a person could join (scaffold checks).

The behavior tests are written in the Testing lane; this only checks the
scaffolded route and tool interface exists.
"""

from friendly_computing_machine.src.friendly_computing_machine.queue_api import (
    NOT_LINKED,
    SLACK_UNCHECKED_SENTENCE,
    ToolOutcome,
    USER_TEXT_KEY,
    list_queues,
    require_linked,
    user_text,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.routes import (
    QUEUE_API_PREFIX,
    router,
)


def test_list_queues_route_is_mounted_under_queue_api_prefix() -> None:
    paths = {getattr(route, "path", "") for route in router.routes}
    assert f"{QUEUE_API_PREFIX}/queues" in paths


def test_scaffold_names_are_exported() -> None:
    assert callable(list_queues)
    assert callable(require_linked)
    assert ToolOutcome(code=NOT_LINKED, text="x").code == "not_linked"
    assert SLACK_UNCHECKED_SENTENCE
    assert user_text("hi") == {USER_TEXT_KEY: "hi"}
    assert user_text(None) is None

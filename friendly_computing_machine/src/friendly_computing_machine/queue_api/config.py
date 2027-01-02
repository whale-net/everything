"""Settings for the queue API, read once from the environment."""

import dataclasses
import os

TOKEN_ENV = "FCM_QUEUE_API_TOKEN"
ENABLED_ENV = "FCM_QUEUE_API_ENABLED"
LINK_HELP_ENV = "FCM_MCP_LINK_HELP"


@dataclasses.dataclass(frozen=True)
class QueueApiConfig:
    """The shared service credential the Go tool server presents.

    ``tool_server_token`` comes from ``FCM_QUEUE_API_TOKEN``; the web app only
    mounts the queue API when ``FCM_QUEUE_API_ENABLED`` is true.
    """

    tool_server_token: str
    # One sentence telling a person how to link their Slack account in this
    # workspace; comes from FCM_MCP_LINK_HELP.
    link_help: str = ""

    @classmethod
    def from_env(cls) -> "QueueApiConfig":
        token = os.environ.get(TOKEN_ENV, "")
        if not token.strip():
            raise RuntimeError(f"{TOKEN_ENV} must be set when {ENABLED_ENV} is true")
        return cls(
            tool_server_token=token,
            link_help=os.environ.get(LINK_HELP_ENV, "").strip(),
        )


def queue_api_enabled() -> bool:
    return os.environ.get(ENABLED_ENV, "").strip().lower() in ("1", "true", "yes")

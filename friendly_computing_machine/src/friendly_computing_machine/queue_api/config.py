"""Settings for the queue API, read once from the environment."""

import dataclasses


@dataclasses.dataclass(frozen=True)
class QueueApiConfig:
    """The shared service credential the Go tool server presents.

    ``tool_server_token`` comes from ``FCM_QUEUE_API_TOKEN``; the web app only
    mounts the queue API when that setting is present.
    """

    tool_server_token: str

    @classmethod
    def from_env(cls) -> "QueueApiConfig":
        raise NotImplementedError("queue_api config: implemented in the Implementation lane")

"""Bolt-free ping queue publishing (scaffold)."""

import datetime

from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueue,
)


def publish_queue(client, team_id, channel_id, creator_user_id, duration, now, group_ids=(), title=None) -> PingQueue:
    raise NotImplementedError

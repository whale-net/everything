"""The one 'queue is full' thread reply, shared by the button press and the agent."""

from typing import Any

from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    render_full_thread_message,
)


def post_queue_full_reply(client: Any, snapshot: Any) -> None:
    """Post the usual 'queue is full' thread reply when a queue just filled."""
    queue = snapshot.queue
    if queue.slack_message_ts is None:
        return
    client.chat_postMessage(
        channel=queue.slack_channel_id,
        thread_ts=queue.slack_message_ts,
        text=render_full_thread_message(snapshot),
    )

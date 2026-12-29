"""/queue handlers (scaffold)."""

import logging

from slack_bolt import Ack, Respond

from friendly_computing_machine.src.friendly_computing_machine.bot.app import app
from friendly_computing_machine.src.friendly_computing_machine.bot.slack_client import (
    SlackWebClientFCM,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    PING_QUEUE_CLOSE_ACTION,
    PING_QUEUE_JOIN_ACTION,
)

logger = logging.getLogger(__name__)

PING_QUEUE_TAG_CALLBACK = "ping_queue_tag_modal"
PING_QUEUE_TITLE_BLOCK = "ping_queue_title"
PING_QUEUE_GROUPS_BLOCK = "ping_queue_groups"

QUEUE_COMMAND = "/queue"


@app.command(QUEUE_COMMAND)
def handle_queue_command(ack: Ack, respond: Respond, command, client: SlackWebClientFCM):
    raise NotImplementedError


@app.view(PING_QUEUE_TAG_CALLBACK)
def handle_queue_tag_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    raise NotImplementedError


@app.action(PING_QUEUE_JOIN_ACTION)
def handle_queue_join(ack: Ack, body, client: SlackWebClientFCM):
    raise NotImplementedError


@app.action(PING_QUEUE_CLOSE_ACTION)
def handle_queue_close(ack: Ack, body, respond: Respond, client: SlackWebClientFCM):
    raise NotImplementedError

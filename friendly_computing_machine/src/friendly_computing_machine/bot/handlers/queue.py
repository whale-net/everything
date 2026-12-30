"""/queue slash command and its join/leave/close/re-ping button handlers."""

import datetime
import json
import logging
import re
import threading
from collections import defaultdict

from slack_bolt import Ack, Respond

from friendly_computing_machine.src.friendly_computing_machine.bot.app import app
from friendly_computing_machine.src.friendly_computing_machine.bot.slack_client import (
    SlackWebClientFCM,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_group_dal import (
    list_live_ping_groups,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.ping_queue_dal import (
    DeclineOutcome,
    JoinOutcome,
    LateInterestOutcome,
    RepingOutcome,
    WithdrawOutcome,
    claim_reping,
    close_queue,
    find_recent_group_pings,
    get_queue_snapshot,
    join_queue_atomic,
    record_decline,
    record_late_interest,
    withdraw_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_publish import (
    publish_queue,
)
from friendly_computing_machine.src.friendly_computing_machine.ping.queue_render import (
    PING_QUEUE_CLOSE_ACTION,
    PING_QUEUE_DECLINE_ACTION,
    PING_QUEUE_JOIN_ACTION,
    PING_QUEUE_JOIN_OPTION_ACTION,
    PING_QUEUE_LATE_INTEREST_ACTION,
    PING_QUEUE_LEAVE_ACTION,
    PING_QUEUE_REPING_ACTION,
    render_full_thread_message,
    render_queue_blocks,
    render_queue_text,
    render_reping_message,
)

logger = logging.getLogger(__name__)

QUEUE_COMMAND = "/queue"
PING_QUEUE_TAG_CALLBACK = "ping_queue_tag_modal"
PING_QUEUE_RECENT_CONFIRM_CALLBACK = "ping_queue_recent_confirm_modal"
PING_QUEUE_TITLE_BLOCK = "ping_queue_title"
PING_QUEUE_DURATION_BLOCK = "ping_queue_duration"
PING_QUEUE_CAPACITY_BLOCK = "ping_queue_capacity"
PING_QUEUE_GROUPS_BLOCK = "ping_queue_groups"
PING_QUEUE_JOIN_OPTION_CALLBACK = "ping_queue_join_option_modal"
PING_QUEUE_ETA_MINUTES_BLOCK = "ping_queue_eta_minutes"
PING_QUEUE_ETA_NOTE_BLOCK = "ping_queue_eta_note"
MIN_ETA_MINUTES = 1
MAX_ETA_MINUTES = 180
_VALUE = "value"

DEFAULT_DURATION_MINUTES = 10
MIN_DURATION_MINUTES = 1
MAX_DURATION_MINUTES = 120
# Slack rejects a multi_static_select with more than 100 options.
MAX_TAG_OPTIONS = 100
USAGE = (
    "Usage: /queue or /queue +<P>, for example /queue or /queue +4. "
    "Duration (1-120 minutes, default is 10 minutes) is set in the pop-up menu. "
    "Optional +<P> sets player capacity (positive integer)."
)

_JOIN_ERROR_MESSAGES = {
    JoinOutcome.ALREADY_JOINED: "You're already in this queue.",
    JoinOutcome.FULL: "This queue is already full.",
    JoinOutcome.CREATOR_EXCLUDED: "As the creator, you don't take one of the +N spots.",
    JoinOutcome.NOT_OPEN: (
        "This queue is already closed, so you weren't added. "
        'Use "Late reply, interested" if you still want to register interest.'
    ),
    JoinOutcome.NOT_FOUND: "This queue could not be found.",
}

_DECLINE_ERROR_MESSAGES = {
    DeclineOutcome.ALREADY_RECORDED: "You're already listed as unable to make it.",
    DeclineOutcome.CLOSED: "This queue is already closed.",
    DeclineOutcome.NOT_FOUND: "This queue could not be found.",
}

_LATE_INTEREST_ERROR_MESSAGES = {
    LateInterestOutcome.ALREADY_RECORDED: (
        "You're already listed as late but interested on this queue."
    ),
    LateInterestOutcome.NOT_CLOSED: (
        "This queue is still open — click Join queue instead."
    ),
    LateInterestOutcome.NOT_FOUND: "This queue could not be found.",
}

_WITHDRAW_ERROR_MESSAGES = {
    WithdrawOutcome.GRACE_EXPIRED: "You can only leave within 15 minutes of joining.",
    WithdrawOutcome.NOT_SIGNED_UP: "You're not signed up for this queue.",
    WithdrawOutcome.CLOSED: "This queue is already closed.",
    WithdrawOutcome.NOT_FOUND: "This queue could not be found.",
}

_REPING_ERROR_MESSAGES = {
    RepingOutcome.NOT_CREATOR: "Only the queue creator can re-ping players.",
    RepingOutcome.NOT_CLOSED: "You can only re-ping after the queue has closed.",
    RepingOutcome.TOO_SOON: (
        "Too soon to re-ping. You can re-ping 5 minutes to 2 hours after the queue closes."
    ),
    RepingOutcome.TOO_LATE: (
        "The re-ping window (5 minutes to 2 hours after close) has passed."
    ),
    RepingOutcome.ALREADY_REPINGED: "Players have already been re-pinged for this queue.",
    RepingOutcome.NOT_FOUND: "This queue could not be found.",
}

_queue_locks = defaultdict(threading.Lock)


def _now():
    return datetime.datetime.now(datetime.UTC)


def _as_aware(when):
    if when is None or when.tzinfo is not None:
        return when
    return when.replace(tzinfo=datetime.UTC)


def _queue_message_link(client, recent):
    if not recent.slack_message_ts:
        return None
    if client is not None:
        try:
            resp = client.chat_getPermalink(
                channel=recent.slack_channel_id,
                message_ts=recent.slack_message_ts,
            )
            permalink = resp.get("permalink") if isinstance(resp, dict) else None
            if permalink:
                return permalink
        except Exception:
            logger.warning(
                "could not fetch permalink for queue %s", recent.queue_id, exc_info=True
            )
    ts_compact = recent.slack_message_ts.replace(".", "")
    return f"https://slack.com/archives/{recent.slack_channel_id}/p{ts_compact}"


def _recent_queue_status(recent):
    if recent.closed_at is None:
        state = "still open"
    elif recent.close_reason == "full":
        state = "full"
    else:
        state = "closed"
    if recent.capacity is not None:
        spots = f"{recent.joined_count}/{recent.capacity} spots filled"
    else:
        spots = f"{recent.joined_count} joined"
    parts = [state, spots]
    if recent.unreached_count > 0:
        word = "member" if recent.unreached_count == 1 else "members"
        parts.append(f"{recent.unreached_count} {word} not in channel")
    return " · ".join(parts)


def build_recent_ping_confirm_modal(recent_pings, payload, now, client=None):
    now_aware = _as_aware(now)
    lines = []
    for recent in recent_pings:
        mins = max(
            0, int((now_aware - _as_aware(recent.tagged_at)).total_seconds() // 60)
        )
        unit = "minute" if mins == 1 else "minutes"
        line = (
            f"<@{recent.tagged_by_slack_user_id}> has already pinged "
            f"*{recent.group_name}* {mins} {unit} ago."
        )
        details = _recent_queue_status(recent)
        permalink = _queue_message_link(client, recent)
        if permalink:
            line += f"\nPrevious queue ({details}): <{permalink}|View message>"
        else:
            line += f"\nPrevious queue ({details})."
        lines.append(line)
    return {
        "type": "modal",
        "callback_id": PING_QUEUE_RECENT_CONFIRM_CALLBACK,
        "private_metadata": json.dumps(payload),
        "title": _plain("Confirm recent ping"),
        "submit": _plain("Ping anyway"),
        "close": _plain("Cancel"),
        "blocks": [
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": "\n".join(lines)},
            },
            {
                "type": "context",
                "elements": [
                    {
                        "type": "mrkdwn",
                        "text": "Continue if you want to ping the group again anyway.",
                    }
                ],
            },
        ],
    }


def _respond_ephemeral(respond, text, client=None, channel_id=None, user_id=None):
    if respond is not None:
        try:
            respond(text=text, response_type="ephemeral", replace_original=False)
            return
        except Exception:
            logger.warning("ephemeral respond failed; falling back to chat_postEphemeral", exc_info=True)
    if client is not None and channel_id and user_id:
        client.chat_postEphemeral(channel=channel_id, user=user_id, text=text)


def parse_queue_args(text) -> tuple[int, int | None] | None:
    tokens = (text or "").strip().split()
    if not tokens:
        return DEFAULT_DURATION_MINUTES, None
    capacity = None
    for token in tokens:
        cap_match = re.fullmatch(r"\+(\d+)", token)
        if cap_match is not None:
            if capacity is not None:
                return None
            parsed_cap = int(cap_match.group(1))
            if parsed_cap < 1:
                return None
            capacity = parsed_cap
            continue
        return None
    return DEFAULT_DURATION_MINUTES, capacity


def parse_queue_duration_minutes(text):
    parsed = parse_queue_args(text)
    if parsed is None:
        return None
    return parsed[0]


def _plain(text):
    return {"type": "plain_text", "text": text}


def build_queue_tag_modal(
    groups,
    channel_id,
    team_id,
    duration_minutes=DEFAULT_DURATION_MINUTES,
    capacity=None,
):
    capacity_element = {
        "type": "plain_text_input",
        "action_id": _VALUE,
        "placeholder": _plain("No limit"),
    }
    if capacity is not None:
        capacity_element["initial_value"] = str(capacity)
    blocks = [
        {
            "type": "input",
            "block_id": PING_QUEUE_TITLE_BLOCK,
            "optional": True,
            "label": _plain("Title (optional)"),
            "element": {
                "type": "plain_text_input",
                "action_id": _VALUE,
                "max_length": 80,
            },
        },
        {
            "type": "input",
            "block_id": PING_QUEUE_DURATION_BLOCK,
            "optional": True,
            "label": _plain("Duration (minutes, 1-120)"),
            "element": {
                "type": "plain_text_input",
                "action_id": _VALUE,
                "initial_value": str(duration_minutes),
                "placeholder": _plain(str(DEFAULT_DURATION_MINUTES)),
            },
        },
        {
            "type": "input",
            "block_id": PING_QUEUE_CAPACITY_BLOCK,
            "optional": True,
            "label": _plain("Player spots (optional, e.g. 4)"),
            "element": capacity_element,
        },
    ]
    if groups:
        if len(groups) > MAX_TAG_OPTIONS:
            logger.warning(
                "ping group dropdown truncated to %s of %s groups",
                MAX_TAG_OPTIONS,
                len(groups),
            )
            groups = groups[:MAX_TAG_OPTIONS]
        blocks.append(
            {
                "type": "input",
                "block_id": PING_QUEUE_GROUPS_BLOCK,
                "optional": True,
                "label": _plain("Tag ping groups"),
                "element": {
                    "type": "multi_static_select",
                    "action_id": _VALUE,
                    "placeholder": _plain("Select groups"),
                    "options": [
                        {"text": _plain(g.name), "value": str(g.id)} for g in groups
                    ],
                },
            }
        )
    else:
        blocks.append(
            {
                "type": "section",
                "text": {"type": "mrkdwn", "text": "No ping groups yet."},
            }
        )
    metadata = json.dumps(
        {
            "channel_id": channel_id,
            "team_id": team_id,
            "duration_minutes": duration_minutes,
            "capacity": capacity,
        }
    )
    return {
        "type": "modal",
        "callback_id": PING_QUEUE_TAG_CALLBACK,
        "private_metadata": metadata,
        "title": _plain("Open a queue"),
        "submit": _plain("Open queue"),
        "close": _plain("Cancel"),
        "blocks": blocks,
    }


def _refresh(client, snapshot):
    queue = snapshot.queue
    if queue.slack_message_ts is None:
        logger.warning("queue %s has no message to update", queue.id)
        return
    now = _now()
    client.chat_update(
        channel=queue.slack_channel_id,
        ts=queue.slack_message_ts,
        text=render_queue_text(snapshot, now),
        blocks=render_queue_blocks(snapshot, now),
    )


def _resolve_team_id(body, queue_id):
    team_id = body.get("team", {}).get("id")
    if team_id is not None:
        return team_id
    snapshot = get_queue_snapshot(queue_id)
    return snapshot.queue.slack_team_id if snapshot else ""


@app.command(QUEUE_COMMAND)
def handle_queue_command(ack: Ack, respond: Respond, command, client: SlackWebClientFCM):
    ack()
    parsed = parse_queue_args(command.get("text", ""))
    if parsed is None:
        _respond_ephemeral(respond, USAGE)
        return
    minutes, capacity = parsed
    groups = list_live_ping_groups(command["team_id"])
    client.views_open(
        trigger_id=command["trigger_id"],
        view=build_queue_tag_modal(
            groups,
            command["channel_id"],
            command["team_id"],
            minutes,
            capacity=capacity,
        ),
    )


@app.view(PING_QUEUE_TAG_CALLBACK)
def handle_queue_tag_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    metadata = json.loads(view.get("private_metadata") or "{}")
    channel_id = metadata.get("channel_id")
    team_id = metadata.get("team_id") or body.get("team", {}).get("id")
    user_id = body["user"]["id"]
    values = view.get("state", {}).get("values", {})
    title_raw = values.get(PING_QUEUE_TITLE_BLOCK, {}).get(_VALUE, {}).get("value")
    title = title_raw.strip() if title_raw else None

    errors = {}
    if PING_QUEUE_DURATION_BLOCK in values:
        dur_raw = values.get(PING_QUEUE_DURATION_BLOCK, {}).get(_VALUE, {}).get("value")
        dur_stripped = (dur_raw or "").strip()
        if not dur_stripped:
            minutes = DEFAULT_DURATION_MINUTES
        else:
            dur_match = re.fullmatch(r"(\d+)", dur_stripped)
            if dur_match is None or int(dur_match.group(1)) not in range(
                MIN_DURATION_MINUTES, MAX_DURATION_MINUTES + 1
            ):
                errors[PING_QUEUE_DURATION_BLOCK] = (
                    f"Enter a whole number from {MIN_DURATION_MINUTES} to "
                    f"{MAX_DURATION_MINUTES}."
                )
            else:
                minutes = int(dur_match.group(1))
    else:
        minutes = int(metadata.get("duration_minutes", DEFAULT_DURATION_MINUTES))

    if PING_QUEUE_CAPACITY_BLOCK in values:
        cap_raw = values.get(PING_QUEUE_CAPACITY_BLOCK, {}).get(_VALUE, {}).get("value")
        cap_stripped = (cap_raw or "").strip()
        if not cap_stripped:
            capacity = None
        else:
            cap_match = re.fullmatch(r"\+?(\d+)", cap_stripped)
            if cap_match is None or int(cap_match.group(1)) < 1:
                errors[PING_QUEUE_CAPACITY_BLOCK] = (
                    "Enter a positive whole number or leave blank."
                )
            else:
                capacity = int(cap_match.group(1))
    else:
        meta_cap = metadata.get("capacity")
        capacity = int(meta_cap) if meta_cap is not None else None

    if errors:
        ack(response_action="errors", errors=errors)
        return

    selected = (
        values.get(PING_QUEUE_GROUPS_BLOCK, {}).get(_VALUE, {}).get("selected_options")
        or []
    )
    group_ids = tuple(int(o["value"]) for o in selected)
    now = _now()
    if group_ids:
        recent_pings = find_recent_group_pings(team_id, group_ids, now)
        if recent_pings:
            payload = {
                "channel_id": channel_id,
                "team_id": team_id,
                "duration_minutes": minutes,
                "capacity": capacity,
                "title": title,
                "group_ids": list(group_ids),
            }
            ack(
                response_action="push",
                view=build_recent_ping_confirm_modal(
                    recent_pings, payload, now, client=client
                ),
            )
            return
    try:
        publish_queue(
            client,
            team_id,
            channel_id,
            user_id,
            datetime.timedelta(minutes=minutes),
            now,
            group_ids=group_ids,
            title=title,
            capacity=capacity,
        )
    except Exception:
        logger.exception("could not post queue for %s", user_id)
        ack(
            response_action="errors",
            errors={PING_QUEUE_TITLE_BLOCK: "Could not post the queue here."},
        )
        return
    ack()


@app.view(PING_QUEUE_RECENT_CONFIRM_CALLBACK)
def handle_queue_recent_confirm_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    metadata = json.loads(view.get("private_metadata") or "{}")
    channel_id = metadata.get("channel_id")
    team_id = metadata.get("team_id") or body.get("team", {}).get("id")
    minutes = int(metadata.get("duration_minutes", DEFAULT_DURATION_MINUTES))
    meta_cap = metadata.get("capacity")
    capacity = int(meta_cap) if meta_cap is not None else None
    title = metadata.get("title")
    group_ids = tuple(int(g) for g in metadata.get("group_ids") or ())
    user_id = body["user"]["id"]
    try:
        publish_queue(
            client,
            team_id,
            channel_id,
            user_id,
            datetime.timedelta(minutes=minutes),
            _now(),
            group_ids=group_ids,
            title=title,
            capacity=capacity,
        )
    except Exception:
        logger.exception("could not post confirmed queue for %s", user_id)
        if channel_id:
            client.chat_postEphemeral(
                channel=channel_id,
                user=user_id,
                text="Could not post the queue here.",
            )
    ack(response_action="clear")


@app.action(PING_QUEUE_JOIN_ACTION)
def handle_queue_join(ack: Ack, body, client: SlackWebClientFCM, respond: Respond = None):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        team_id = _resolve_team_id(body, queue_id)
        now = _now()
        outcome, snapshot, just_filled = join_queue_atomic(
            queue_id, team_id, user_id, now
        )
        if outcome == JoinOutcome.JOINED:
            if snapshot is not None:
                _refresh(client, snapshot)
                if just_filled and snapshot.queue.slack_message_ts is not None:
                    client.chat_postMessage(
                        channel=snapshot.queue.slack_channel_id,
                        thread_ts=snapshot.queue.slack_message_ts,
                        text=render_full_thread_message(snapshot),
                    )
            else:
                logger.warning("join for unknown queue %s", queue_id)
            return
        if (
            outcome == JoinOutcome.NOT_OPEN
            and snapshot is not None
            and snapshot.queue.close_reason == "expired"
            and _as_aware(snapshot.queue.closed_at) == _as_aware(now)
        ):
            _refresh(client, snapshot)
        msg = _JOIN_ERROR_MESSAGES.get(outcome)
        if msg is not None:
            channel_id = (
                snapshot.queue.slack_channel_id
                if snapshot is not None
                else body.get("channel", {}).get("id")
            )
            _respond_ephemeral(
                respond, msg, client=client, channel_id=channel_id, user_id=user_id
            )


def build_join_option_modal(queue_id, team_id):
    return {
        "type": "modal",
        "callback_id": PING_QUEUE_JOIN_OPTION_CALLBACK,
        "private_metadata": json.dumps({"queue_id": queue_id, "team_id": team_id}),
        "title": _plain("Join with option"),
        "submit": _plain("Join queue"),
        "close": _plain("Cancel"),
        "blocks": [
            {
                "type": "input",
                "block_id": PING_QUEUE_ETA_MINUTES_BLOCK,
                "label": _plain(
                    f"Minutes until ready ({MIN_ETA_MINUTES}-{MAX_ETA_MINUTES})"
                ),
                "element": {
                    "type": "plain_text_input",
                    "action_id": _VALUE,
                    "placeholder": _plain("20"),
                },
            },
            {
                "type": "input",
                "block_id": PING_QUEUE_ETA_NOTE_BLOCK,
                "optional": True,
                "label": _plain("Note / rationale (optional)"),
                "element": {
                    "type": "plain_text_input",
                    "action_id": _VALUE,
                    "max_length": 120,
                    "placeholder": _plain("e.g. I will join but need 20 minutes"),
                },
            },
        ],
    }


@app.action(PING_QUEUE_JOIN_OPTION_ACTION)
def handle_queue_join_option(
    ack: Ack, body, client: SlackWebClientFCM, respond: Respond = None
):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    team_id = _resolve_team_id(body, queue_id)
    now = _now()
    snapshot = get_queue_snapshot(queue_id)
    if snapshot is None or snapshot.queue.slack_team_id != team_id:
        _respond_ephemeral(
            respond,
            _JOIN_ERROR_MESSAGES[JoinOutcome.NOT_FOUND],
            client=client,
            channel_id=body.get("channel", {}).get("id"),
            user_id=user_id,
        )
        return
    close_at = snapshot.queue.close_at
    if close_at.tzinfo is None:
        close_at = close_at.replace(tzinfo=datetime.UTC)
    past_close = not (close_at > now)
    if past_close or (
        snapshot.queue.closed_at is not None and snapshot.queue.close_reason != "full"
    ):
        if past_close and snapshot.queue.closed_at is None:
            with _queue_locks[queue_id]:
                close_queue(queue_id, "expired", None, now)
                refreshed = get_queue_snapshot(queue_id)
                if refreshed is not None:
                    _refresh(client, refreshed)
        _respond_ephemeral(
            respond,
            _JOIN_ERROR_MESSAGES[JoinOutcome.NOT_OPEN],
            client=client,
            channel_id=snapshot.queue.slack_channel_id,
            user_id=user_id,
        )
        return
    client.views_open(
        trigger_id=body["trigger_id"],
        view=build_join_option_modal(queue_id, team_id),
    )


@app.view(PING_QUEUE_JOIN_OPTION_CALLBACK)
def handle_queue_join_option_submit(ack: Ack, body, view, client: SlackWebClientFCM):
    metadata = json.loads(view.get("private_metadata") or "{}")
    queue_id = int(metadata["queue_id"])
    team_id = metadata.get("team_id") or body.get("team", {}).get("id")
    user_id = body["user"]["id"]
    values = view.get("state", {}).get("values", {})
    minutes_raw = (
        values.get(PING_QUEUE_ETA_MINUTES_BLOCK, {}).get(_VALUE, {}).get("value")
    )
    minutes_stripped = (minutes_raw or "").strip()
    minutes_match = re.fullmatch(r"(\d+)", minutes_stripped)
    if minutes_match is None or int(minutes_match.group(1)) not in range(
        MIN_ETA_MINUTES, MAX_ETA_MINUTES + 1
    ):
        ack(
            response_action="errors",
            errors={
                PING_QUEUE_ETA_MINUTES_BLOCK: (
                    f"Enter a whole number from {MIN_ETA_MINUTES} to {MAX_ETA_MINUTES}."
                )
            },
        )
        return
    minutes = int(minutes_match.group(1))
    note_raw = values.get(PING_QUEUE_ETA_NOTE_BLOCK, {}).get(_VALUE, {}).get("value")
    eta_note = note_raw.strip() if note_raw and note_raw.strip() else None
    now = _now()
    eta_at = now + datetime.timedelta(minutes=minutes)
    with _queue_locks[queue_id]:
        outcome, snapshot, just_filled = join_queue_atomic(
            queue_id,
            team_id,
            user_id,
            now,
            eta_at=eta_at,
            eta_note=eta_note,
            update_existing_eta=True,
        )
        if outcome not in (JoinOutcome.JOINED, JoinOutcome.ETA_UPDATED):
            # Refresh stale Slack message if the queue expired while the modal was open.
            if (
                outcome == JoinOutcome.NOT_OPEN
                and snapshot is not None
                and snapshot.queue.close_reason == "expired"
                and _as_aware(snapshot.queue.closed_at) == _as_aware(now)
            ):
                _refresh(client, snapshot)
            msg = _JOIN_ERROR_MESSAGES.get(outcome, "Could not join this queue.")
            ack(
                response_action="errors",
                errors={PING_QUEUE_ETA_MINUTES_BLOCK: msg},
            )
            return
        if snapshot is not None:
            _refresh(client, snapshot)
            if just_filled and snapshot.queue.slack_message_ts is not None:
                client.chat_postMessage(
                    channel=snapshot.queue.slack_channel_id,
                    thread_ts=snapshot.queue.slack_message_ts,
                    text=render_full_thread_message(snapshot),
                )
        else:
            logger.warning("delayed join for unknown queue %s", queue_id)
    ack()


@app.action(PING_QUEUE_LEAVE_ACTION)
def handle_queue_leave(ack: Ack, body, respond: Respond, client: SlackWebClientFCM):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        team_id = _resolve_team_id(body, queue_id)
        outcome, snapshot, reopened = withdraw_queue(
            queue_id, team_id, user_id, _now()
        )
        if outcome == WithdrawOutcome.WITHDRAWN:
            if snapshot is not None:
                _refresh(client, snapshot)
            text = (
                "You left the queue — your spot is open again."
                if reopened
                else "You left the queue."
            )
            _respond_ephemeral(respond, text)
            return
        msg = _WITHDRAW_ERROR_MESSAGES.get(outcome)
        if msg is not None:
            _respond_ephemeral(respond, msg)


@app.action(PING_QUEUE_REPING_ACTION)
def handle_queue_reping(ack: Ack, body, respond: Respond, client: SlackWebClientFCM):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        team_id = _resolve_team_id(body, queue_id)
        outcome, snapshot = claim_reping(queue_id, team_id, user_id, _now())
        if outcome == RepingOutcome.ALLOWED:
            if snapshot is not None:
                if snapshot.queue.slack_message_ts is not None:
                    client.chat_postMessage(
                        channel=snapshot.queue.slack_channel_id,
                        thread_ts=snapshot.queue.slack_message_ts,
                        text=render_reping_message(snapshot),
                    )
                _refresh(client, snapshot)
            return
        msg = _REPING_ERROR_MESSAGES.get(outcome)
        if msg is not None:
            _respond_ephemeral(respond, msg)


@app.action(PING_QUEUE_DECLINE_ACTION)
def handle_queue_decline(
    ack: Ack, body, client: SlackWebClientFCM, respond: Respond = None
):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        team_id = _resolve_team_id(body, queue_id)
        now = _now()
        outcome, snapshot = record_decline(queue_id, team_id, user_id, now)
        channel_id = (
            snapshot.queue.slack_channel_id
            if snapshot is not None
            else body.get("channel", {}).get("id")
        )
        if outcome == DeclineOutcome.RECORDED:
            if snapshot is not None:
                _refresh(client, snapshot)
            _respond_ephemeral(
                respond,
                "Got it — you're marked as can't make it.",
                client=client,
                channel_id=channel_id,
                user_id=user_id,
            )
            return
        if (
            outcome == DeclineOutcome.CLOSED
            and snapshot is not None
            and snapshot.queue.close_reason == "expired"
            and _as_aware(snapshot.queue.closed_at) == _as_aware(now)
        ):
            _refresh(client, snapshot)
        msg = _DECLINE_ERROR_MESSAGES.get(outcome)
        if msg is not None:
            _respond_ephemeral(
                respond, msg, client=client, channel_id=channel_id, user_id=user_id
            )


@app.action(PING_QUEUE_LATE_INTEREST_ACTION)
def handle_queue_late_interest(
    ack: Ack, body, client: SlackWebClientFCM, respond: Respond = None
):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        team_id = _resolve_team_id(body, queue_id)
        outcome, snapshot = record_late_interest(queue_id, team_id, user_id, _now())
        channel_id = (
            snapshot.queue.slack_channel_id
            if snapshot is not None
            else body.get("channel", {}).get("id")
        )
        if outcome == LateInterestOutcome.RECORDED:
            if snapshot is not None:
                _refresh(client, snapshot)
            _respond_ephemeral(
                respond,
                "Got it — you're registered as late to reply but interested (non-blocking).",
                client=client,
                channel_id=channel_id,
                user_id=user_id,
            )
            return
        msg = _LATE_INTEREST_ERROR_MESSAGES.get(outcome)
        if msg is not None:
            _respond_ephemeral(
                respond, msg, client=client, channel_id=channel_id, user_id=user_id
            )


@app.action(PING_QUEUE_CLOSE_ACTION)
def handle_queue_close(ack: Ack, body, respond: Respond, client: SlackWebClientFCM):
    ack()
    user_id = body["user"]["id"]
    queue_id = int(body["actions"][0]["value"])
    with _queue_locks[queue_id]:
        snapshot = get_queue_snapshot(queue_id)
        if snapshot is None:
            logger.warning("close requested for unknown queue %s", queue_id)
            return
        if snapshot.queue.creator_slack_user_id != user_id:
            _respond_ephemeral(
                respond, "Only the person who opened this queue can close it."
            )
            return
        close_queue(queue_id, "creator", user_id, _now())
        snapshot = get_queue_snapshot(queue_id)
        if snapshot is not None:
            _refresh(client, snapshot)
    logger.info("queue %s closed by %s", queue_id, user_id)

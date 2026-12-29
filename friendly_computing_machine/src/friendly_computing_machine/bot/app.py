import logging
import os
from dataclasses import dataclass
from datetime import datetime, timedelta
from threading import Lock
from typing import Optional

from slack_bolt import App
from slack_bolt.authorization import AuthorizeResult
from slack_bolt.error import BoltError

from friendly_computing_machine.src.friendly_computing_machine.bot.slack_client import (
    SlackWebClientFCM,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    decrypt_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    get_agent_link_for_channel,
    get_bot_slack_user_slack_ids,
    get_music_polls,
    get_slack_channel,
    get_slack_installation,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (
    MusicPoll,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import (
    SlackChannel,
)

__GLOBALS = {}


logger = logging.getLogger(__name__)
bot_config_lock = Lock()


def init_web_client(slack_bot_token: str):
    if "slack_web_client" in __GLOBALS:
        raise RuntimeError("double slack web client init")
    __GLOBALS["slack_web_client"] = SlackWebClientFCM(
        token=slack_bot_token,
        logger=logging.getLogger("slack_web"),
    )
    __GLOBALS["fallback_slack_bot_token"] = slack_bot_token


# Slack app instance (initialized lazily)
_app_instance = None


def authorize_workspace(
    enterprise_id: Optional[str] = None,
    team_id: Optional[str] = None,
    user_id: Optional[str] = None,
) -> AuthorizeResult:
    """Resolve Bolt authorization for team_id via Postgres with NFR1 fallback.

    Active DB installation rows are decrypted in memory without an auth.test
    round-trip. Inactive rows (active=False) are rejected without env fallback.
    Missing rows fall back to SLACK_BOT_TOKEN (or init_web_client token) with a
    WARNING log.
    """
    if team_id:
        row = get_slack_installation(team_id, active_only=False)
        if row is not None:
            if not row.active:
                logger.info(
                    "Slack installation inactive for team_id=%s; rejecting Bolt authorization without fallback",
                    team_id,
                )
                raise BoltError(f"Slack installation inactive for team_id={team_id}")
            token = decrypt_token(row.bot_token_enc)
            return AuthorizeResult(
                enterprise_id=row.enterprise_id or enterprise_id,
                team_id=row.team_id,
                bot_id=row.bot_user_id,
                bot_user_id=row.bot_user_id,
                bot_token=token,
            )

    fallback_token = _get_fallback_slack_bot_token()
    if fallback_token:
        logger.warning(
            "No Slack installation row for team_id=%s; falling back to SLACK_BOT_TOKEN",
            team_id or "",
        )
        return AuthorizeResult(
            enterprise_id=enterprise_id,
            team_id=team_id,
            bot_token=fallback_token,
        )

    raise BoltError(f"No active Slack installation found for team_id={team_id or ''}")


def get_slack_app() -> App:
    """Get the Slack app instance, initializing it if needed."""
    global _app_instance
    if _app_instance is None:
        _app_instance = App(
            authorize=authorize_workspace,
            logger=logging.getLogger("slack_bolt"),
        )
    return _app_instance


class _AppProxy:
    """Proxy object that defers to the real app when methods are called."""

    def __getattr__(self, name):
        return getattr(get_slack_app(), name)

    def __call__(self, *args, **kwargs):
        return get_slack_app()(*args, **kwargs)


# Create a proxy that can be imported and used with decorators
app = _AppProxy()


@dataclass
class MusicPollInfo:
    music_poll: MusicPoll
    slack_channel: SlackChannel


@dataclass
class SlackBotConfig:
    music_poll_infos: list[MusicPollInfo]
    BOT_SLACK_USER_IDS: set[str]
    as_of: datetime

    REFRESH_PERIOD: timedelta = timedelta(minutes=1)

    @classmethod
    def create(cls):
        # this is not an ideal solution, but it works for now
        music_polls = get_music_polls()
        music_poll_infos = [
            MusicPollInfo(
                music_poll=poll,
                slack_channel=get_slack_channel(poll.slack_channel_id),
            )
            for poll in music_polls
        ]

        return SlackBotConfig(
            music_poll_infos=music_poll_infos,
            BOT_SLACK_USER_IDS=get_bot_slack_user_slack_ids(),
            as_of=datetime.now(),
        )


def get_bot_config(should_ignore_cache: bool = False) -> SlackBotConfig:
    # assuming that this function is not thread safe when called by bolt and adding a lock
    # TODO - improve config access
    if should_ignore_cache:
        logger.info("ignoring slackbot config cache")
        return SlackBotConfig.create()
    if not bot_config_lock.acquire(timeout=10):
        raise RuntimeError("bot lock timeout")
    config = __GLOBALS.get("bot_config")
    if config is None:
        logger.info("creating slackbot config for the first time")
        config = SlackBotConfig.create()
    elif config.as_of + SlackBotConfig.REFRESH_PERIOD < datetime.now():
        logger.info("slackbot config has expired, refreshing")
        config = SlackBotConfig.create()
    __GLOBALS["bot_config"] = config
    bot_config_lock.release()
    return config


SLACK_CLIENT_CACHE_TTL = timedelta(minutes=1)
_slack_client_cache_lock = Lock()
_slack_client_by_team: dict[str, tuple[Optional[SlackWebClientFCM], datetime]] = {}


def _get_fallback_slack_bot_token() -> str:
    env_token = os.environ.get("SLACK_BOT_TOKEN", "").strip()
    if env_token:
        return env_token
    return str(__GLOBALS.get("fallback_slack_bot_token", "") or "").strip()


def evict_slack_web_client(team_id: str) -> None:
    """Immediately drop any cached SlackWebClientFCM for team_id."""
    with _slack_client_cache_lock:
        _slack_client_by_team.pop(team_id, None)


def get_slack_web_client(team_id: Optional[str] = None) -> Optional[SlackWebClientFCM]:
    """Resolve a SlackWebClientFCM for team_id via a short-TTL cache over Postgres.

    When team_id is provided:
    - Active DB installation rows are decrypted in memory and cached.
    - Inactive DB rows (active=False) return None without env fallback.
    - Missing DB rows fall back to SLACK_BOT_TOKEN (or init_web_client token)
      with a WARNING log, or return None if no fallback token is set.

    When team_id is omitted (legacy callers not yet migrated), returns the
    single-token client initialized via init_web_client or SLACK_BOT_TOKEN.
    """
    if team_id is None:
        client = __GLOBALS.get("slack_web_client")
        if client is not None:
            return client
        fallback_token = _get_fallback_slack_bot_token()
        if fallback_token:
            logger.warning(
                "get_slack_web_client() called without team_id; falling back to SLACK_BOT_TOKEN"
            )
            return SlackWebClientFCM(
                token=fallback_token,
                logger=logging.getLogger("slack_web"),
            )
        raise RuntimeError("client not init")

    if not team_id:
        return None

    now = datetime.now()
    with _slack_client_cache_lock:
        cached = _slack_client_by_team.get(team_id)
        if cached is not None and cached[1] + SLACK_CLIENT_CACHE_TTL >= now:
            return cached[0]

    installation = get_slack_installation(team_id, active_only=False)
    client: Optional[SlackWebClientFCM]
    if installation is not None:
        if not installation.active:
            logger.info(
                "Slack installation inactive for team_id=%s; skipping SLACK_BOT_TOKEN fallback",
                team_id,
            )
            client = None
        else:
            token = decrypt_token(installation.bot_token_enc)
            client = SlackWebClientFCM(
                token=token,
                logger=logging.getLogger("slack_web"),
            )
    else:
        fallback_token = _get_fallback_slack_bot_token()
        if fallback_token:
            logger.warning(
                "No Slack installation row for team_id=%s; falling back to SLACK_BOT_TOKEN",
                team_id,
            )
            client = SlackWebClientFCM(
                token=fallback_token,
                logger=logging.getLogger("slack_web"),
            )
        else:
            client = None

    with _slack_client_cache_lock:
        _slack_client_by_team[team_id] = (client, now)
    return client


# ------
# per-channel whagent-net agent link cache
#
# Unlike SlackBotConfig above (which eagerly loads and refreshes every
# music-poll channel's config as one blob), the agent-link table is
# expected to be sparse and this lookup sits on a hot path (every
# app_mention) -- so this caches lazily, one channel at a time, rather
# than eagerly loading every channel's link up front.

AGENT_LINK_CACHE_TTL = timedelta(minutes=1)
agent_link_cache_lock = Lock()
_agent_link_by_channel: dict[int, tuple[Optional[str], datetime]] = {}


def get_agent_id_for_channel(slack_channel_id: int) -> Optional[str]:
    """Return the enabled whagent-net agent_id linked to a channel DB id, if any.

    slack_channel_id is the SlackChannel row's own id (not Slack's string
    channel id) -- same as SlackChannelAgentLink.slack_channel_id.
    """
    now = datetime.now()
    with agent_link_cache_lock:
        cached = _agent_link_by_channel.get(slack_channel_id)
        if cached is not None and cached[1] + AGENT_LINK_CACHE_TTL >= now:
            return cached[0]

    link = get_agent_link_for_channel(slack_channel_id)
    agent_id = link.whagent_agent_id if link is not None else None

    with agent_link_cache_lock:
        _agent_link_by_channel[slack_channel_id] = (agent_id, now)
    return agent_id

import logging
import re
from datetime import UTC, datetime, timedelta
from typing import Optional

from slack_sdk.errors import SlackApiError

from friendly_computing_machine.src.friendly_computing_machine.bot.app import (
    get_bot_config,
    get_slack_web_client,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.slack_client import SlackWebClientFCM
from friendly_computing_machine.src.friendly_computing_machine.bot.task.abstracttask import (
    AbstractTask,
    OneOffTask,
    ScheduledAbstractTask,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.util import slack_send_message
from friendly_computing_machine.src.friendly_computing_machine.db.dal import (
    find_poll_instance_messages,
    get_music_poll_responses,
    get_slack_channel,
    get_unprocessed_music_poll_instances,
    insert_music_poll_instance,
    list_opted_in_channel_slack_ids,
    reconcile_message_reactions,
    insert_music_poll_responses,
    upsert_message,
)
from friendly_computing_machine.src.friendly_computing_machine.db.jobsql import (
    backfill_init_music_poll_instances,
    backfill_init_music_polls,
    backfill_music_poll_instance_next_id,
    backfill_slack_messages_slack_channel_id,
    backfill_slack_messages_slack_team_id,
    backfill_slack_messages_slack_user_id,
    delete_slack_message_duplicates,
)
from friendly_computing_machine.src.friendly_computing_machine.models.music_poll import (
    MusicPollInstance,
    MusicPollResponseCreate,
)
from friendly_computing_machine.src.friendly_computing_machine.models.slack import SlackMessageCreate
from friendly_computing_machine.src.friendly_computing_machine.models.task import TaskInstanceStatus

logger = logging.getLogger(__name__)


class MusicPollPostPoll(ScheduledAbstractTask):
    OLD_TEMPLATE: str = """:catjam: `IT'S` :catjam: `CAT` :catjam: `JAM` :catjam: `TIME` :catjam:

:arrow_down_small: Post a song in the thread below :thread: :arrow_down_small: :whale:
"""

    def _run(self) -> TaskInstanceStatus:
        # TODO - templates from db

        # it is convenient to have same shared cache-type object as the event listener thread
        # ignore cache, since this job runs less frequently
        config = get_bot_config(should_ignore_cache=True)
        logger.info("music poll info %s", config.music_poll_infos)
        for poll_info in config.music_poll_infos:
            # all polls must have a message to start. For some reason.
            poll_message = slack_send_message(
                poll_info.slack_channel.slack_id,
                message=":catjam: any cat jammers? :catjam:",
                team_id=poll_info.slack_channel.slack_team_slack_id,
            )
            if poll_message is None:
                logger.warning(
                    "skipping music poll post in %s: no active Slack client for team_id=%s",
                    poll_info.slack_channel.slack_id,
                    poll_info.slack_channel.slack_team_slack_id,
                )
                continue
            logger.info("sent poll message id=%s", poll_message.id)
            insert_music_poll_instance(
                poll_info.music_poll.to_instance(poll_message.id)
            )

            backfill_music_poll_instance_next_id()

            # TODO - process the most recent poll here

            # No need to start thread anymore
            # slack_send_message(
            #     channel_slack_id, ":thread: starter", thread_ts=base_message.ts
            # )

        return TaskInstanceStatus.OK

    @property
    def period(self) -> timedelta:
        return timedelta(days=7)

    @property
    def start_date(self) -> datetime:
        return datetime(2024, 11, 30)


class MusicPollProcessPoll(AbstractTask):
    URL_PATTERN = re.compile(
        r"(?:http[s]?://|www\.)(?:[a-zA-Z]|[0-9]|[$-_@.&+]|[!*\\(\\),]|(?:%[0-9a-fA-F][0-9a-fA-F]))+"
    )

    @property
    def period(self) -> timedelta:
        # this should really be set to run once the post poll is complete
        # but doing this spinning style for now
        # TODO - dependent tasks
        return timedelta(hours=1)

    def _run(self) -> TaskInstanceStatus:
        # find polls whose voting window is closed
        # TODO - live poll processing - maybe better suited for the event handler
        # TODO - a week with no links is re-selected on every pass, because
        #   nothing marks it as processed; a field recording that a window was
        #   read would end that, at the cost of never re-reading it
        instances_to_process = get_unprocessed_music_poll_instances()

        for poll_instance in instances_to_process:
            logger.info("processing poll instance %s", poll_instance.id)
            MusicPollProcessPoll._process_poll_instance(poll_instance)

        return TaskInstanceStatus.OK

    @staticmethod
    def _process_poll_instance(poll_instance: MusicPollInstance):
        # a window is re-read every hour, so each message may only be turned
        # into response rows once however many passes it survives
        already_recorded = {
            response.slack_message_id
            for response in get_music_poll_responses(poll_instance.id)
        }
        messages = find_poll_instance_messages(poll_instance)
        for message in messages:
            if message.id in already_recorded:
                continue
            # Extract URLs from message text
            urls = re.findall(MusicPollProcessPoll.URL_PATTERN, message.text)
            responses = [
                MusicPollResponseCreate(
                    music_poll_instance_id=poll_instance.id,
                    slack_message_id=message.id,
                    slack_user_id=message.slack_user_id,
                    url=url,
                    # TODO - this should be whatever timezone the db is in
                    # hopefully there is a conversion
                    # but for now this field at least doesn't matter
                    created_at=datetime.now(),
                )
                for url in urls
            ]
            insert_music_poll_responses(responses)
            # Cache normalized metadata and trigger best-effort research (never fails ingestion).
            try:
                from friendly_computing_machine.src.friendly_computing_machine.music_metadata.pipeline import (
                    ensure_track_metadata,
                    research_track,
                )

                for url in urls:
                    meta = ensure_track_metadata(url)
                    if meta is not None and getattr(meta, "fetch_status", None) == "ok":
                        try:
                            from friendly_computing_machine.src.friendly_computing_machine.whagent.client import (
                                get_whagent_client,
                            )

                            whagent_client = get_whagent_client()
                        except Exception:
                            logger.debug(
                                "whagent client unavailable; skipping research for %s",
                                meta.song_identity,
                            )
                            whagent_client = None
                        if whagent_client is not None:
                            try:
                                research_track(
                                    meta.song_identity,
                                    whagent_client=whagent_client,
                                )
                            except Exception:
                                logger.warning(
                                    "track research failed for %s",
                                    meta.song_identity,
                                    exc_info=True,
                                )
            except Exception:
                logger.exception(
                    "failed caching track metadata for message_id=%s", message.id
                )


class MusicPollInit(OneOffTask):
    """
    The music poll response logging was added before any musicpoll database stuff was added.
    So this will initialize the database with the past polls
    """

    def _run(self) -> TaskInstanceStatus:
        backfill_init_music_polls()
        logger.info("music poll backfilled for init")
        backfill_init_music_poll_instances()
        logger.info("music poll instance backfilled for init")
        return TaskInstanceStatus.OK


class _ReactionBackfillState:
    """Reaction reconcile for one run; a missing reactions:read scope is
    logged once and skips the rest of the reaction work."""

    def __init__(self) -> None:
        self.disabled = False

    def reconcile(self, channel_slack_id: str, msg: dict) -> None:
        if self.disabled or msg.get("ts") is None:
            return
        try:
            reconcile_message_reactions(
                channel_slack_id, msg["ts"], msg.get("reactions") or []
            )
        except SlackApiError as e:
            if e.response is not None and e.response.get("error") == "missing_scope":
                logger.error(
                    "reaction backfill skipped: Slack app lacks reactions:read"
                )
                self.disabled = True
            else:
                raise


# TODO - this should probably not be a job, and instead moved into the music poll processor
class MusicPollArchiveMessages(AbstractTask):
    """
    Daily archive of messages in music-poll channels and Shitposter-opted-in
    channels. Reactions are reconciled for opted-in channels only. The class
    name is the registered task identity, so it is kept.
    """

    @property
    def period(self) -> timedelta:
        return timedelta(days=1)

    def _run(self) -> TaskInstanceStatus:
        delete_slack_message_duplicates()

        bot_config = get_bot_config(should_ignore_cache=True)
        # TODO - this is the same logic as the event handler for now
        music_poll_channel_slack_ids = {
            info.slack_channel.slack_id for info in bot_config.music_poll_infos
        }
        # current opt-in state, read uncached from the control plane
        opted_in_channel_slack_ids = list_opted_in_channel_slack_ids()
        archive_channel_slack_ids = (
            music_poll_channel_slack_ids | opted_in_channel_slack_ids
        )
        reaction_state = _ReactionBackfillState()

        channel_team_ids = {
            info.slack_channel.slack_id: info.slack_channel.slack_team_slack_id
            for info in bot_config.music_poll_infos
        }
        # free slack is 90 days, no need for more
        # one less to avoid any odd off by one errors
        search_start_unix_timestamp = (
            datetime.now(UTC) - timedelta(days=89)
        ).timestamp()
        for channel_slack_id in archive_channel_slack_ids:
            team_id = channel_team_ids.get(channel_slack_id)
            if not team_id:
                slack_channel = get_slack_channel(
                    slack_channel_slack_id=channel_slack_id
                )
                team_id = (
                    slack_channel.slack_team_slack_id
                    if slack_channel is not None
                    else None
                )
            if not team_id:
                logger.warning(
                    "skipping archive for channel=%s: no owning SlackChannel/team_id found",
                    channel_slack_id,
                )
                continue
            slack_client = get_slack_web_client(team_id)
            if slack_client is None:
                logger.warning(
                    "skipping archive for channel=%s: no active Slack client for team_id=%s",
                    channel_slack_id,
                    team_id,
                )
                continue
            MusicPollArchiveMessages._archive_slack_channel(
                channel_slack_id,
                slack_client,
                max_ts_offset=search_start_unix_timestamp,
                reaction_state=(
                    reaction_state
                    if channel_slack_id in opted_in_channel_slack_ids
                    else None
                ),
                team_slack_id=team_id,
            )
        logger.info("primary message backfill completed")

        # run extra backfill tasks
        backfill_slack_messages_slack_channel_id()
        backfill_slack_messages_slack_user_id()
        backfill_slack_messages_slack_team_id()
        logger.info("extra backfill tasks completed")

        return TaskInstanceStatus.OK

    @staticmethod
    def _archive_slack_channel(
        slack_channel_slack_id: str,
        slack_client: SlackWebClientFCM,
        max_ts_offset: Optional[float] = None,
        reaction_state: Optional["_ReactionBackfillState"] = None,
        team_slack_id: Optional[str] = None,
    ) -> None:
        if max_ts_offset is None:
            # 30 day lookback by default, should be enough
            # gives 30 days to catch this
            max_ts_offset = (datetime.now(UTC) - timedelta(days=30)).timestamp()

        def archive_message_batch(
            m_batch, t_batch
        ) -> tuple[list[dict], list[dict], list[int]]:
            """
            Archive a batch of messages
            :param m_batch: message batch incoming
            :param t_batch: thread batch incoming
            :return:
            """
            ids = []
            thread_batch = []
            msg_batch = m_batch + t_batch
            resolved_team_id = (
                team_slack_id if team_slack_id is not None else slack_client.team_id
            )
            for msg in msg_batch:
                # upsert the message
                create = SlackMessageCreate.from_slack_message_json(
                    msg,
                    # specify because we pulled it down and I don't think it's included in the response
                    slack_channel_slack_id=slack_channel_slack_id,
                    team_slack_id=resolved_team_id,
                )
                # this is too much info but was useful for debug, although not useful enough
                # logger.info('upserting message %s %s %s', create.slack_id, create.ts, create.text)
                message_instance = upsert_message(create)
                ids.append(message_instance.id)
                if reaction_state is not None:
                    reaction_state.reconcile(slack_channel_slack_id, msg)
                logger.debug("upserted message %s", message_instance.id)

                # if this is a thread message, pick up replies
                if msg.get("thread_ts") is not None and msg.get("ts") == msg.get(
                    "thread_ts"
                ):
                    message_replies = slack_client.conversations_replies(
                        channel=slack_channel_slack_id,
                        ts=msg.get("thread_ts"),
                    )
                    # remove the root thread message from this batch
                    reply_messages = [
                        message
                        for message in (message_replies["messages"] or [])
                        if message.get("ts") != msg.get("thread_ts")
                    ]
                    logger.info("found %s thread messages", len(reply_messages))
                    thread_batch += reply_messages

            # get the next batch
            # if we have no messages, we are done
            oldest_ts = (
                min(map(lambda msg: float(msg["ts"]), m_batch))
                if len(m_batch) > 0
                else max_ts_offset
            )
            next_fetch = MusicPollArchiveMessages._fetch_slack_messages(
                slack_channel_slack_id,
                slack_client,
                oldest_ts=max_ts_offset,
                latest_ts=oldest_ts,
            )
            logger.info("fetched %s messages", len(next_fetch))
            return next_fetch, thread_batch, ids

        message_batch = MusicPollArchiveMessages._fetch_slack_messages(
            slack_channel_slack_id,
            slack_client,
            oldest_ts=max_ts_offset,
        )
        thread_batch = []
        while len(message_batch) > 0 or len(thread_batch) > 0:
            message_batch, thread_batch, updated_ids = archive_message_batch(
                message_batch, thread_batch
            )
            logger.info("upserted %s messages", len(updated_ids))

    @staticmethod
    def _fetch_slack_messages(
        slack_channel_slack_id: str,
        slack_client: SlackWebClientFCM,
        oldest_ts: float,
        latest_ts: Optional[float | str] = None,
    ) -> list[dict]:
        if oldest_ts == latest_ts:
            return []
        response = slack_client.conversations_history(
            channel=slack_channel_slack_id,
            latest=str(latest_ts) if latest_ts is not None else None,
            oldest=str(oldest_ts),
        )
        return response["messages"] or []

# Polls

Two unrelated features are documented here. Pick the one you mean:

- **The weekly music poll** ("cat jam") — posted on a schedule, picks up song links people post in
  reply. This is the one with tables, background jobs, and a diagnostic procedure. See
  [The weekly music poll](#the-weekly-music-poll) below.
- **`/wpoll` ad-hoc polls** — Simple Poll-style polls a person creates with a slash command, with
  vote buttons. See [`/wpoll` — ad-hoc polls](#wpoll--ad-hoc-polls) at the bottom.

If you are here because a deploy went wrong rather than because poll rows look odd, the incident
procedure is in [deploy_recovery.md](deploy_recovery.md) — including why `helm rollback` after the
manman V1 removal makes things worse rather than better, and the two ways to actually recover.

---

# The weekly music poll

Every week the bot posts a "any cat jammers?" message into a configured channel, and people reply
with song links. A background job sweeps those replies up and records one `musicpollresponse` row per
link. This section is written for the operator looking at the tables — including the case that looks
like breakage and is not.

## How it works

Three scheduled tasks in the task pool (`bot/task/musicpoll.py`) do the work:

| Task | Cadence | What it does |
|---|---|---|
| `MusicPollPostPoll` | every 7 days | Posts "any cat jammers?" to each configured channel and inserts a `musicpollinstance` row, then backfills that instance's `next_instance_id`. |
| `MusicPollProcessPoll` | every hour | Finds eligible instances and writes one `musicpollresponse` row per URL found in the messages inside each instance's window. |
| `MusicPollArchiveMessages` | daily | Pulls the channel's Slack history into `slackmessage` (89-day lookback, bounded by Slack's 90-day free-tier limit). |

Tables (schema `fcm`):

| Table | Purpose |
|---|---|
| `musicpoll` | The poll definition: `slack_channel_id`, `start_date`, `name`. Rows come from the bot's `music_poll_infos` config, not from a seeder. |
| `musicpollinstance` | One posted week: `music_poll_id`, `slack_message_id` of the "any cat jammers?" message, `created_at`, and `next_instance_id` pointing at the *following* week. |
| `musicpollresponse` | One row per URL found: `music_poll_instance_id`, `slack_user_id`, `slack_message_id`, `url`. |

The bot reads this list through its `music_poll_infos` config (`bot/app.py`). The Temporal
music-poll worker reads the same musicpoll → slackchannel join bolt-free, through
`get_music_poll_channels` (`db/dal/music_poll_dal.py`).

The pickup window for an instance is the half-open interval
`[instance.created_at, successor.created_at)` over `slackmessage.ts`, in the instance's channel. Two
consequences follow, and they are the whole diagnostic:

```sql
-- db/dal/slack_dal.py: find_poll_instance_messages
slackmessage.ts >= poll_instance.created_at
AND slackmessage.ts <  (SELECT created_at FROM musicpollinstance WHERE id = poll_instance.next_instance_id)
```

```sql
-- db/dal/music_poll_dal.py: get_unprocessed_music_poll_instances
musicpollinstance.next_instance_id IS NOT NULL
```

## How a scheduled run picks its songs

The weekly run itself is a Temporal schedule workflow
(`temporal/music_poll/workflow.py`, `WeeklyMusicPollWorkflow`, fired
Mondays 00:00 UTC on the `fcm-<env>-main` task queue) that only
orchestrates: it fans out over the channels returned by
`get_music_poll_channels`, and for each one calls the selection
activity and publishes through `poll/publish.py`. A run is identified
by its scheduled fire time — or, for a manually started run, its
workflow run id — and its history row is written, keyed by
(run identity, channel), before the Slack post, so a retried or
replayed run never posts a second poll in a channel it already
posted in and never closes the poll it posted. A run that starts
more than 24h after its scheduled fire time is stale: it posts
nothing, closes nothing and records nothing, and the skip is logged
at WARNING. The existing taskpool music-poll tasks above keep running
unchanged.

The poll a scheduled (or manually started) weekly run posts is chosen by one
Temporal activity (`temporal/db/music_poll_activity.py`), which runs the whole
pick — the clock read and the random tie-breaks included — so the workflow that
calls it only orchestrates. The selection itself lives in
`db/dal/music_poll_selection.py`:

1. **Eligible pool** — every `musicpollresponse` recorded from the channel's
   *closed* windows. A window is closed once its successor exists, and window
   order comes from the `next_instance_id` chain, never from timestamps.
   Submissions that share a song identity — the Spotify track ID or YouTube
   video ID when the URL carries one, otherwise the URL with its tracking
   parameters stripped — count as one song, attributed to its earliest
   submission. A song's age, posted month and submitter come from the Slack
   message it was shared in, read as UTC, not from when the pickup recorded
   the row.
2. **Exclusions** — a song is ineligible when its earliest submission sits in
   either of the channel's two most recent closed windows (the grace period),
   or when it appeared as an option in any of the channel's last eight
   run-posted polls, manual runs included. Re-sharing changes nothing: a
   re-shared song keeps its earliest submission's window, date, submitter and
   month.
3. **Submitter variety** — options come from distinct submitters whenever
   enough distinct submitters have eligible songs; a submitter appears twice
   only once distinct submitters run out, and never more than twice. The cap
   wins over the slot split below.
4. **Option count and slots** — the option count is how many songs can be
   picked within the two-per-submitter cap: four when four or more are
   pickable, three when exactly three are. The slots aim for two recent songs
   (2–10 weeks old at run time) and the rest goldies, filling from each other
   best-effort within the cap. Within a slot, the songs featured least often
   across the channel's past run-posted polls go first, ties broken uniformly
   at random — so songs newly past the grace period surface before anything
   already featured.

Fewer than three pickable songs means no poll that week: the previous poll
stays open and the skip is logged at INFO. Each run's picks are recorded in
`scheduledpollrun` / `scheduledpollrunoption` (see the tables above), which is
what the no-repeat rule and the appearance counts read.

**How the posted poll looks.** Each option is the song link followed by
`shared by <display name>, <Mon YYYY>` — the submitter's synced display name
and the month their Slack message was originally posted, in UTC. No submitter
is @mentioned, so posting the poll notifies no one. The poll is single-vote
and not anonymous, with /wpoll's normal vote buttons. It is recorded as
`automated`, so it renders an "automated poll" footer instead of
"Created by @<bot>" and shows no Close button — the only way a scheduled
poll closes is the next run's auto-close, which happens before that run
posts and refreshes the closed poll to its final result. A run that posts
nothing in a channel (dry run, or too few pickable songs) leaves the
previous poll open, and a poll a person created with /wpoll is never
closed by a run.

## Running the weekly poll by hand

The schedule is not the only way to run it. `WeeklyMusicPollWorkflow`
is a normal Temporal workflow, so an operator can start it from the
Temporal UI (or the CLI) and it behaves exactly like a scheduled run:
same pick, same auto-close of the channel's previous scheduled poll,
same post, same `scheduledpollrun` history.

- **Workflow type:** `WeeklyMusicPollWorkflow`
- **Task queue:** `fcm-<env>-main` (the FCM Temporal worker's queue)
- **Input:** optional JSON object

```json
{}
```

A run with no input keys (or `{}`) fans out over every configured
music-poll channel. Two keys narrow it:

- `channel` — a Slack channel id; the run covers only that one
  music-poll channel:

```json
{"channel": "C0123456789"}
```

- `dry_run` — pick and report without touching anything (combine it
  with `channel` to dry-run one channel):

```json
{"channel": "C0123456789", "dry_run": true}
```

A dry run posts nothing, closes nothing and records no history row —
so it also has no effect on the 8-poll no-repeat rule — and the
workflow result lists, per channel, the options it would have picked
(each with song link, submitter and submission date), or the skip
reason (`skipped-few-pickable` when fewer than three songs were
pickable). A non-dry manual run is a real run: it counts toward the
8-poll history even in the same week as a scheduled run, because its
run identity is its workflow execution id, not the scheduled fire
time — so retrying or replaying the same execution never posts a
second poll in a channel it already posted in.

### Triggering the schedule on demand

The worker creates the schedule on startup:
`wf-schedule-fcm-<env>-WeeklyMusicPollWorkflow`, firing every
Monday 00:00 UTC. To fire it without waiting for Monday, open
**Schedules** in the Temporal UI, pick that schedule and press
**Trigger now** (or
`temporal schedule trigger --sid wf-schedule-fcm-<env>-WeeklyMusicPollWorkflow`).
A triggered run is a scheduled run — the schedule starts the
workflow with no input, so the run is identified by its fire time
and the 24h staleness rule below applies to it.

### Verifying a run's outcome

Open the workflow execution in the Temporal UI and read its
result: one entry per channel with a status of

- `posted` — the poll went out. The entry carries the new poll's
  id in `poll_id`, and the channel's previous scheduled poll was
  auto-closed just before the post (the only way a scheduled poll
  closes) — it now shows its final result in the channel.
- `dry-run` — a dry run; the entry's `options` are what it would
  have posted.
- `skipped-few-pickable` — fewer than three pickable songs, so
  nothing was posted, nothing was closed and nothing was recorded;
  the previous poll stays open. The skip is logged at INFO
  ("fewer than 3 pickable songs").
- `already-posted` — a replayed run that already posted in that
  channel; `poll_id` is the poll it posted the first time.
- `post-failed` — the Slack post failed; `error` says why, and the
  recorded run row waits for a retry of the same execution.

A scheduled run that starts more than 24h after its fire time is
stale: it returns an empty result (`[]`) and the skip is logged at
WARNING with both timestamps — it posted nothing, closed nothing
and recorded nothing toward the 8-poll history.

The `scheduledpollrun` table holds the same history — one row per
(run identity, channel) with the run's options and the posted
poll's ids — so the outcome can be confirmed in the database too.

### Running it locally against Tilt

FCM's Tilt setup (`tilt up -f friendly_computing_machine/Tiltfile`)
includes a Temporal dev server: the Web UI at
http://localhost:8233 (namespace `default`), gRPC at
localhost:7233. The local worker's app env is `dev`, so its task
queue is `fcm-dev-main` and its schedule id is
`wf-schedule-fcm-dev-WeeklyMusicPollWorkflow`. A manual dry run
against Tilt is therefore:

1. `tilt up -f friendly_computing_machine/Tiltfile` and wait for
   the `friendly-computing-machine-worker` resource to be ready (it
   creates the schedule on startup).
2. Open http://localhost:8233 and switch to the `default`
   namespace.
3. **Workflows → Start Workflow**: type `WeeklyMusicPollWorkflow`,
   task queue `fcm-dev-main`, input `{"dry_run": true}` (add
   `"channel": "C0123456789"` to dry-run one channel).
4. Open the run and read the result — per-channel `dry-run`
   entries with the would-be options, or `skipped-few-pickable`.
   The channel list is the `musicpoll` table joined to
   `slackchannel`, so a fresh local database with no music-poll
   channels yields an empty result (`[]`) — the fan-out over zero
   channels, not an error.

A non-dry manual run started the same way posts real polls in the
channels configured in the bot's `music_poll_infos`, closes the
previous scheduled poll and records history, exactly like the
scheduled run.

## Diagnosing it: start here

**The pickup is healthy.** The chain is running — the post job posts each week, the archive job
stores the channel, the process job runs hourly. The job is not failing and has not been failing. If
you are reading this because responses look absent, keep reading before you conclude anything is
broken.

### The current week is open, and that is correct

**A poll week legitimately produces no response rows until its successor instance is created.**
Eligibility requires a non-NULL `next_instance_id`, and it cannot be non-NULL until the *next* week's
instance exists — because the window's upper bound **is** the successor's `created_at`. There is no
upper bound until then, so there is nothing to process, so there are no response rows. The most
recent instance's `next_instance_id` is still `NULL`, and that is the correct state, not a stall.

**Therefore the most recent N link messages may be sitting stored and unprocessed at any moment, and
that is correct.** Here `N` means the link messages posted since the latest *any cat jammers?*
message. The archive job stores them in `slackmessage` on its own cadence; nothing turns them into
`musicpollresponse` rows until the week closes. Stored-but-unprocessed link messages in the current
window are the expected steady state, not a fault. Reading them as breakage is the single most common
wrong conclusion here.

### When it *is* stuck

**A genuinely stuck poll is distinguishable because it persists past the successor.** Once the
successor instance exists, `next_instance_id` is populated and the process job has a real window to
sweep. At that point, an instance whose stored messages are not all accounted for by response rows
is the actual fault signal — including a window that already has some responses but gained a later
link. A zero-response closed window with no unaccounted messages is not, by itself, a fault. The
open window is not a fault either.

Check which case you are in:

```sql
-- Still open? (next_instance_id IS NULL) => no responses expected. Nothing is wrong.
SELECT mi.id, mi.created_at, mi.next_instance_id,
       (SELECT count(*) FROM fcm.musicpollresponse r
         WHERE r.music_poll_instance_id = mi.id) AS responses
  FROM fcm.musicpollinstance mi
 WHERE mi.next_instance_id IS NULL
 ORDER BY mi.created_at DESC;

-- Closed but not fully picked up? Only THIS is the fault signal: successor exists, and the
-- messages in the window are not all accounted for by response rows. (Messages without music
-- links produce no response rows, and one message can produce several, so treat a returned
-- row as a candidate to inspect, not proof on its own.)
SELECT mi.id,
       mi.created_at                AS window_starts,
       succ.created_at              AS window_ends,
       count(DISTINCT m.id)         AS messages_in_window,
       count(DISTINCT r.id)         AS responses
  FROM fcm.musicpollinstance mi
  JOIN fcm.musicpollinstance succ ON succ.id = mi.next_instance_id
  LEFT JOIN fcm.slackmessage m
         ON m.slack_channel_id = (SELECT slack_channel_id FROM fcm.musicpoll WHERE id = mi.music_poll_id)
        AND m.ts >= mi.created_at
        AND m.ts <  succ.created_at
  LEFT JOIN fcm.musicpollresponse r
         ON r.music_poll_instance_id = mi.id
 GROUP BY mi.id, mi.created_at, succ.created_at
HAVING count(DISTINCT m.id) > count(DISTINCT r.id)
 ORDER BY mi.created_at DESC;
```

If the first query returns a row and the second does not, you are looking at a healthy open week.

## The timezone hazard — a real latent bug, and a different problem from the above

The window comparison straddles two columns that do not agree about timezones:

- **`slackmessage.ts` holds no timezone.** It is a `timestamp without time zone` (see migration
  `92d6ff362a93`). The value written into it comes from `datetime.datetime.fromtimestamp(float(ts))`
  at `util.py:14` — a **naive** datetime in the *app container's local time*.
- **`musicpollinstance.created_at` is timezone-aware.** It is a `timestamptz`, and the value written
  into it comes from a **naive** `datetime.datetime.now()` at `models/music_poll.py:29`.

Postgres resolves a `timestamp without time zone` against a `timestamptz` using the **session's**
`TimeZone` setting. So the window comparison is correct only for as long as the app container's
timezone equals the database session's. Nothing enforces that, and nothing warns about it.

**Changing the pod's `TZ` — an ordinary, entirely reasonable operator action — silently breaks
pickup.** The naive values shift by the new offset, the window stops matching the messages that are
actually in it, and votes stop being recorded. The archival job is unaffected, so the link messages
still visibly land in `slackmessage`; they just never become `musicpollresponse` rows.

**The symptom to recognise: votes silently not appearing, while link messages are visibly stored.**
Read on its own, that is indistinguishable from a healthy open week. That ambiguity is exactly why the
successor rule above has to be read first — check the `next_instance_id` queries before concluding
anything from absent responses.

**This hazard is not the explanation for the current state.** The open window is the complete
explanation for why the latest week has no response rows, and no evidence ties the timezone
representation to it. Treat the two as independent: diagnose with the successor rule, and treat a
`TZ` change as its own risk to avoid rather than a cause to look for.

To confirm the two sides currently agree:

```sql
SHOW TimeZone;                 -- database session timezone
```

and, in the app pod:

```bash
date                            # container local time
```

If either command has a `TZ` set that the other does not, pickup is already broken or about to be.

**The fix is deliberately not done here.** Making this correct is a data-representation decision —
store one side as UTC-aware, or the other as naive — with a backfill implication for every
`slackmessage.ts` row already written. That is out of scope for this milestone's engineering, and
documenting it does not discharge it. Until it is fixed, the operational rule is: **leave `TZ` unset
on the FCM pods, and keep the database session timezone consistent with the container's.**

---

# `/wpoll` — ad-hoc polls

Simple Poll-style polls created with a slash command. Delivers capability C12 (see [product/02-capability-map.md](../product/02-capability-map.md)).

## Usage

Type `/wpoll` with nothing after it to open the **Create a poll** form: a question, option fields (3 to start, **+ Add another option** up to 10), an **Anonymous votes** checkbox, and a **Votes per person** picker. Mistakes are shown next to the field; if the bot isn't in the channel, the form stays open with an "invite me" error.

For quick polls, the one-line form also works:

```
/wpoll "Question?" "Option 1" "Option 2" [anonymous] [limit N]
```

- The question and each option go in double quotes (curly quotes from Slack clients also work). 2–10 options.
- `anonymous` — show counts only, not who voted.
- `limit N` — each person gets at most `N` active votes. With `limit 1`, clicking another option moves the vote; with `N > 1`, an extra click is rejected with an ephemeral message.
- Clicking an option you already voted for removes that vote.
- **Close poll** (creator only) freezes the results and removes the vote buttons.

Bad input is answered with an ephemeral usage message; nothing is stored.

## How it works

Everything runs in the `bot` deployment over the existing bolt Socket Mode connection — no new service, no HTTP endpoint.

1. A bare `/wpoll` opens the modal (`bot/poll/modal.py`); **+ Add another option** re-renders it with `views.update` (unchanged `block_id`s keep typed values). On submit, the form is validated and the poll is posted *before* the modal is acked, so a posting failure can be shown in the form.
2. `/wpoll <text>` (`bot/handlers/poll.py`) parses the text (`bot/poll/parse.py`), records the command in `slackcommand`, then publishes through `poll/publish.py` — bolt-free, so the Temporal music-poll worker can post polls without the bolt app: insert the poll and options, post the Block Kit message (`bot/poll/render.py`), store the message `ts` on the poll.
3. A vote button click arrives as a `block_actions` event on the socket. `cast_poll_vote` (`db/dal/poll_dal.py`) locks the poll row, applies the toggle/limit rules, and returns a fresh snapshot; the handler re-renders the message with `chat.update`.
4. A per-poll in-process lock keeps vote → render → `chat.update` ordered so a stale render never overwrites a newer one (the bot runs as a single replica).

## Data (schema `fcm`)

| Table | Purpose |
|---|---|
| `poll` | Question, channel, creator, message `ts`, `anonymous`, `automated` (posted by the weekly music-poll schedule rather than a person via `/wpoll`), `vote_limit` (NULL = unlimited), `created_at`, `closed_at` |
| `polloption` | Options in display order (`position`, unique per poll) |
| `pollvote` | Every vote ever cast. Un-voting stamps `removed_at` instead of deleting, so full vote history is kept. Current votes: `removed_at IS NULL`; a partial unique index allows one active vote per person per option |
| `scheduledpollrun` | One weekly music-poll run per channel: `run_identity` (the scheduled fire time, or the Temporal workflow run id for a manual run), `run_at`, `scheduled_fire_time`, `workflow_run_id`, `poll_id`, `slack_message_ts` (written after the Slack post succeeds). Unique on (`run_identity`, `slack_channel_slack_id`) so a retried or replayed run never records a second poll |
| `scheduledpollrunoption` | One option a run posted: `scheduled_poll_run_id`, `poll_option_id` (so per-option vote counts stay queryable after close), `position`, `song_identity` (Spotify track ID / YouTube video ID / stripped URL), `song_link`, `submitter_slack_user_slack_id`, `submission_date` (UTC, when the submitter's message was originally posted) |

Slack users and channels are stored by Slack ID, not as FKs to `slackuser`/`slackchannel`, because those are filled by a periodic sync and may not yet contain a new voter.

## Slack app setup

The Slack app config must include a `/wpoll` slash command and have Interactivity enabled (needed for buttons and the modal) (Socket Mode apps need no request URL). The bot must be a member of the channel to post the poll; otherwise the creator gets an ephemeral "invite me" message.

---

# M11 — Metadata, Research Index, Sunday Curator Round-Up & `/whale-admin music`

M11 expands the music poll with:

- **Normalized track metadata (`fcm.musictrackmetadata`, `music_metadata/fetcher.py`):** cached by canonical `song_identity` across Spotify, YouTube, SoundCloud, Bandcamp, Apple Music, and generic URLs using free, unauthenticated oEmbed endpoints with HTML OpenGraph/`<title>` fallback, timeouts, and backoff/jitter on 429/5xx.
- **Structured topic/theme/context index (`fcm.musictrackresearch`):** stores normalized tags (`topics`, `themes`, `genres`, `connections`), a short `research_blurb`, and the `whagent_session_id` pointer only — raw multi-turn transcripts stay in `whagent_net` (**LB2**).
- **`whagent_net` agents (`whagent_net/config/agents.yaml`):**
  - `music-researcher` (`tools: none`, `web_search: true`, `web_search_max_searches: 3`) — researches a single track without member names or raw chat text and returns index JSON.
  - `music-curator` (`tools: none`) — writes a short whale-themed newspaper blurb for the Sunday round-up using opaque `{{MEMBER_N}}` / `{{TRACK_URL_N}}` placeholders and responds with `<skip-reply>` on silent follow-up turns.
- **Round-up helpers (`music_metadata/curator.py`):** selects up to 5 tracks (≥1 new recommendation, ≥1 recent, ≥1 historical; skips cleanly below 3 tracks), strips leading `@` on substituted display names (no pings), and suppresses `<skip-reply>` thread turns by deleting the `_Thinking..._` placeholder (`delete_slack_message_activity`).
- **Music-channel reaction capture (`bot/handlers/events.py`):** captures reactions in music-poll channels without Shitposter opt-in and never invokes Shitposter suggestion handlers unless the channel is also Shitposter-opted-in (**LB5**).
- **`/whale-admin music` (`bot/handlers/whale_admin.py`):** Block Kit admin/debug menu gated strictly by `FCM_ADMIN_SLACK_USER_IDS` (empty/unset refuses all callers). Register `/whale-admin` in the Slack app manifest (Interactivity already required for `/wpoll`). Its Dry-Run and Post actions dispatch `WeeklyMusicRoundupWorkflow.run` on `fcm-<env>-main`. The Backfill action dispatches `MusicBackfillWorkflow` on the same queue; that workflow runs `backfill_music_research_activity`. The menu is a Block Kit modal with a Backfill Research button (count from its input, default 10); `/whale-admin music backfill <N>` additionally dispatches `MusicBackfillWorkflow` with an explicit limit for the current channel.
- **Sunday curator schedule (`temporal/music_roundup/`):** `WeeklyMusicRoundupWorkflow` runs on `0 18 * * SUN` (UTC) and is registered in `temporal/worker.py`. For each channel, `build_and_post_roundup_activity` selects up to 5 tracks (skipping cleanly below 3), calls `music-curator` with opaque `{{MEMBER_N}}` / `{{TRACK_URL_N}}` placeholders (posting nothing if `whagent` fails), posts via `slack_send_message`, records `ScheduledPollRun` / `ScheduledPollRunOption` (LB8 shared history), and links a `SlackThreadSession` for follow-up thread replies.
- **Cut-over from the legacy vote schedule:** call `cutover_legacy_vote_schedule(temporal_client, schedule_id)` (e.g. `wf-schedule-fcm-<env>-WeeklyMusicPollWorkflow`) to delete only the legacy weekly vote schedule without touching any user-created `/wpoll` polls.
- **Backfilling metadata + research for old submissions:** `fcm tools music backfill [--channel C…] [--limit N] [--force] [--no-process-messages]` walks every response in closed poll windows (`music_metadata/backfill.py`), runs the same metadata fetch and `music-researcher` session as new-link ingestion, and is idempotent. It exists because `MusicPollProcessPoll` only researches response rows it newly inserts, so responses recorded before M11 otherwise have neither metadata nor research rows.


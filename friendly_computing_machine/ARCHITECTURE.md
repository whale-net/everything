# Friendly Computing Machine — Architecture

> System design for the Slack bot, its Temporal workflows, and the OIDC identity-link web app.
> Read this before adding new commands, workflows, or integrations.

## Overview

Friendly Computing Machine is a Slack bot (Socket Mode) that turns `@mention`s into whagent-net AI
sessions and runs ad-hoc polls. Slack-facing commands are quick; anything long-running is handed to a
Temporal workflow so it survives restarts and can be queried later.

The bot also exposes one small inbound HTTP surface — the **identity-link web app** — used only to bind
a Slack user to their Keycloak identity so whagent-net's `on_behalf_of` delegation can act as them.
An `@mention` in an agent-linked channel is gated on that binding: a user with no stored mapping is
prompted with a one-time link (see below) instead of being given a session.

## Components

| Component | Entry point | Role |
|---|---|---|
| Bot (Socket Mode) | `bot run-slack-socket-app` | Slack event handling over Socket Mode (`SLACK_APP_TOKEN`) with per-workspace Bolt `authorize` backed by Postgres; queues work, posts replies. |
| Task pool | `bot run-taskpool` | Background execution for bot tasks. |
| Workflow worker | `workflow run` | Temporal worker that runs the long-running workflows and calls whagent-net. |
| Identity-link & OAuth web | `web run` | FastAPI app that performs browser OIDC login (Slack→Keycloak mapping) and Slack OAuth install routes (`GET /slack/install`, `GET /slack/oauth_redirect`). |
| Migration job | `migration run` | Applies Alembic migrations. |
| Queue MCP tool server | `queue-mcp` (Go, `friendly_computing_machine/mcp`) | Serves queue tools (`list_queues`, `join_queue`, `decline_queue`) to whagent-net over MCP. Verifies the whagent-net token and reads and answers queues only through the web app's queue API, for the verified person. No database or Slack access. |

The workflow worker also hosts the Shitposter brain job runner
(`ShitposterBrainJobWorkflow`): one job per persona at a time, enforced by a
`running` row per persona, with skipped runs recorded. See
[docs/shitposter_brain_jobs.md](docs/shitposter_brain_jobs.md).

### `/wai` context path

`/wai` grounds its answer in the channel's recent `/wai` exchanges, not in Slack channel
messages. The context is `get_genai_texts_by_slack_channel` (`db/dal/genai_dal.py:43`,
`limit=10`, `created_at DESC`) over `fcm.genaitext` rows — prior `/wai` prompts and answers,
not `fcm.slackmessage`. The lookup is unpartitioned by user and has no turn boundary.

### Identity-link web app (`web`)

`friendly_computing_machine/src/friendly_computing_machine/web/` is a small FastAPI app. It performs a
standard OIDC authorization-code login against the Keycloak realm whagent-net uses, via Authlib's
`authlib.integrations.starlette_client.OAuth`. It serves only static redirect/result pages — no HTMX,
no rich UI.

Two tables back the flow (see `db/dal/identity_dal.py`):

- **`slacklinktoken`** — a one-time, short-lived (10 min) link token minted for a Slack user. It carries
  a link attempt across the Keycloak redirect so the callback can identify *which* Slack identity to
  bind without trusting anything from the browser.
- **`slackkeycloakidentity`** — the durable one-row-per-Slack-user mapping from
  `(slack_team_id, slack_user_id)` to `(keycloak_iss, keycloak_sub)`.

#### Link flow

1. `GET /link/{token}` — validates the token with `peek_link_token`. An unknown, expired, or already
   consumed token renders a static error page (no redirect). A valid token is stashed in the Starlette
   session (alongside Authlib's own OIDC `state`/`nonce`) and the browser is redirected to Keycloak's
   authorize endpoint.
2. `GET /link/callback` — completes the code exchange with `authorize_access_token`. Authlib verifies
   the ID token (no custom verification). The verified `iss`/`sub` claims are read and
   `complete_link(token, iss, sub)` is called, which consumes the token and upserts the mapping in a
   single transaction. The session is cleared afterwards.

Guarantees:
- The DB row is the sole authority for the Slack binding — the session only carries a reference to it.
- On any failure or abandonment mid-flow, nothing is written: consumption and the mapping write happen
  in one transaction, so a failed or replayed link leaves the DB unchanged.
- No access, refresh, or ID token is ever persisted or logged; only the `(iss, sub)` pair is stored.
- A successful link logs at INFO with the Slack team/user ids and `iss`/`sub` (never tokens).

#### Link gating (bot)

`bot/handlers/whagent.py`'s `handle_whagent_app_mention` is **block-until-linked**. After the channel's
agent link resolves and *before* any workflow is started, it looks up `get_keycloak_identity(team_id,
user_id)`. If the mentioning user has no stored mapping it:

1. mints a one-time token with `mint_link_token(team_id, user_id)`,
2. posts a Slack `chat_postEphemeral` (visible only to that user) containing a clickable
   `${FCM_WEB_PUBLIC_URL}/link/<token>` link, and
3. returns without starting anything.

Because the check runs before `start_workflow` (and before any `slackthreadsession` row is written), a
blocked mention never leaves an orphaned `ACTIVE` thread-session row. The prompt is self-contained — no
slash command or out-of-band instruction. A prompt issuance logs at INFO with the Slack team/user ids
(never the token). If `FCM_WEB_PUBLIC_URL` is unset the mention is still blocked and an ERROR is logged.
Multi-participant attribution inside an already-linked thread is out of scope.

## Multi-workspace Slack transport & auth

One FCM deployment can be installed into multiple Slack workspaces using a single distributable Slack app.

- **Transport (Socket Mode default):** `bot run-slack-socket-app` keeps `SocketModeHandler` (`SLACK_APP_TOKEN`) as the shipping multi-workspace transport in M12. `web` does **not** expose HTTP Events API receiver routes (`POST /slack/events`).
- **HTTP Events receiver interface boundary:** `bot/app.py`'s `get_slack_app()` configures the Bolt `App` with `authorize=authorize_workspace` instead of a static single-workspace `WebClient`. Event and command handlers receive their workspace-scoped `client` from Bolt (or call `get_slack_web_client(team_id)`), keeping all handlers, DAL queries, and background workers transport-agnostic. Adding an HTTP Events receiver later only requires mounting a Bolt HTTP adapter (e.g., `SlackRequestHandler(get_slack_app())`) with signing-secret verification in front of `get_slack_app()` — no changes to handlers or the installation store are required.
- **Authorization & fallback:** `authorize_workspace` and `get_slack_web_client(team_id)` read `slackinstallation` rows encrypted with `FCM_SLACK_TOKEN_ENCRYPTION_KEY`:
  - Active row (`active=True`): decrypts `bot_token_enc` in memory.
  - Inactive row (`active=False`): rejects authorization / returns `None` without env fallback.
  - Missing row: falls back to `SLACK_BOT_TOKEN` (legacy single-workspace NFR1 compatibility) with a `WARNING` log.
- **Uninstall & revocation:** `bot/handlers/events.py` subscribes to `app_uninstalled` and `tokens_revoked`. Both deactivate the workspace's `slackinstallation` row (`active=False`) and call `evict_slack_web_client(team_id)` so background jobs stop calling revoked tokens immediately. `tokens_revoked` ignores user-only (`oauth`) revocations when no bot token is listed.

## Ping queue message edits

Every edit of a ping queue's Slack message goes through `ping/queue_message_edits.py`
(`redraw_queue_message`). Queue button handlers in the bot, the Temporal worker and the queue
API's agent answer routes all call it; nothing else calls `chat.update` for a queue. The
`ping_queue_message_edit` table gives ordering
across processes: at most one edit runs per queue at a time, and the edit draws the record read
after claiming the slot. A refused edit is retried at least once a minute (never before a Slack
`Retry-After`, kept per workspace in `slack_edit_wait`); an unknown edit is corrected 2 minutes after
it was sent. Every record change bumps `ping_queue.redraw_version` and `redraw_requested_at` in the
same transaction (`db/dal/ping_queue_dal.py`), so a queue closed by any path gets a final redraw
within 2 minutes even if the closing process stops; a closed queue gives up after an hour.

The 60-second `ping-queue-tick` Temporal schedule (`temporal/ping_queue/`) closes expired queues and
refreshes open queues' minutes-left countdown. A separate 20-second `queue-redraw` schedule runs
`run_due_queue_redraws_activity`, redrawing due queues concurrently (bounded by the workflow's 45s
timeout) so one slow queue does not delay the rest and an unknown edit's one-minute window is not
missed. Queues closed before the release (`redraw_requested_at IS NULL`) and never-posted queues
are skipped by automatic redraws; pressing a button on an older queue still updates it.

An agent's join and decline reach the queue API at `POST /internal/queue/v1/queues/join` and
`/decline` behind the service credential and the verified acting person. `queue_answer_dal`
records a successful answer with its idempotency key in `queue_tool_call` and bumps
`redraw_version` in the same transaction; a refusal stores no key and leaves the record as it
was. After a recorded answer the route posts the usual "queue is full" thread reply once when
the join took the last place (`ping/queue_full_reply.py`, shared with the button handlers) and
waits briefly on `redraw_queue_message`, so the message matches what the matching button press
would show. If Slack does not finish in time the answer stays recorded and the tool reports
success saying the message will catch up. A call that finds a queue past its close time closes
it as expired and redraws it, like a button press.

## Shitposter persona memory

The shitposter's learned memory is FCM data keyed by persona id (`models/shitposter_memory.py`,
`db/dal/shitposter_memory_dal.py`). Every write closes/opens SCD2 rows and appends a change-log row
in one transaction, and every write must name a cause.

| Table | Versioning | Role |
|---|---|---|
| `shitposterpersonaattribute` | SCD2 (`valid_from` / `valid_to`, NULL = current) | Persona attributes with status `active` / `retired` / `merged` and a `retired_by_operator` flag. |
| `shitposterloreentry` | SCD2 (`valid_from` / `valid_to`, NULL = current) | Running jokes and lore (`hit` / `consolidated`), with source post id, lifetime popularity, and a `retired_by_operator` flag. |
| `shitpostermemorychange` | Append-only, not SCD2 | Log of every attribute and lore operation (add, reinforce, retire, merge, fold, promote) with before/after text and `cause_kind` (`post_engagement`, `suggestion`, `operator`, `fold`). A check constraint requires at least one cause reference. |

## Integrations

- **whagent-net** — `@mention`-triggered AI sessions. The bot queues a turn, the workflow worker calls
  whagent-net's `api` over gRPC with a service-account Keycloak token, and the reply is posted back to
  the Slack thread. See [docs/whagent_integration.md](docs/whagent_integration.md).
- **Shitposter** — fixed-persona posts in admin-opted-in channels, gated by the workspace kill
  switch and per-channel opt-in (both uncached SCD2 reads): a per-channel Temporal schedule
  (4–12h), `/shitpost` summons, and thread riffs, generated via whagent-net with guardrails
  re-checked before posting. Control plane, capture (live + daily backfill), commands, and the
  out-of-band kill path are in [docs/shitposter.md](docs/shitposter.md).
- **ManMan** — none. The manman V1 integration (server-control actions, the server-select
  shortcut, the `/test` debug command, the `subscribe` release app, and the RabbitMQ `subscribe`
  relay) was removed; see [docs/deploy_recovery.md](docs/deploy_recovery.md) for what the removal
  did to the database. The shared RabbitMQ connection library and variables, and the Slack special
  channel route tables behind the replacement path, stay — see
  [Slack special channel route tables](#slack-special-channel-route-tables).
- **Keycloak** — whagent-net service accounts (`WHAGENT_*`) and the web app's confidential browser-login
  client (`FCM_OIDC_*`) both authenticate against the same realm. See [ENV.md](ENV.md).
- **ArgoCD** — deploy notifications. See [docs/argocd-integration.md](docs/argocd-integration.md).

## Slack special channel route tables

`slackspecialchanneltype` and `slackchannel` rows in `slackspecialchannel` are a
generic two-level route table — "channels of type T" — that FCM will use to route
Slack messages by channel. Nothing populates them from this repository and
nothing reads them yet; they are retained deliberately while that work is
scoped, and the models, the migrations, and the two lookups
(`get_slack_special_channel_type_from_name`, `get_slack_special_channels_from_type`)
are kept alive in `db/dal/slack_dal.py` for it.

**A lookup that returns nothing is a legitimate state, not a defect.** Retaining
the tables does not mean they are populated: the one channel type that ever
existed was inserted out of band, by hand, as an operator-managed production
artifact, and there is no seeder here to re-create it. `SlackSpecialChannelTypeEnum`
is deliberately an empty enum — its vocabulary is the routing work's to choose,
and an empty enum is not a bug. Do not add a data migration to populate it.

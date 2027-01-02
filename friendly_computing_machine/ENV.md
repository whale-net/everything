# Friendly Computing Machine — Environment Variables

> Every environment variable the FCM code reads, with its purpose, whether it is
> required, and which app reads it. Read this when configuring, deploying, or
> debugging. This file is intended to be sufficient on its own — you should not
> need to read the source to find a variable.

See [docs/slack_tokens.md](docs/slack_tokens.md) for Slack token setup details.

## Release apps

| App | Chart app name | Command |
|---|---|---|
| Slack bot | `bot` | `fcm bot --log-otlp run-slack-socket-app --skip-migration-check` |
| Task pool | `taskpool` | `fcm bot --log-otlp run-taskpool --skip-migration-check` |
| Temporal worker | `worker` | `fcm workflow --log-otlp run --skip-migration-check` |
| Identity-link web | `web` | `fcm web --log-otlp run --skip-migration-check` |
| Migration job | `migration` | `fcm migration --log-otlp run` (a Helm `pre-install,pre-upgrade` hook) |

`fcm` is the single multi-command binary; the release app name and the CLI
sub-command are different things. `bot`, `taskpool`, `worker`, and `web` are
long-running; `migration` is a Job that exits when the migrations are done.

## Core variables

Read by every app. These are the ones to set first.

| Variable | Required | Read by | Purpose |
|---|---|---|---|
| `POSTGRES_URL` | yes | all apps | SQLAlchemy/psycopg2 database URL, e.g. `postgresql+psycopg2://user:pass@host:5432/fcm`. FCM's tables live in the `fcm` schema; Alembic's version table lives in `public`. |
| `SLACK_BOT_TOKEN` | legacy fallback (NFR1) | `bot`, `taskpool`, `worker` | Single-workspace Slack bot OAuth token (`xoxb-…`). Used as a fallback (with a `WARNING` log) only when no `slackinstallation` row exists for a `team_id`; never overrides an inactive (`active=False`) installation row. |
| `SLACK_APP_TOKEN` | yes for Socket Mode | `bot` | Slack app-level token (`xapp-…`), used to open the Socket Mode connection. Socket Mode is the shipping multi-workspace transport in M12 (no HTTP Events receiver routes exist in `web`). The task pool and worker post over the Web API and do not need it. |
| `TEMPORAL_HOST` | yes (not `web`, not `migration`) | `bot`, `taskpool`, `worker` | Temporal frontend address, `host:port`, e.g. `localhost:7233`. |
| `GOOGLE_API_KEY` | yes (not `web`, not `migration`) | `bot`, `taskpool`, `worker` | Google AI Studio key backing the `/wai` and `@mention` answer generation. |
| `APP_ENV` | optional | all apps | Deployment environment name; defaults to `dev`. Part of the Temporal namespace/queue naming, so a mismatch between apps puts them on different queues. Set it to the same value everywhere. |

`GEMINI_MODEL` (read by `gemini/client.py`, default `gemini-2.5-flash`) overrides
the model used for answer generation. Set it only if you are deliberately
pinning a different model.

## Queue MCP tool server (`mcp`, Go)

The Go tool server at `friendly_computing_machine/mcp`, released as `mcp`
(internal-api, port 8000). The chart names its Service `<app>-<env>-service`, so
in dev it is `friendly-computing-machine-mcp-dev-service`; `FCM_MCP_AUDIENCE`
must be that Service's address, trailing slash included (dev:
`http://friendly-computing-machine-mcp-dev-service.<namespace>.svc.cluster.local:8000/`).
It verifies whagent-net tokens and reads queue data, and records join and decline answers, only
through FCM's Python queue API (`FCM_QUEUE_API_URL`), for the verified person. It has no database or
Slack access. It refuses to start and names any missing required setting.

| Variable | Required | Purpose | Must match |
|---|---|---|---|
| `FCM_MCP_AUDIENCE` | yes | This server's address: `http://friendly-computing-machine-mcp-<env>-service.<namespace>.svc.cluster.local:8000/`, exactly as callers use it (trailing slash included). Tokens must carry it as `aud`. | The agent definition's `server_url` in whagent-net, character for character. |
| `FCM_MCP_WHAGENT_JWKS_URL` | yes | whagent-net api's `/.well-known/jwks.json`. Keys are cached and refetched once on an unknown `kid`. | whagent-net api's JWKS address. |
| `FCM_MCP_WHAGENT_ISSUER` | yes | The `iss` every whagent-net token carries. Default in local dev: `whagent-net`. | whagent-net's `WHAGENT_ISSUER`. |
| `FCM_MCP_LINK_HELP` | yes | One sentence telling a person how to link their Slack account in this workspace, shown in refusals. Also read by `web` for the queue API's `not_linked` answer. | The FCM web app's link flow. |
| `FCM_QUEUE_API_URL` | yes | In-cluster base URL of FCM's queue API (the web app, no path). | The web app's Service. |
| `FCM_QUEUE_API_TOKEN` | yes | Service credential sent as `Authorization: Bearer` to the queue API. | The same value as `FCM_QUEUE_API_TOKEN` on the FCM web app. |
| `FCM_MCP_PORT` | no | Listen port. Default `8000`. | The `mcp` release `port` and the Service port. |

Behavior that depends on these:

- Every request except `GET /health` needs a valid token. A refused request gets
  HTTP 401 with the body `unauthenticated` and one warning naming the reason.
  Tokens must verify against whagent-net's JWKS keys and carry the configured
  `iss`, `FCM_MCP_AUDIENCE` as `aud`, and an unexpired `exp`.
- The acting person is `(sub_iss, sub)` from the token. `act` is logged, never
  used as the person.
- The queue API call sends the credential and the person as headers:
  `X-Acting-Sub-Iss`, `X-Acting-Sub`, plus `X-Acting-Agent-Id` and
  `X-Whagent-Session-Id` for logs only. Person values never go in a URL or body.
- Slack: the app needs the `channels:read` and `groups:read` scopes. If those
  permissions change, reinstall the Slack app before the tools work.

## whagent-net integration

See [docs/whagent_integration.md](docs/whagent_integration.md) for the feature these configure.

| Variable | Required | Purpose |
|---|---|---|
| `WHAGENT_API_URL` | yes | whagent-net `api`'s gRPC address (`host:port`), e.g. `localhost:50054`. |
| `WHAGENT_UI_PUBLIC_URL` | yes | whagent-net `ui`'s externally-reachable base URL — used to build the `{url}/sessions/{id}` link posted in the first thread reply, and the small "view prompt" link under each Shitposter post (omitted when unset). |
| `WHAGENT_KEYCLOAK_TOKEN_URL` | yes | Keycloak token endpoint fcm's service account uses to obtain a `client_credentials` grant. |
| `WHAGENT_CLIENT_ID` | yes | fcm's whagent-net service-account Keycloak client id. |
| `WHAGENT_CLIENT_SECRET` | yes | fcm's whagent-net service-account Keycloak client secret. |

Under `tilt up`, `WHAGENT_API_URL` defaults to the in-cluster whagent-net api
(`whagent-net-api.whagent-net-local-dev.svc.cluster.local:50051`) and
`WHAGENT_UI_PUBLIC_URL` to `http://localhost:8081`; the Keycloak URL and the
client id/secret have no default and must be set in `.env`.

These are required on both `bot run-slack-socket-app` and `bot run-taskpool`
(the shared `fcm bot` callback reads them before either sub-command runs) and on
`workflow run`. They are **not** required by `web` or `migration`.

whagent-net's own `api` server has two settings that decide whether the
delegated path is reachable at all — `GRPC_AUTH_MODE` and
`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` — which fcm does not read and which
are documented in [whagent_net/ENV.md](../whagent_net/ENV.md), not here. The
allowlist ships empty in code, which fails closed; local Tilt defaults it to
LeafLab's `leaflab-ui-local` entry instead. FCM's `WHAGENT_CLIENT_ID` entry is
approved as standing in production only once the supervised production run has
passed; until then (and after a run that fails or cannot be judged) it is not
standing. Being listed lets FCM start and continue sessions as any named
person — whagent-net checks only that the caller is listed and that an issuer,
id and kind are present, not the Slack link — for @mentions, follow-up turns and
Shitposter summons and riffs. Without it those wait silently or fail, while
scheduled posts and music research run as FCM itself and keep working. See
[docs/oidc_link_e2e_verification.md](docs/oidc_link_e2e_verification.md).

## OIDC identity link web app (`web run`)

The `web` app performs the browser OIDC login that links a Slack user to their
Keycloak identity. It runs against the same Keycloak realm as whagent-net's
`api`/`ui`.

| Variable | Required | Purpose |
|---|---|---|
| `FCM_WEB_PUBLIC_URL` | yes | Externally-reachable base URL of this app (e.g. `https://fcm-web.example.com`). Used to build the OIDC callback URL `${FCM_WEB_PUBLIC_URL}/link/callback`, and — on the `bot` app — the one-time `${FCM_WEB_PUBLIC_URL}/link/<token>` link posted as an ephemeral prompt when an unlinked user `@mention`s an agent-linked channel. Required on both `web run` and `bot run-slack-socket-app`. |
| `FCM_OIDC_ISSUER_URL` | yes | Keycloak realm issuer URL (e.g. `https://keycloak.example.com/realms/whagent`). Authlib fetches `<issuer>/.well-known/openid-configuration`. |
| `FCM_OIDC_CLIENT_ID` | yes | Keycloak client id for the **confidential browser-login** client (distinct from the `WHAGENT_CLIENT_ID` service account). |
| `FCM_OIDC_CLIENT_SECRET` | yes | Keycloak client secret for the confidential browser-login client. |
| `FCM_WEB_SESSION_SECRET` | yes | Signing key for the Starlette session cookie that carries Authlib's OIDC `state`/`nonce` and the one-time link token across the redirect. |
| `FCM_SHITPOSTER_AGENT_ID` | for Shitposter | whagent-net agent id the Shitposter workflow starts sessions on. Defined in `whagent_net/config/agents.yaml` as `shitposter-writer` with `tools: none`; it holds only the generic writer base prompt (voice, length, hard limits), and the persona text comes from FCM's persona record and is sent as the session's first turn. Read by the Temporal worker when generating. |
| `FCM_SHITPOSTER_DENYLIST` | no | Comma-separated extra terms the Shitposter content filter rejects (whole-word, case-insensitive), on top of the built-in list. Read by the Temporal worker per check. |
| `FCM_SHITPOSTER_MEMBER_ALIASES` | no | Comma-separated nicknames/aliases of current or former channel members. Generated lore and reflector attributes naming any of them (whole-word, case-insensitive) are rejected as `targets_member`, on top of each member's stored display name, real name and their name tokens. Read by the reflector and idea-generator per run. |
| `FCM_SHITPOSTER_GAP_MIN_SECONDS` / `FCM_SHITPOSTER_GAP_MAX_SECONDS` | no | Test/local override of the scheduled-shitpost gap bounds (default 4h-12h). Both must be set to take effect. Read when a channel schedule workflow is started. |
| `FCM_SHITPOSTER_NEGATIVE_EMOJI` | no | Comma-separated Slack reaction names (colons and case ignored, e.g. `thumbsdown,-1`) that count as negative engagement on a bot post. Empty means none count. Read by the engagement harvester when it finalizes a post. |
| `FCM_SHITPOSTER_LORE_TOP_SHARE` | no | Fraction (0, 1] of a persona's finalized posts from the lore window that count as popular enough to become lore. Default `0.10` (top 10%). Read by the harvest run's lore-promotion step. |
| `FCM_SHITPOSTER_LORE_WINDOW_DAYS` | no | Days of finalized bot posts ranked for lore promotion. Default `30`. Lore already promoted is not removed when a post leaves the window. Read by the harvest run's lore-promotion step. |

Scheduled shitposts run as the FCM service subject with no `on_behalf_of`; whagent-net's on-behalf-of allowlist only gates requests that carry `on_behalf_of`, so scheduled posts keep working without FCM's allowlist entry and FCM's human-work delegation is unchanged.
| `FCM_ADMIN_SLACK_USER_IDS` | no | Comma-separated Slack user ids allowed to run `/shitpost admin ...` (opt-in/out, silence/resume). Whitespace is trimmed; empty or unset means no admins, so every admin action is refused. Read at startup on the `bot` app. |
| `FCM_SHITPOSTER_SUGGESTION_DAILY_LIMIT` | no | Persona suggestions one member may submit per trailing 24 hours (default `3`). Must be a positive integer; otherwise the default is used with a warning. Read per submission. |
| `FCM_SHITPOSTER_SUGGESTION_EXPIRY_DAYS` | no | Days a pending `/shitpost suggest` message waits for backing before it expires (default `7`). Must be a positive integer; otherwise the default is used with a warning. Read per submission. |
| `FCM_SHITPOSTER_SUGGESTION_BACKER_THRESHOLD` | no | Distinct human Slack users backing a pending suggestion (the submitter counts once; bots and removed reactions do not) needed to promote it to the next persona update (default `3`). Must be a positive integer; otherwise the default is used with a warning. Read per reaction. |
| `FCM_SHITPOSTER_REFLECTOR_AGENT_ID` | no | Optional override of the whagent-net agent definition the reflect brain job starts its session on. Unset or blank uses the definition named `shitposter-reflector` in `whagent_net/config/agents.yaml` (`tools: none`, base prompt only). Read per reflect run that has new input. |
| `FCM_SHITPOSTER_REFLECTOR_INPUT_CAP` | no | Most unconsumed engagement and promoted-suggestion inputs one reflect run reads, newest first; excess carries to the next run (default `200`). Must be a positive integer; otherwise the default is used with a warning. Read per reflect run. |
| `FCM_SHITPOSTER_ATTRIBUTE_CAP` | no | Maximum active persona attributes after a reflect run (default `20`). An update over the cap applies only with retirements or merges that keep it within the cap; otherwise the excess additions are rejected. Read per reflect run. |
| `FCM_SHITPOSTER_THEME_GENERATOR_AGENT_ID` | no | Optional override of the whagent-net agent definition the idea-generator brain job uses for theme lore. Unset or blank uses `shitposter-theme-generator` in `whagent_net/config/agents.yaml`. Read per idea-generator run. |
| `FCM_SHITPOSTER_NOVEL_GENERATOR_AGENT_ID` | no | Optional override of the whagent-net agent definition the idea-generator brain job uses for novel lore. Unset or blank uses `shitposter-novel-generator` in `whagent_net/config/agents.yaml`. Read per idea-generator run. |
| `FCM_SHITPOSTER_IDEA_GENERATOR_RUN_CAP` | no | Most new theme plus novel lore entries one idea-generator run writes (default `2`). Must be a positive integer; otherwise the default is used with a warning. Read per idea-generator run. |
| `FCM_SHITPOSTER_IDEA_GENERATOR_CADENCE_HOURS` | no | Hours between scheduled idea-generator runs (default `24`, daily). `off` removes the persona's schedule at the next worker start; on-demand runs still work. Any other non-positive-integer value uses the default with a warning. |
| `FCM_SHITPOSTER_THEME_TARGET_WEIGHT` | no | Starting target share of theme lore among active lore (default `0.15`). Seeds the persona's stored theme weight on first read; after that the stored weight governs and this is not re-read. The idea-generator emits theme entries only while their share is below the stored weight. A value outside the theme bounds, or a theme+novel sum above the ceiling, falls back to the defaults with a warning. |
| `FCM_SHITPOSTER_NOVEL_TARGET_WEIGHT` | no | Starting target share of novel lore (default `0.10`). Seeded and validated like `FCM_SHITPOSTER_THEME_TARGET_WEIGHT`. |
| `FCM_SHITPOSTER_THEME_WEIGHT_MIN` / `FCM_SHITPOSTER_THEME_WEIGHT_MAX` | no | Bounds of the theme target weight (defaults `0.05` / `0.30`). Fractions in (0, 1]; if min > max, or the two mins sum above the ceiling, all bounds and the ceiling use their defaults with a warning. |
| `FCM_SHITPOSTER_NOVEL_WEIGHT_MIN` / `FCM_SHITPOSTER_NOVEL_WEIGHT_MAX` | no | Bounds of the novel target weight (defaults `0.05` / `0.30`), validated like the theme bounds. |
| `FCM_SHITPOSTER_SOURCE_WEIGHT_CEILING` | no | Most the theme and novel target weights may sum to (default `0.40`). Shown with the bounds in `/shitpost admin lore`. |
| `FCM_SHITPOSTER_NOVEL_GATE_RECENT_DAYS` | no | Recent window, in days, of the novel gate: the mean popularity of posts whose engagement finalized in it is compared with the baseline window's (default `7`). Must be a positive integer; otherwise the default is used with a warning. Read per idea-generator run. |
| `FCM_SHITPOSTER_NOVEL_GATE_BASELINE_DAYS` | no | Baseline window, in days, of the novel gate (default `30`). Must be a positive integer; otherwise the default is used with a warning. Read per idea-generator run. |
| `FCM_SHITPOSTER_NOVEL_GATE_FRACTION` | no | The novel gate opens only when the recent-window mean popularity is below this fraction (0, 1] of the baseline-window mean (default `0.8`). Either window without finalized engagement keeps the gate closed. Invalid values use the default with a warning. Read per idea-generator run. |
| `FCM_SHITPOSTER_WEIGHT_STEP` | no | How far one idea-generator run moves the theme or novel target weight, as a fraction (0, 1] (default `0.01`, one percentage point). Invalid values use the default with a warning. |
| `FCM_SHITPOSTER_WEIGHT_WINDOW_DAYS` | no | Trailing window, in days, over which posts with and without a source's lore are compared to adapt its weight (default `30`). Only days with both kinds of post count. Must be a positive integer; otherwise the default is used with a warning. |
| `FCM_SHITPOSTER_WEIGHT_MIN_POSTS` | no | Posts each group (with / without the source's lore) needs before that source's weight moves (default `10`); below it the weight is unchanged. Must be a positive integer; otherwise the default is used with a warning. |
| `FCM_WEB_PORT` | no | Port the app listens on (default `8000`). |

### Slack multi-workspace OAuth install (`web run`)

Optional on `web run` when serving `GET /slack/install` and
`GET /slack/oauth_redirect`. Tokens are encrypted at rest with Fernet before
being written to Postgres and are never logged.

| Variable | Required | Read by | Purpose |
|---|---|---|---|
| `SLACK_CLIENT_ID` | for Slack OAuth | `web` | Slack app OAuth client ID used on `/slack/install` and `/slack/oauth_redirect`. |
| `SLACK_CLIENT_SECRET` | for Slack OAuth | `web` | Slack app OAuth client secret used when exchanging `code` via `oauth.v2.access`. Never logged. |
| `SLACK_OAUTH_SCOPES` | for Slack OAuth | `web` | Comma-separated bot OAuth scopes requested during `/slack/install` (e.g. `chat:write,commands`). |
| `SLACK_OAUTH_REDIRECT_URI` | no | `web` | Explicit redirect URI registered in the Slack app config. Defaults to `${FCM_WEB_PUBLIC_URL}/slack/oauth_redirect` when unset. |
| `FCM_SLACK_TOKEN_ENCRYPTION_KEY` | for Slack OAuth / multi-workspace | `web`, `bot`, `taskpool`, `worker` | Base64-encoded Fernet key used to encrypt bot tokens on OAuth install (`web`) and decrypt them when resolving per-workspace clients/authorization (`bot`, `taskpool`, `worker`). Never logged. |

Required Keycloak client config (provisioned through normal release/human steps, not by this repo):
- Type: **Confidential**, standard flow enabled.
- Valid redirect URI: exactly `${FCM_WEB_PUBLIC_URL}/link/callback`.

All of these are required on `web run`. The browser-facing client id/secret are
intentionally separate from the `WHAGENT_*` service-account credentials.

If `FCM_WEB_PUBLIC_URL` is unset on the `bot` app, an `@mention` from an
unlinked user is still blocked and an ERROR is logged — the link is simply
never posted.

## Queue API for the Go tool server (`web run`)

The tool server reads queue data, and records join and decline answers, only through this API, under `/internal/queue/v1/`. Keep `/internal/` off the public ingress.

| Variable | Required | Read by | Purpose |
|---|---|---|---|
| `FCM_QUEUE_API_ENABLED` | no (default off) | `web` | Set to `true` to mount the queue API. |
| `FCM_QUEUE_API_TOKEN` | yes when `FCM_QUEUE_API_ENABLED` is true | `web` | Service credential the tool server presents as `Authorization: Bearer <token>`. Must equal the tool server's `FCM_QUEUE_API_TOKEN`. Empty or missing: `web run` refuses to start and names it. |

Every call must carry the acting person in the `X-Acting-Sub-Iss` and `X-Acting-Sub` headers, taken from the verified whagent-net token. `X-Acting-Agent-Id` and `X-Whagent-Session-Id` are optional and used for logs only. Person values are never read from a body or query string, and the join and decline routes refuse a body with any field other than `queue`, `idempotency_key`, `arrival_minutes` and `note` (decline takes no arrival or note).

## RabbitMQ connection

These are the generic `RABBITMQ_*` variables defined by the shared
`libs/python/cli/providers/rabbitmq` provider, which every Python service in
this repo uses. **FCM's own CLIs do not read them today** — the only consumer
that did was the manman V1 subscribe service, which M1 removed. They are
documented here because they remain part of the shared provider surface, are
still read by other domains against the same broker, and a future FCM consumer
would pick them up with no code change to this document.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `RABBITMQ_HOST` | yes | `localhost` | Broker hostname. |
| `RABBITMQ_PORT` | yes | `5672` | Broker port (`5671` for TLS). |
| `RABBITMQ_USER` | no | `guest` | Broker username. |
| `RABBITMQ_PASSWORD` | no | `guest` | Broker password. |
| `RABBITMQ_VHOST` | no | `/` | Virtual host. |
| `RABBITMQ_ENABLE_SSL` | no | `false` | Connect over TLS. |
| `RABBITMQ_SSL_HOSTNAME` | no | unset | SNI/verification hostname used when SSL is enabled. Leave unset only for a trusted-network plaintext broker. |

The `external_service_events` exchange name is likewise shared across domains.
FCM does not read it from the shared registry — it duplicated the string
literal in the code it has now removed — so do not change the name on the
broker; manman V1's subscribers in other domains still depend on it.

## Logging and telemetry

Read by every app's CLI callback (`libs/python/cli/providers/logging`). No FCM
log line depends on these being set; they are all optional.

| Variable | Default | Purpose |
|---|---|---|
| `LOG_LEVEL` | `INFO` | `DEBUG`/`INFO`/`WARNING`/`ERROR`/`CRITICAL`. An unrecognized value falls back to `INFO`. |
| `LOG_OTLP` | `false` | `true`/`1`/`yes` enables OTLP log export. The release apps pass `--log-otlp` on the command line, which overrides this. |
| `LOG_TRACING` | `false` | `true`/`1`/`yes` installs the OTLP tracer provider and W3C propagator. The bot, taskpool, worker, and web release apps pass `--log-tracing`, which overrides this. |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | `http://localhost:4317` | OTLP traces endpoint, used when tracing is enabled. `OTEL_EXPORTER_OTLP_ENDPOINT` (set by Helm) is the fallback. |
| `OTEL_SDK_DISABLED` / `OTEL_TRACES_DISABLED` | unset | `true` skips tracing setup even when `--log-tracing` is passed. |
| `LOG_CONSOLE` | `true` | `true`/`1`/`yes` enables the console OTLP exporter. |
| `LOG_JSON_FORMAT` | `false` | `true`/`1`/`yes` emits JSON lines instead of plain text. |
| `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` | `http://0.0.0.0:4317` | OTLP logs endpoint, used when log export is enabled. `OTEL_EXPORTER_OTLP_ENDPOINT` is the fallback. |

These resource-attribute variables are read by `libs/python/logging` to label
telemetry. The Helm chart sets `APP_NAME`, `APP_DOMAIN`, `APP_TYPE`,
`APP_VERSION`, and friends automatically; you only need them when running
outside the chart.

| Variable | Purpose |
|---|---|
| `APP_NAME`, `APP_DOMAIN`, `APP_TYPE`, `APP_VERSION` | Service/resource identity attached to exported telemetry. |
| `APP_ENV` or `ENVIRONMENT` | Deployment environment label. `APP_ENV` is FCM's own variable (see above). |
| `GIT_COMMIT` or `COMMIT_SHA` | Source revision label. |
| `POD_NAME`, `CONTAINER_NAME`, `NODE_NAME`, `NAMESPACE` or `POD_NAMESPACE`, `HOSTNAME`, `PLATFORM`, `ARCHITECTURE`, `BAZEL_TARGET` | Kubernetes/build resource attributes. |

## Container timezone

`TZ` is **not** an FCM variable and nothing here reads it, but it is the one
environment change that can silently break the weekly music poll: the poll
window is compared across a timezone-naive and a timezone-aware column, so the
comparison is only correct while the app container's timezone matches the
database session's. Nothing in the chart sets `TZ` today, so do not set it
without reading [docs/poll.md](docs/poll.md) first.

## Shitposter brain job runner

Not environment-configurable. These are code constants in
`src/friendly_computing_machine/temporal/shitposter_brain/base.py`; changing one
needs a code change and a release. See [docs/shitposter_brain_jobs.md](docs/shitposter_brain_jobs.md).

| Setting | Value | Configurable? | Purpose |
|---|---|---|---|
| `BRAIN_JOB_TIMEOUTS` | harvest 15 min, reflect 30 min, write 30 min, snapshot 5 min | code constant | Workflow timeout per job kind. Hitting it marks the run `failed`. |
| `STALE_LOCK_SLACK` | 5 min | code constant | Added to the job timeout. A `running` row older than that has no live workflow behind it, so the next run takes the lock over. |

### Shitposter writer and draft queue

Read by the Temporal worker when the write brain job runs (`temporal/shitposter_brain/write.py`)
and by the scheduled post path (`temporal/shitposter/activity.py`).

| Variable | Required | Purpose |
|---|---|---|
| `FCM_SHITPOSTER_WRITER_AGENT_ID` | no | Optional override of the whagent-net agent definition the write brain job starts its session on. Unset or blank uses the definition named `shitposter-drafter` in `whagent_net/config/agents.yaml` (`tools: none`). Read per write run. |
| `FCM_SHITPOSTER_WRITE_CADENCE_HOURS` | no (default `3`) | Hours between writer runs; used when the write schedule is registered. Must be a positive integer. |
| `FCM_SHITPOSTER_DRAFT_BATCH_SIZE` | no (default `5`) | Most drafts stored per writer run. Extra or malformed reply items are dropped and counted in the run's `details`. Must be a positive integer. |
| `FCM_SHITPOSTER_DRAFT_EXPIRY_HOURS` | no (default `24`) | A draft older than this is not eligible for a scheduled post. Must be a positive integer. |

### Shitposter context snapshot

Read by the Temporal worker when the snapshot job runs (`temporal/shitposter_brain/snapshot.py`).

| Variable | Required | Purpose |
|---|---|---|
| `FCM_SHITPOSTER_SNAPSHOT_CADENCE_HOURS` | no (default `24`) | Hours between scheduled snapshot runs, registered per persona at worker startup. Runs in quiet periods, so stale-lore folding and recency decay still happen without a reflect. Must be a positive integer. |
| `FCM_SHITPOSTER_CONTEXT_TOKEN_BUDGET` | no (default `2000`) | Maximum approximate tokens in a context snapshot's rendered text. Must be positive. |
| `FCM_SHITPOSTER_LORE_DECAY_HALF_LIFE_HOURS` | no (default `168`) | Half-life of the recency term in the lore ranking score. Must be positive. |
| `FCM_SHITPOSTER_SNAPSHOT_RANKED_LORE_CAP` | no (default `10`) | Size N of the snapshot's ranked lore section. Only lore ranked below N is eligible for the random pick. Must be >= 1. |
| `FCM_SHITPOSTER_STALE_LORE_DAYS` | no (default `30`) | Days a hit lore entry may go without appearing in a context snapshot (or since creation, if never shown) before the snapshot job folds it into the persona's consolidated lore entry. An entry at exactly this age folds. Operator-retired lore never folds. Must be a positive integer; otherwise the default is used with a warning. Read per snapshot run. |

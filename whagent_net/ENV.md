# whagent-net — Environment Variables

M1 shipped (issue #2121): `migrate`, `api`, `worker`, and `mcp` all read
the variables below. `ui` (M2, issue #2236) now exists too — see "`ui`
(standalone agent web UI, issue #2236)" below for its own variables.
Hot-to-cold transcript archival (M2, FR7/C18, issue #2244) is not a
separate binary — it runs as a Temporal-scheduled workflow inside
`worker` (`worker/archive.go`) — see "S3 (cold tier)" and "Archive
schedule (issue #2244)" below for its variables, both read by `worker`.

## Database

Read via `//libs/go/db` (`api`, `worker`, `ui`) and
`//libs/go/migrate` (`migrate`).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `PG_DATABASE_URL` | all | *(required)* | PostgreSQL connection string for the `session` store. |

## Temporal

Read via `//libs/go/temporal`'s `ConfigFromEnv` (`worker`, #2114, to host
`SessionWorkflow`; `api`, #2117, to dial the same Temporal frontend and
start/signal it -- `StartSession`/`SendTurn`/`StopSession`, never a worker
itself).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `TEMPORAL_HOST` | api, worker | `localhost:7233` | Temporal frontend address. |
| `TEMPORAL_NAMESPACE` | api, worker | `default` | Namespace. |
| `TEMPORAL_TASK_QUEUE` | api, worker | `whagent-net-session` | Task queue `SessionWorkflow` and its activities run on. Unset on either side falls back to the same `"whagent-net-session"` default (`worker/workflow.go`'s `TaskQueue` const, duplicated in `api/handlers/session.go` as `sessionWorkflowTaskQueue` since a `worker` is `package main` and cannot be imported) -- only set this explicitly if running more than one `SessionWorkflow` task queue, and set it identically on both `api` and `worker`. |

## RabbitMQ (event bus)

Read via `//libs/go/rmq` (`worker` publishes; `api` (`StreamEvents`, FR5/C17,
issue #2239), `ui`, and any `embed` host consume -- `api` via a
raw `rmq.Consumer` (`whagent_net/api/main.go`'s `initializeEventsConsumer`),
the others via `//libs/go/htmxsse`). `worker`'s archive schedule (issue
#2244) is not a consumer here -- it selects archivable sessions by
periodically polling `sessions`/`transcript_archive` directly (see
"Archive schedule" below), not by watching the bus.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `RABBITMQ_URL` | worker, api, ui | — | Broker URL (`amqp://` or `amqps://`). Exchange name `whagent/events` is fixed. Unset disables publishing on `worker` (`whagent_net/session`'s transcript append path still commits, it just skips the publish step -- see `whagent_net/events`, issue #2111) and disables `StreamEvents` on `api` (the RPC reports `UNAVAILABLE` instead of blocking; `api` itself still starts, same non-fatal-construction convention as `worker`'s publisher). |
| `RABBITMQ_SSL_VERIFY` | worker, api, ui | `true` | For `amqps://` URLs only: set to `false` to skip server certificate verification (dev/test only). Read by `//libs/go/rmq`. |
| `RABBITMQ_CA_CERT_PATH` | worker, api, ui | — | For `amqps://` URLs only: path to a custom CA certificate file. Read by `//libs/go/rmq`. |
| `RABBITMQ_TLS_SERVER_NAME` | worker, api, ui | — | For `amqps://` URLs only: server name for certificate verification, for when the connection URL's host differs from the certificate's. Read by `//libs/go/rmq`. |

## S3 (cold tier)

Read by `worker` (write, via its `ArchiveWorkflow`/`RunArchiveBatch`,
FR7, issue #2244, `worker/archive.go`) and `api` (hydrate archived
transcripts, FR8, issue #2240). `api` builds its `//libs/go/s3` client in
`initializeS3Client` (`whagent_net/api/main.go`) and attaches it to the
`session.Store` via `session.WithS3` -- construction is non-fatal, same
pattern as `RABBITMQ_URL`/`initializePublisher` above: `WHAGENT_S3_BUCKET`
unset, or the client failing to construct, leaves transcript reads
hot-only (`ReadTranscript` still works for every non-archived session; see
`whagent_net/session/transcript.go`'s `TranscriptStore` doc comment).
`worker` builds its own `//libs/go/s3` client the same non-fatal way
(`initializeS3Client`, `whagent_net/worker/main.go`): `WHAGENT_S3_BUCKET`
unset, or the client failing to construct, simply means `worker` never
registers `ArchiveWorkflow` or its Temporal Schedule at all -- there is no
separate archiver binary to fail startup loudly the way one used to.
`S3_REGION`/`S3_ENDPOINT`/`S3_ACCESS_KEY`/`S3_SECRET_KEY` are the same
unprefixed names `manmanv2/api` and `tools/app_registry` use for their own
`s3.Client`s (see `libs/go/s3` `Config`) -- only the bucket is
whagent-net-specific.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_S3_BUCKET` | worker, api | — | Bucket for `sessions/{id}.jsonl.gz` (cold transcript tier) and session-scoped artifact objects (`session_artifacts`, tool-result offloading, `run_python` `/in/...` and `/out/...`). Unset disables the cold tier for `api` (reads stay hot-only) and disables `worker`'s archive schedule and tool-result offloading (no fatal startup error either way). |
| `S3_REGION` | worker, api | `us-east-1` | Region for the S3-compatible endpoint. |
| `S3_ENDPOINT` | worker, api | — | Custom S3 endpoint (e.g. MinIO, OVH); unset uses AWS's default endpoint resolution. |
| `S3_ACCESS_KEY` | worker, api | — | Static access key (e.g. for MinIO); unset falls back to the AWS SDK's default credential chain. |
| `S3_SECRET_KEY` | worker, api | — | Static secret key, paired with `S3_ACCESS_KEY`. |
| `WHAGENT_TRANSCRIPT_TTL` | worker | `168h` (7 days) | Hot-tier retention after a session is terminal (`sessions.updated_at`, the compare-and-swap terminal write) before it becomes eligible for archival. |

## Archive schedule (issue #2244)

Read directly via `os.Getenv` in `whagent_net/worker/main.go`
(`ArchiveConfigFromEnv`/`ArchiveInterval`, `whagent_net/worker/archive.go`).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_ARCHIVE_INTERVAL` | worker | `5m` | How often the Temporal Schedule (`ArchiveScheduleID`) fires `ArchiveWorkflow`, which scans for newly-eligible sessions (terminal, past `WHAGENT_TRANSCRIPT_TTL`, no `transcript_archive` row yet). |
| `WHAGENT_ARCHIVE_BATCH_SIZE` | worker | `50` | Maximum number of eligible sessions archived per scheduled run, so one run never tries an unbounded backlog in one pass. |

## Speech cost check

Read directly via `os.Getenv` in `whagent_net/worker/speech_cost.go`
(`SpeechCostInterval`), registered and scheduled by `whagent_net/worker/main.go`
regardless of `WHAGENT_S3_BUCKET`.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_SPEECH_COST_CHECK_INTERVAL` | worker | `15m` | How often the Temporal Schedule (`SpeechCostScheduleID`) fires `SpeechCostWorkflow`, which logs a WARNING for every `speech_usage` row whose cost is still NULL 24 hours after its request. Must be a positive Go duration no greater than `45m`; invalid or too-long values fail worker startup. |

## Tool result offloading & sandboxed code execution (M11)

Read directly via `os.Getenv` in `whagent_net/worker/main.go`
(`parseToolResultOffloadBytes`) and `whagent_net/worker/run_python.go`
(`MontyConfigFromEnv`). Tool-result offloading reuses the `worker` S3 client
configured by `WHAGENT_S3_BUCKET` / `S3_*` above. Per-agent opt-in lives on
`agent_definition` (`tool_result_offload_mode`: `threshold` default / `off` /
`always`; `code_execution`: boolean), not in process-wide env vars.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_TOOL_RESULT_OFFLOAD_BYTES` | worker | `20000` | Byte threshold above which `threshold`-mode tool results are offloaded to S3 as `session_artifacts` (`tools.DefaultToolResultOffloadBytes`). `0` disables threshold offloading (`always` mode still offloads when `WHAGENT_S3_BUCKET` is configured). Negative or non-integer values fail worker startup. |
| `WHAGENT_MONTY_BIN` | worker | — | Path to the Monty subprocess binary backing the built-in `run_python` tool (`//libs/go/monty`). Unset disables `run_python` non-fatally (invocations return an `is_error: true` tool result). |
| `WHAGENT_MONTY_MAX_MEMORY_BYTES` | worker | `134217728` (128 MiB) | Maximum sandbox heap memory per Monty execution (`DefaultMontyMaxMemoryBytes`). Must be a positive integer when set; invalid values disable `run_python` with a warning. |
| `WHAGENT_MONTY_MAX_FEED_DURATION` | worker | `10s` | Maximum duration for one Python snippet execution (`DefaultMontyMaxFeedDuration`, Go duration string). Must be positive when set; invalid values disable `run_python` with a warning. |
| `WHAGENT_MONTY_MAX_SUSPENSIONS` | worker | `500` | Maximum host/VFS `OsCall` suspensions per execution (`DefaultMontyMaxSuspensions`). Must be a positive integer when set; invalid values disable `run_python` with a warning. |
| `WHAGENT_MONTY_MAX_SUBCALLS` | worker | `50` | Maximum `call_tool` MCP subcalls per `run_python` execution (`DefaultMontyMaxSubcalls`). Must be a positive integer when set; invalid values disable `run_python` with a warning. |

## Context API cache

Read via `session.LoadContextCacheConfigFromEnv`
(`whagent_net/session/context_cache.go`) by both `api` and `worker`, which
share the bounded in-process `ContextCache` over immutable `context_record`
rows. Each process owns its own cache (write-through on record writes,
fill-on-miss during reads, LRU eviction across both count and byte bounds);
changing these values requires a restart. All four must be positive integers
when set; invalid values fail loading. The hop/byte chain limits are also
the default bounds the read-only gRPC Context API's head-id lookup passes to
`ResolveHeadChain`.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_CONTEXT_CACHE_MAX_RECORDS` | api, worker | `10000` | Maximum number of context records held in the in-process cache; exceeding it evicts least-recently-used entries. |
| `WHAGENT_CONTEXT_CACHE_MAX_BYTES` | api, worker | `67108864` (64 MiB) | Maximum total payload bytes held in the cache; exceeding it evicts least-recently-used entries. A single record larger than this bypasses the cache. |
| `WHAGENT_CONTEXT_CHAIN_MAX_HOPS` | api, worker | `1024` | Default maximum parent links `ResolveHeadChain` follows before returning `ErrContextChainLimitExceeded`. |
| `WHAGENT_CONTEXT_CHAIN_MAX_BYTES` | api, worker | `33554432` (32 MiB) | Default maximum total record bytes `ResolveHeadChain` returns before returning `ErrContextChainLimitExceeded`. |

## LLM provider

Read by `worker` (`//whagent_net/llm`, issue #2112) and, for `OPENROUTER_API_KEY`/
`OPENROUTER_BASE_URL`/`WHAGENT_MODEL_CATALOG_TTL` only, by `api` as well
(issue #2117): `StartSession` builds its own `llm.Client`/`llm.Catalog` pair
to check a requested `model_override` against the provider catalogue (FR5)
before any session row is written -- a separate in-process cache from
`worker`'s, since the two are different binaries sharing no memory.

OpenRouter's own upstream-provider routing (restricting/ranking/excluding
which of OpenRouter's inference vendors may serve a call -- `only`,
`ignore`, `order`, `quantizations`, `sort`, `allow_fallbacks`,
`require_parameters`, `data_collection`, per
[OpenRouter's provider routing](https://openrouter.ai/docs/features/provider-routing))
is not an env var: it is configured per agent definition via the
`model_definition` table (`whagent_net/session/modeldef.go`,
`config/agents.yaml`'s `model_definitions`), not here -- see
`ARCHITECTURE.md`'s "Component map" for `model_definition`. This is
unrelated to `OPENROUTER_BASE_URL` below -- OpenRouter remains the only
LLM provider whagent-net talks to; `model_definition` only narrows which
of *its* upstream inference vendors may serve a call, and does so
per-agent rather than process-wide.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `OPENROUTER_API_KEY` | worker, api | *(required)* | OpenRouter API key. |
| `OPENROUTER_BASE_URL` | worker, api | `https://openrouter.ai/api/v1` | OpenAI-compatible base URL; swapping it is how a second provider would be introduced. |
| `WHAGENT_DEFAULT_MODEL` | worker, api | — | Model used when neither agent definition nor session specifies one. |
| `WHAGENT_DEFAULT_IDLE_TIMEOUT` | api, worker | `24h` | Platform idle timeout (Go duration string, whole seconds, > 0) used when neither a session's `idle_timeout_override` nor its agent definition's `idle_timeout` is set. api resolves it at StartSession and pins it in workflow history; worker resolves it in `ResolveIdleTimeout` (run start and the pre-deploy idle sweep). The worker and api must agree on this value. An invalid value is a startup failure in either binary. |
| `WHAGENT_MODEL_CATALOG_TTL` | worker, api | `5m` | How long `llm.Catalog` caches OpenRouter's model list (FR5) before refetching. |
| `WHAGENT_SPEECH_TRANSCRIPTION_MODEL` | api | `openai/whisper-large-v3-turbo` | OpenRouter model `TranscribeSpeech` calls for speech-to-text. The default was on OpenRouter's zero-retention list on 2027-01-01. |
| `WHAGENT_SPEECH_RESTRICT_PROVIDERS` | api | `false` | Boolean (Go `strconv.ParseBool`; an unparseable value fails api startup). When true, speech requests set `provider.zdr = true` so OpenRouter only routes them to zero-data-retention endpoints. This means no routine retention or training of the audio by the upstream provider; it **HOLDS ONLY** if the OpenRouter account or the workspace guardrail is also set to **ZDR only**, because per-request zero retention can still route to providers that retain requests for safety review. To set it: in the OpenRouter dashboard open **Settings → Privacy** and set the account data policy to **ZDR only**, then open **Workspaces → your workspace → Guardrails** and either edit the guardrail applied to the API key or create one with **Zero Data Retention** enabled and **Safety Retention** set to **ZDR only** (a `404` data-policy rejection means no qualifying endpoint exists for that model instead of a silent fallback). The same setting covers spoken replies. |
| `WHAGENT_SPEECH_MODEL` | api | `hexgrad/kokoro-82m` | OpenRouter text-to-speech model `SpeakReply` calls for spoken replies. Voices belong to a model, so change `WHAGENT_SPEECH_VOICE` together with it. On 2027-01-01 both providers of Kokoro were on OpenRouter's zero-retention list. One voice serves everyone; there is no picker. |
| `WHAGENT_SPEECH_VOICE` | api | `af_heart` | Voice `SpeakReply` sends to the speech model. Voices belong to a model, so change `WHAGENT_SPEECH_MODEL` together with it. Empty (`WHAGENT_SPEECH_VOICE=`) sends no voice. |
| `WHAGENT_SPEECH_MAX_CHARS` | api | `1000` | Most code points one `SpeakReply` provider request carries, from 100 to 10000; anything else fails api startup. It must not exceed the speech model's limit. A small value starts playback sooner and wastes less when playback is stopped. |
| `WHAGENT_PRICE_TABLE_PATH` | worker | *(required)* | Path to the per-model price table `llm.LoadPriceTable` reads (LB6: contents and source stay cheap to change -- a config file, not a code table). JSON object keyed on model id, e.g. `{"openai/gpt-4o": {"prompt_usd_per_million": 2.5, "completion_usd_per_million": 10}}`; read fresh on every call, so an edit takes effect without a code change. The reserved top-level key `web_search` is not a model: `{"web_search": {"usd_per_search": 0.007}}` is the price of one web search, added per search to the estimate when a search-enabled call reports no cost (the call's search limit is assumed if the provider reports no count); without it such an estimate fails, as for an unpriced model. |

`WHAGENT_DEFAULT_MODEL` and `WHAGENT_PRICE_TABLE_PATH` are both still unread by any binary today -- every agent configured in `config/agents.yaml` names its own model, and `start.go`'s only fallback is the per-session `model_override` (FR5). Once the default-model fallback and a checked-in price table are actually implemented, the intended values are: `WHAGENT_DEFAULT_MODEL=z-ai/glm-5.3-flash`, priced in the table at `{"z-ai/glm-5.3-flash": {"prompt_usd_per_million": 0.075, "completion_usd_per_million": 0.25}}`.

## Identity (OIDC / Keycloak)

Read by `api` (token verification + authorization), `ui` and `mcp`
(sign-in / token acquisition).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_OIDC_ISSUER` | api, ui, mcp | — | Keycloak realm issuer URL. Also stamped as the on-behalf-of `SubjectIssuer` `worker` mints into every session's persona Claim (issue #2150) — it only needs to be non-empty; `whagent.Sign` carries no verification requirement on its value, only on its presence (`libs/go/whagent/sign.go`). For setup help it must be byte-identical to `leaflab-ui`'s `OIDC_ISSUER` and `leaflab-api`'s `GRPC_OIDC_ISSUER` (a mismatch makes `leaflab-api` refuse every claim with `cause=claim_subject_issuer_mismatch`). `whagent_net/Tiltfile` and `leaflab/Tiltfile` both default this to `dev-issuer` locally, overridable via `WHAGENT_OIDC_ISSUER`. |
| `WHAGENT_OIDC_CLIENT_ID` | ui, mcp | — | OIDC client for the interactive surfaces. |
| `WHAGENT_OIDC_CLIENT_SECRET` | ui, mcp | — | Client secret. |
| `WHAGENT_OIDC_REDIRECT_URI` | ui | `http://localhost:8080/auth/callback` | `ui`'s OIDC callback URL, registered with `WHAGENT_OIDC_CLIENT_ID` as a valid redirect URI in Keycloak. Mounted at `/auth/callback` regardless of this value's path (see "`ui`" below) — this only needs to match what Keycloak is configured to redirect back to. |
| `WHAGENT_OIDC_AUDIENCE` | api | — | Expected audience on tokens presented to `api` when `GRPC_AUTH_MODE=oidc`. Give the leaflab-ui setup-help service-account client an audience mapper adding this value to its token's `aud` (or set it to an audience that token carries). `whagent_net/Tiltfile` passes it through from a local `.env`. |

## Delegated grant (issue #2426, plan #2421)

Read by `ui` and `mcp` (`//whagent_net/delegatedgrant.Build`, called from
each binary's own `main.go`) to construct the single shared confidential
Keycloak client, `libs/go/grpcauth/pgstore`-backed `Store`
(`grpcauth_delegated_grant` table, `whagent_net/migrate/schema/
migrations/008_delegated_grant`), and `libs/go/grpcauth/grantindex`-backed
bookkeeping index (`grpcauth_grant_index`, same migration) that plan
#2421 migrates `whagent_net` onto. **Live as of issue #2430 (FR8):**
`ui`'s `/authorize` drives the per-domain consent flow
(`handlers_consent.go`) and `mcp` acquires every call's working token
from this wiring at tool-dispatch time (`mcp/tools/dispatch.go`) — the
opaque `auth`-credential-plus-RFC-8693-exchange path this replaced is
gone (`WHAGENT_MCP_KEYCLOAK_*`, deleted, see "`mcp` server" below).

**NFR5: one shared client, not one per scope.** Every variable below
configures a *single* confidential Keycloak client used as the caller
identity by both `ui` and `mcp` — unlike a per-consuming-domain client
(`KEYCLOAK.md`'s usual "one client per caller identity" principle, § 11):
scope isolation for this flow is carried entirely by the grant key
derived from `AgentDefinition.Scope` (`//whagent_net/grantkey`, FR4), not
by provisioning a separate Keycloak client per scope. Both binaries must
be configured with the *same* `WHAGENT_GRANT_CLIENT_ID`/
`WHAGENT_GRANT_CLIENT_SECRET`/`WHAGENT_GRANT_REDIRECT_URI`/
`WHAGENT_GRANT_ENCRYPTION_KEY` values.

The four `WHAGENT_GRANT_*` variables below are what must be either unset
on both binaries together (the `whagent_net/Tiltfile` local-dev default —
construction degrades to a `WARNING` log and a nil `Components`) or set
on both together — a *partial* configuration among just these four (e.g.
every one but `WHAGENT_GRANT_CLIENT_SECRET`) is a fatal startup error
naming the missing variable, on both binaries: see
`//whagent_net/delegatedgrant`'s `Build` doc comment for why a partial
configuration is never allowed to silently construct a client that would
only fail at its first real token call.

`WHAGENT_OIDC_ISSUER` (above) becomes a required fifth field only once at
least one `WHAGENT_GRANT_*` variable is set — it is *not* itself part of
the on/off signal, since it already serves an unrelated, pre-existing
purpose on `ui`/`api`/`worker` (issue #2150) and is therefore set on `ui`
in `whagent_net/Tiltfile`'s local-dev default independent of whether this
feature is configured (`//whagent_net/delegatedgrant.Config.unset` checks
only the four `WHAGENT_GRANT_*` fields for exactly this reason).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_GRANT_CLIENT_ID` | ui, mcp | — | The one shared confidential client's id in Keycloak (same realm as `WHAGENT_OIDC_ISSUER` above). Distinct from `WHAGENT_OIDC_CLIENT_ID` (which only ever verifies or forwards a token) — there is no longer a separate `mcp`-only token-exchange client (that mechanism was deleted, see "`mcp` server" below). See `KEYCLOAK.md` § 11 for the Keycloak-side client setup this requires (confidential, `offline_access` scope, refresh-token rotation enabled). |
| `WHAGENT_GRANT_CLIENT_SECRET` | ui, mcp | — | Secret for `WHAGENT_GRANT_CLIENT_ID`. Never checked in, never logged, never echoed in an error (NFR5) — provisioned as a Kubernetes secret, identically on both binaries. |
| `WHAGENT_GRANT_REDIRECT_URI` | ui, mcp | — | The browser-consent redirect URI, allow-listed on `WHAGENT_GRANT_CLIENT_ID` in Keycloak (NFR5's redirect-URI-as-security-control, `KEYCLOAK.md` § 11). Must be `ui`'s own `GET /mcp/consent/callback` route (issue #2428's `handleMCPConsentCallback`, `WHAGENT_UI_PUBLIC_URL` + `/mcp/consent/callback`) — the only place a browser is ever redirected back to after `BeginAuthorization`. `mcp` reads the same value solely because `grpcauth.DelegatedGrantConfig.RedirectURI` is a required field regardless of whether a given holder ever drives the interactive leg. |
| `WHAGENT_GRANT_ENCRYPTION_KEY` | ui, mcp | — | Secret, SHA-256-hashed into `pgstore`'s required 32-byte AES-256-GCM key encrypting `grpcauth_delegated_grant.token_material` at rest — mirrors `audience_score_system`'s `ASS_TOKEN_ENCRYPTION_KEY` derivation (`audience_score_system/ENV.md`). Must be identical on both binaries — a mismatch means whichever binary didn't mint a grant's ciphertext cannot decrypt it. Never checked in, never logged, never echoed in an error. |
| `WHAGENT_GRANT_ADMIN_ROLE` | ui | — | The Keycloak realm role name that gates FR14/FR15's admin all-operators grant list and revoke page (`GET /admin/grants`, `POST /admin/grants/revoke`, issue #2433). Checked fresh on every request against the roles carried by the signed-in operator's *current* access token (`htmxauth.DBSessionManager.GetAccessToken`, which refreshes against Keycloak — NFR3), never the 24h-cached `htmxauth.GetUser(ctx).Roles` snapshot, so a revoked admin role stops working on the very next request rather than up to a day later. Left unset, the admin page 403s for every operator — there is no "everyone is admin" default. Realm-side creation and assignment of this role to specific operators is deployment/runbook work, not covered by this plan (#2421). |

## Service wiring

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_API_URL` | mcp, ui, embed hosts | — | `api` gRPC address. |

## Persona claim issuance (trust root, issue #2115)

whagent-net has **two independent signing/JWKS surfaces**, each with its
own key, own env vars, and own rotation posture (NFR6, issue #2595) — not
one shared key with a single owner:

- **`api`/`worker`'s persona-credential key** (this section) — mints the
  per-tool-call `whagent.Claim` every agent action carries (LB3, FR10).
  `api` owns this key and publishes its public JWKS
  (`whagent_net/api/persona`, read directly via `os.Getenv` like the `api`
  server variables below). `worker` (#2118) reads the *same* signing-key
  variables — `WHAGENT_ISSUER`/`WHAGENT_SIGNING_KEY`/`WHAGENT_SIGNING_KEY_ID`
  — to construct its own `persona.Issuer` and mint each tool call's claim
  in-process (see `ARCHITECTURE.md` "Identity and auth chaining" §
  "Issuance mechanism"); there is no RPC between the two. `api` never
  falls back to an unsigned or symmetric mode — it fails startup loudly
  when the active key is missing or unparseable. Rotation has a grace
  period: `WHAGENT_SIGNING_KEYS_ADDITIONAL` keeps a retired key published
  in JWKS until every token it signed has expired.
- **`ui`'s link-assertion key** (`WHAGENT_UI_SIGNING_KEY`/
  `WHAGENT_UI_SIGNING_KEY_ID`, see "`ui` (standalone agent web UI, issue
  #2236)" below) — a separate, purpose-built key `ui` holds and mints
  with itself for FR2's one-time browser-identity handshake
  (`whagent_net/ui/linkassert`), distinct key material and distinct k8s
  secret from the persona-credential key above; never interchangeable
  with it, and nothing in `ui` reads `WHAGENT_SIGNING_KEY` or in
  `api`/`worker` reads `WHAGENT_UI_SIGNING_KEY`. `ui` is the more
  externally-exposed of the two binaries (already holding
  `WHAGENT_OIDC_CLIENT_SECRET`, `WHAGENT_GRANT_CLIENT_SECRET`,
  `WHAGENT_GRANT_ENCRYPTION_KEY`, and `SECRET_KEY`, none of which are
  asymmetric signing keys), so this key follows the persona key's
  fail-loud-at-startup discipline rather than `ui`'s own prevailing
  optional-config convention. Rotation is a **hard cutover** — no
  grace-period ledger: a link assertion signed moments before a rotation
  simply fails verification like any other stale one, and the Operator
  re-clicks the linking action to get a freshly-signed one.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_ISSUER` | api, worker | `whagent-net` | The `iss` value every minted Claim carries — whagent-net's own issuer, never a domain's or a Keycloak realm's. Must equal `leaflab-mcp`'s `LEAFLAB_MCP_WHAGENT_ISSUER` and `leaflab-api`'s `LEAFLAB_API_WHAGENT_ISSUER` byte-for-byte; a mismatch is refused as `claim_unknown_issuer`. `whagent_net/Tiltfile` and `leaflab/Tiltfile` read the same `WHAGENT_ISSUER` variable (default `whagent-net`). |
| `WHAGENT_SIGNING_KEY` | api, worker | *(required)* | PEM-encoded PKCS8 asymmetric private signing key (e.g. `openssl genpkey -algorithm ed25519`) — the active key `Issuer.Issue` mints with. Never checked in. |
| `WHAGENT_SIGNING_KEY_ID` | api, worker | *(required)* | The JWKS `kid` for `WHAGENT_SIGNING_KEY` — what a `whagent.Verifier` uses to select the matching public key on rotation. |
| `WHAGENT_SIGNING_KEYS_ADDITIONAL` | api | — | Optional JSON array of `{"kid": "...", "private_key_pem": "..."}` entries for retired keys — published in the JWKS response only (never used to mint), kept only long enough for a token signed moments before rotation to still verify until it expires. Introducing or dropping an entry is a config change, never a code redeploy. |
| `WHAGENT_JWKS_ADDR` | api | `:8090` | Listen address for the `net/http` mux serving `/.well-known/jwks.json` (`persona.JWKSPath`), alongside `api`'s gRPC surface. |

## `api` server (SessionService, issue #2113)

Read directly via `os.Getenv` in `whagent_net/api/main.go` (not
`//libs/go/db`/`ConfigFromEnv` conventions above, which cover the
database/Temporal/RabbitMQ/S3 client libraries this binary also uses).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `PORT` | api | `50051` | gRPC listen port for `SessionService`. |
| `GRPC_AUTH_MODE` | api | `none` | `none` or `oidc` (`//libs/go/grpcauth.AuthMode`). `none` injects dev claims for every call and logs a startup warning -- development only; every RPC still requires *some* claims (`handlers.RequireClaimsUnaryInterceptor`), so `none` is "skip token verification," never "skip authentication." In `none` mode the injected dev claims' roles are every configured agent's `required_role` (`config.RequiredRoles`, sourced from `whagent_net/config/agents.yaml`), not a fixed list -- so FR9's `required_role` check passes for any configured agent under the checked-in local Tilt config (issue #2154). Dev claims carry no `client_id`, so a delegated `on_behalf_of` start is always refused in `none` mode; use `oidc` with a real Keycloak (`WHAGENT_OIDC_ISSUER`, `WHAGENT_OIDC_AUDIENCE`, `WHAGENT_GRPC_AUTH_MODE=oidc` in local Tilt) to exercise setup help locally. |
| `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` | api | (unset; local Tilt: `leaflab-ui-local`) | Comma-separated Keycloak `client_id`s allowed to set `StartSessionRequest.on_behalf_of` and create a delegated session (FR9/FR11/FR12). Whitespace around each entry is trimmed and empty entries are ignored. The gate is on the *caller's own* `client_id` (the token's `azp`/`client_id`), so a human caller can never delegate just by being authenticated. Unset or empty fails closed: any request carrying `on_behalf_of` is `PermissionDenied` (NFR1). Requests that leave `on_behalf_of` unset are unaffected -- they record `on_behalf_of_*` identical to `subject_*`. The same allowlist also lets a listed client that started a private session read it (`private_sessions`, migration 031). Each environment must list leaflab-ui's setup-help service-account `client_id` (`LEAFLAB_SETUP_HELP_CLIENT_ID`, e.g. `leaflab-ui-dev` / `leaflab-ui-prod`, local Tilt default `leaflab-ui-local`) in the current list -- never empty or overwrite the list. FCM's `WHAGENT_CLIENT_ID` belongs in the production list only once the supervised production run in `friendly_computing_machine/docs/oidc_link_e2e_verification.md` has passed; until then, and after a run that fails or cannot be judged, it is not standing. Being listed lets a caller start and continue sessions as any named subject: whagent-net checks only that the caller is listed and that an `on_behalf_of` issuer, id and kind are present, not that the caller verified the subject's link (FCM alone checks the Slack link), so whoever holds FCM's service-account credentials could name any person, linked or not, and could read and continue sessions that account started. The caller still needs the agent's `required_role`, and each tool server applies the named person's own rights. Without FCM's entry, linked users' @mentions and follow-up turns get no error in Slack (they wait, retry silently, and could run if the entry is added later) and Shitposter summons fail (tried once) and riffs do not start, while scheduled posts and music research run as FCM itself and keep working. To remove it, remove only FCM's entry from the current list where releases keep it and follow the runbook's later-removal section; settle waiting requests before turning it on again; the list is read at startup, so each change restarts `api`. Missing this entry makes `StartSession` return `PermissionDenied` (`caller is not permitted to start a session on behalf of another subject`), logged by setup help as `cause=not_allowlisted`, and the page shows the unavailable notice. See `leaflab/SETUP-HELP.md`. |
| `WHAGENT_API_ADMIN_ROLE` | api | (unset) | Realm role a caller's token must carry to create, update or retire an agent (`CreateAgent`, `UpdateAgent`, `RetireAgent`) or a model definition (`CreateModelDefinition`, `UpdateModelDefinition`, `RetireModelDefinition`), to see retired model definitions, to read agent definition history (`GetAgent` with `include_history`) and to see retired agents (`ListAgents` with `include_retired`, `GetAgent` of a retired agent). Checked against `grpcauth.Claims.Roles`, the same source as `required_role`. Unset or empty fails closed: nobody may write definitions or read history or retired agents, whatever roles they hold. Distinct from the ui's `WHAGENT_GRANT_ADMIN_ROLE`, which gates the ui's grants page. |
| `WHAGENT_AGENT_ADMIN_ROLE` | ui | (unset; Tilt local dev sets `whagent-agents-admin`) | Realm role that shows the agent edit button and history link and allows `GET /agents/{id}/edit`, `GET /agents/{id}/history`, `POST /agents/{id}` and the unsaved `POST /agents/{id}/response/format` and `/response/check` endpoints (403 otherwise). Read fresh from the current access token. **Must equal the api's `WHAGENT_API_ADMIN_ROLE`**; the api stays the authority. Unset hides the controls and 403s those routes for everyone. `whagent_net/Tiltfile` defaults it to `whagent-agents-admin` (the argok8s dev/prod value) so AUTH_MODE=none local dev can exercise the editor. |

## `mcp` server (issue #2120)

Read directly via `os.Getenv` in `whagent_net/mcp/main.go`. `mcp` is a
pure facade over `api`'s `SessionService` -- `WHAGENT_MCP_ADDR`/
`WHAGENT_API_URL` are the only two addresses the manual-token recipe
needs (plus the Identity variables above, which its
`PassthroughVerifier`/`AuthMiddleware` use to reject a call before any
tool handler runs, never to verify the token itself -- `api` remains the
sole verification boundary per FR10). The rest of this table (FR9, issue
#2249; FR7/FR8, issue #2430) is additive and entirely optional: unset,
`mcp` behaves as it did before either issue -- no RFC 9728 discovery
endpoint, no `mcp_credential` probe, no delegated-grant acquisition -- and
the manual-token recipe above keeps working end to end regardless (see
`whagent_net/mcp/server/transport.go`'s `NewHTTPHandler`, non-fatal on a
missing value, mirroring `ui`'s `initializeSSEHub` convention). There is
no longer a separate `mcp`-only Keycloak client or RFC 8693 token
exchange -- `WHAGENT_MCP_KEYCLOAK_CLIENT_ID`/`_CLIENT_SECRET`/`_TOKEN_URL`
and `main.go`'s `initializeTokenExchange` were deleted by issue #2430
(FR19) along with `server/tokenexchange.go`; a working credential for the
browser-OAuth2 path now comes exclusively from the shared
`WHAGENT_GRANT_*` delegated-grant wiring below.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_MCP_ADDR` | mcp | `:8082` | Listen address for `mcp`'s streamable-HTTP MCP surface (`GET /healthz` unauthenticated, `/` requiring a bearer token). |
| `WHAGENT_API_URL` | mcp | *(required)* | `api`'s gRPC address -- the only outbound dependency this binary dials (see "Service wiring" above). |
| `WHAGENT_MCP_PUBLIC_URL` | mcp | — | This binary's own externally reachable base URL -- must be byte-identical to `ui`'s own `WHAGENT_MCP_PUBLIC_URL` (above, "`ui`" section) -- the RFC 9728 `resource` this binary advertises at `/.well-known/oauth-protected-resource`. Unset skips serving that endpoint entirely; a mismatch with `ui`'s value silently breaks an MCP client's discovery instead. |
| `WHAGENT_UI_PUBLIC_URL` | mcp | — | `ui`'s own externally reachable base URL (matches `ui`'s own `WHAGENT_UI_PUBLIC_URL`) -- the OAuth2 authorization server issuer this binary's RFC 9728 metadata names. Unset alongside `WHAGENT_MCP_PUBLIC_URL` above also skips serving that endpoint. |
| `PG_DATABASE_URL` | mcp | — | Backs a `auth.CredentialStore` against the same `mcp_credential` table `ui`'s OAuth2 provider mints into (the "Database" section above; `whagent_net/migrate/schema/migrations/004_mcpauth_credential`, issue #2245). Also gates issue #2426's delegated-grant wiring (`main.go`'s `initializeDelegatedGrant`, reusing the same pool) -- see "Delegated grant (issue #2426, plan #2421)" above for the four `WHAGENT_GRANT_*` variables that also needs. Unset, unreachable, or a missing table all degrade to "OAuth2 credential path unavailable" (logged at `WARNING`), never a failed boot. |

## `ui` (standalone agent web UI, issue #2236)

Read directly via `os.Getenv` in `whagent_net/ui/main.go`. `ui` requires
Keycloak sign-in for every app route (NFR1: no whagent-net-specific
login mechanism, no local user table) via `//libs/go/htmxauth`, and
forwards the signed-in operator's own access token to `api` on every
call (`//libs/go/grpcauth`) rather than a shared service account --
mirrors `mcp`'s FR10 stance. `WHAGENT_OIDC_ISSUER`/`WHAGENT_OIDC_CLIENT_ID`/
`WHAGENT_OIDC_CLIENT_SECRET`/`WHAGENT_OIDC_REDIRECT_URI` above are its
Keycloak sign-in configuration; `WHAGENT_API_URL` above is `api`'s gRPC
address, the only outbound dependency this binary dials; `PG_DATABASE_URL`
(the "Database" section above) backs `ui`'s own DB-backed session store
(`ui_sessions` table, via `htmxauth.NewDBSessionManager`) -- a distinct
Postgres *table* from `whagent_net/session`'s domain tables even though it
shares the same connection string, since `ui` never queries the domain
tables directly, only through `api`'s gRPC surface. `ui` also hosts
auth's OAuth2 authorization-server front end (FR9/C27, issue #2245) --
`WHAGENT_UI_PUBLIC_URL`/`WHAGENT_MCP_PUBLIC_URL` below configure it; it
shares `PG_DATABASE_URL` too (`mcp_credential`/`mcp_oauth_client`/
`mcp_auth_code` tables, `whagent_net/migrate/schema/migrations/
004_mcpauth_credential`). `PG_DATABASE_URL` also backs issue #2426's
purely-additive delegated-grant wiring (`main.go`'s
`initializeDelegatedGrant`) -- see "Delegated grant (issue #2426, plan
#2421)" above for the four `WHAGENT_GRANT_*` variables it needs.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `WHAGENT_UI_ADDR` | ui | `:8080` | Listen address for `ui`'s HTTP surface (`GET /healthz` unauthenticated, every other route requiring a Keycloak session). |
| `AUTH_MODE` | ui | `none` | `none` (dev-only synthetic `dev-user`, `//libs/go/htmxauth.AuthModeNone`) or `oidc` (real Keycloak sign-in, NFR1). Matches manmanv2/ui's and app-registry-ui's own literal `AUTH_MODE` name. |
| `GRPC_AUTH_MODE` | ui | `none` | `none` or `oidc` (`//libs/go/grpcauth.AuthMode`) -- gates whether the operator's access token is actually forwarded to `api` on outbound calls. Should match `api`'s own `GRPC_AUTH_MODE` above. |
| `WHAGENT_UI_PUBLIC_URL` | ui | *(required)* | `ui`'s own externally-reachable base URL, e.g. `https://whagent.example.com` -- FR9/issue #2245's `auth.ProviderConfig.Issuer`, the base every auth endpoint URL `ui` advertises (`/authorize`, `/token`, `/register`, `/.well-known/oauth-authorization-server`) is built from. Mirrors `audience_score_system`'s `ASS_OAUTH_REDIRECT_BASE_URL` doubling as auth's issuer (see `audience_score_system/ENV.md`). |
| `WHAGENT_MCP_PUBLIC_URL` | ui | *(required)* | `mcp`'s own externally-reachable base URL -- FR9's `auth.ProviderConfig.Resource`, the OAuth2 `resource` identifier both binaries must agree on exactly. Must be byte-identical to what `mcp` itself advertises in its own protected-resource metadata (a dependent task, issue #2245's Context section) -- a mismatch breaks an MCP client's RFC 9728 discovery chain. |
| `SECRET_KEY` | ui | `dev-secret-key-change-in-production` | Encrypts `ui`'s DB-backed session store's access/refresh tokens, and (issue #2428) the short-lived, httpOnly cookie `handlers_consent.go`'s `pendingConsent` round-trips through between `BeginAuthorization` and its Keycloak-redirect callback. Matches manmanv2/ui's and app-registry-ui's own literal `SECRET_KEY` name; distinct from `WHAGENT_SIGNING_KEY` above (JWKS signing, a different purpose entirely). |
| `WHAGENT_UI_DEFAULT_SCOPE` | ui | — | The one `AgentDefinition.Scope` (issue #2424's FR1, nullable as of migration 010) `authorizeConsentGate` (`handlers_consent.go`, issue #2428) requires an active delegated grant for before `/authorize` mints an MCP-client credential — see that file's package doc comment for why this is a single configured scope rather than a live multi-scope chooser (`ui` has no `agent_definition`-listing API to build one from; that table stays behind `api`'s gRPC surface per `ARCHITECTURE.md`). Unset disables the `/authorize` gate entirely (the standalone `GET /mcp/consent?scope=<d>` route, issue #2428, is unaffected either way). |
| `WHAGENT_UI_SIGNING_KEY` | ui | *(required)* | PEM-encoded PKCS8 asymmetric private signing key for `ui`'s own FR2 link-assertion key (`whagent_net/ui/linkassert.Key`, issue #2595) — the browser-identity handshake FR1/FR2's flow mints and ASS `web` verifies. Never checked in. Distinct key material from `WHAGENT_SIGNING_KEY` above — see "Persona claim issuance" above for why this is a second, independent signing surface rather than a reuse. `ui` fails startup loudly when this is missing or unparseable; there is no unsigned or symmetric fallback mode. |
| `WHAGENT_UI_SIGNING_KEY_ID` | ui | *(required)* | The JWKS `kid` for `WHAGENT_UI_SIGNING_KEY` — what a verifier (e.g. ASS `web`'s `link.Verifier`) uses to select the matching public key served at `GET {WHAGENT_UI_PUBLIC_URL}/.well-known/jwks.json`. Rotation is a hard cutover (no `WHAGENT_SIGNING_KEYS_ADDITIONAL`-equivalent grace-period ledger) — see "Persona claim issuance" above. |
| `WHAGENT_UI_ASS_LINK_URL` | ui | — | ASS `web`'s own externally-reachable base URL — the redirect target `handlers_link.go`'s `handleLinkASSStart` (FR1/FR2, issue #2596) carries a freshly minted `WHAGENT_UI_SIGNING_KEY`-signed assertion to (`{WHAGENT_UI_ASS_LINK_URL}/link/whagent?token=...`). Optional, non-fatal-degrade like `WHAGENT_GRANT_*`/`WHAGENT_S3_BUCKET`: left unset, `/grants` never renders the "Link ASS identity" action and `POST /link/ass` answers a plain "not configured" response — never a 500, never a redirect to an empty host. `whagent_net/Tiltfile` defaults this to `http://localhost:8083` (ASS `web`'s own browser-facing port-forward, only reachable when `audience_score_system`'s Tiltfile is also up), overridable via `BUILD_WHAGENT_ENV`/`WHAGENT_UI_ASS_LINK_URL` in a local `.env`, same cross-Tiltfile pattern as `ASS_WHAGENT_UI_JWKS_URL`/`ASS_WHAGENT_UI_ISSUER` above. |
| `WHAGENT_UI_MANMANV2_LINK_URL` | ui | — | The manmanv2 UI's externally-reachable base URL (`UI_PUBLIC_URL` of manmanv2): the redirect target `handleLinkManmanv2Start` carries a `WHAGENT_UI_SIGNING_KEY`-signed assertion to (`{WHAGENT_UI_MANMANV2_LINK_URL}/link/whagent?token=...`). Optional, same degrade as `WHAGENT_UI_ASS_LINK_URL`: unset hides "Link manmanv2 identity" / "Unlink manmanv2 identity" on `/grants` and `POST /link/manmanv2` / `POST /unlink/manmanv2` answer "not configured". Unlink redirects to `{WHAGENT_UI_MANMANV2_LINK_URL}/unlink/whagent?token=...`. The manmanv2 UI must be given this ui's JWKS URL and public URL (`WHAGENT_UI_JWKS_URL`/`WHAGENT_UI_ISSUER` in `manmanv2/ENV.md`). Uses the existing signing key; no new key material. |

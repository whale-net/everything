# whagent-net — Architecture

Design record for `//whagent_net` (WHale AGENT NETwork), the Temporal-backed
AI agent framework. Read [`README.md`](README.md) first for what the domain
is and its status, and `PRODUCT.md` (once published via
`/project-manager:product`) for the vision and load-bearing decisions this
architecture implements.

Origin: GitHub issue #1552 ("Design: MCP server + Temporal agent service for
manmanv2") explored this shape for one domain. This document generalizes it
into a framework that any domain can consume, with manmanv2 demoted to the
first pilot consumer.

## Index

- [Positioning](#positioning)
- [Language and stack](#language-and-stack)
- [Three nouns: session, transcript, context](#three-nouns-session-transcript-context)
- [Component map](#component-map)
- [Transcript storage tiers](#transcript-storage-tiers)
- [Immutable context chain & cold archive (M12)](#immutable-context-chain--cold-archive-m12)
- [Service boundary vs. package boundary](#service-boundary-vs-package-boundary)
- [Activity payload discipline](#activity-payload-discipline)
- [Event bus](#event-bus)
- [Session workflow](#session-workflow)
- [Workflow versioning (NFR1)](#workflow-versioning-nfr1)
- [Domain-owned MCP servers and the tool contract](#domain-owned-mcp-servers-and-the-tool-contract)
- [Guardrails](#guardrails)
- [Embeddable session UI](#embeddable-session-ui)
- [Identity and auth chaining](#identity-and-auth-chaining)
- [Idempotency](#idempotency)
- [Phasing](#phasing)
- [`mcp`'s start_session: two RPCs, one tool (issue #2120)](#mcps-start_session-two-rpcs-one-tool-issue-2120)
- [Open items](#open-items)

## Positioning

whagent-net is the *framework*, not any particular agent. It owns:

- session lifecycle and orchestration (Temporal),
- transcript persistence with hot/cold tiering,
- per-turn context assembly,
- the tool contract that domain-owned MCP servers conform to,
- an embeddable session UI component and a standalone agent UI,
- an MCP surface so agents (and Claude Code) can drive agents.

It does **not** own domain tools. `audience_score_system`'s MCP server
already lives under `audience_score_system/mcp/` and is the first consumer;
a future `manmanv2` server would live under `manmanv2/` (out of scope for
this product — see #1552), and each future domain ships its own. This
keeps whagent-net decoupled from every domain's proto surface and release
cadence; the cost is a shared contract (`//libs/go/whagent`) that every
domain MCP server must satisfy — see
[Domain-owned MCP servers](#domain-owned-mcp-servers-and-the-tool-contract).

Contrast with the field: most agent frameworks are Python and *stateful* —
the agent loop is the process, so a session dies with it. Here the loop is a
Temporal workflow, the transcript lives in a store, and every UI is a
stateless reader. A session survives worker restarts, can be watched from
several UIs at once, and any consuming domain gets those semantics for free.

## Language and stack

**Go throughout**, reusing the repo's hardened libraries:

| Concern | Library | Notes |
|---|---|---|
| Temporal | `//libs/go/temporal` | Bootstrap only (`NewClient`, `NewWorker`, `UpsertSchedule`, config, logger). Workflow precedents exist elsewhere: `tools/app_registry/worker` (release, writeback, outbox) and ASS's `ChannelSyncWorkflow`, with `testsuite` tests. New here: a long-lived signal-per-turn workflow and workflow-code versioning under open runs. |
| S3 | `//libs/go/s3` | Exists. `manmanv2/log-processor/archiver` is a direct Postgres → S3 archiver precedent for `worker`'s archive workflow. |
| Postgres | `//libs/go/db`, `//libs/go/migrate` | Same as `audience_score_system`. |
| RabbitMQ | `//libs/go/rmq`, `//libs/go/htmxsse` | First-party only (`api`, `ui`); hosts never bind. `htmxsse.Hub` + `DefaultAttachFunc` for SSE fan-out; reference implementation `tools/app_registry/ui/main.go` `initializeSSEHub`. |
| Web UI | `//libs/go/htmxbase`, `//libs/go/htmxui`, `//libs/go/htmxauth` | Go + `templ` + htmx + daisyUI, CDN-pinned, no Node — the convention every UI in this repo follows. |
| MCP | `github.com/modelcontextprotocol/go-sdk` | Precedent: `audience_score_system/mcp` (first Go MCP server in the repo, so #1552's "would be the first" note is stale). Auth via `//libs/go/auth`. |
| gRPC auth | `//libs/go/grpcauth` | Verifies Keycloak OIDC (`coreos/go-oidc/v3`; `Claims{Subject, Roles, Audience, ClientID, IsServiceAccount}`; user-token and service-account dial options). `IsServiceAccount` (FR6/#2243) is what `api` derives a session's `subject`/`on_behalf_of` `kind` from — see [Identity](#identity-and-auth-chaining). |
| LLM client | `openai/openai-go` (candidate; architect to verify) | Serving is via **OpenRouter**, which is OpenAI-wire-compatible — the Anthropic SDK does not target it. One client with a base-URL override covers every OpenRouter model; a future second provider is another base URL, not an abstraction layer. |
| Identity | Keycloak (OIDC) | Humans and service accounts alike — see [Identity](#identity-and-auth-chaining). |

## Three nouns: session, transcript, context

#1552 used "context" for all three of these. Separating them is what makes
the API shape obvious:

| Noun | What it is | Mutability | Owner |
|---|---|---|---|
| **Session** | Control-plane record: id, subject (who it runs as), agent definition, model, caps, `parent_session_id`, status (`running` / `awaiting_input` / `done` / `stopped` / `capped` / `failed` / `expired`), Temporal workflow handle | Small, mutable | `api` + Temporal (source of truth for status is the workflow; the `sessions` row mirrors it with compare-and-swap on terminal writes, same as manmanv2 control-api/event-processor) |
| **Transcript** | Append-only event log: user turns, model messages, tool calls, tool results, summaries | Immutable, grows | `session` store package, tiered — see [Transcript storage tiers](#transcript-storage-tiers) |
| **Context** | What the model *sees* at turn N: a projection over the transcript — recent events + summaries + agent definition, fitted to a token budget | Derived, ephemeral, rebuilt every turn | `worker` activity. Never stored; each turn records the event-ID list it was built from so a debug `GetTurnContext` can be added later without a schema change |

Programmatic integrators need `GetSession` (is it done? waiting on me?),
`ReadTranscript` (what happened), and `SendTurn`. They do not need context.

**Pinned context.** A session may carry caller-supplied `pinned_context`
(max 32,000 UTF-8 bytes), stored with the session row and immutable (LB5);
it is never a transcript event. What the model saw on turn N is the
definition system prompt + the session's pinned context + the events listed
in that turn's `turn_context.event_ids` (LB1). The system prompt and pinned
context are charged against the context token budget in both search and
bulk modes, so they reduce kept history. Reads expose only presence and byte
count unless `include_pinned_context` is set on `GetSession`.

## Component map

| Component | Kind | Role |
|---|---|---|
| `whagent_net/session` | Go package + migrations | Store: `sessions`, `transcript_events` (append-only — explicitly **not** SCD2), `context_record`/`context_archive` (immutable context chain and sibling cold archive), idempotency ledger, agent definition assignment (SCD2, `valid_from`/`valid_to`). Publishes every committed event to the `whagent/events` exchange. Transparent S3 hydration on cold reads; shared bounded in-process `CachingContextStore` over context records. |
| `whagent_net/api` | gRPC service, `external-api` | Session service facade: `StartSession`, `SendTurn`, `StopSession`, `GetSession`, `ListSessions`, `ReadTranscript`, `StreamEvents` (FR5/C17, issue #2239), and the read-only `GetContext` Context API — a server-streaming bridge over the exchange so programmatic clients never need RabbitMQ credentials. Writes signal the Temporal workflow; reads go to `session` directly. Mirrors `manmanv2/control-api`. |
| `whagent_net/worker` | Temporal worker, `worker` | `SessionWorkflow` (one per session, long-lived, signal-per-turn) + activities: resolve agent definition → build context → LLM call → dispatch tool calls to domain MCP servers → commit turn → publish. Imports `session` directly. Also hosts `ArchiveWorkflow` (FR7/C18, `worker/archive.go`): a Temporal Schedule (`ArchiveScheduleID`, interval `WHAGENT_ARCHIVE_INTERVAL`) fires a `RunArchiveBatch` activity that moves a terminal session's transcript from Postgres to S3 once past TTL and trims the hot-tier rows, leaving an index row with the S3 pointer — no separate deployable, since Temporal already is this repo's scheduled-job engine (`//libs/go/temporal`'s `UpsertSchedule`, the same mechanism `audience_score_system/worker/sync` uses for `ChannelSyncWorkflow`). Selection is a poll of `sessions`/`transcript_archive` on the schedule's own cadence, not a consumer of `whagent/events` — a session's terminal transition is a row write (`sessions.updated_at`), not something archival needs a bus message to discover. Registered only when `WHAGENT_S3_BUCKET` is set; unset, `worker` runs `SessionWorkflow` with no archive schedule at all. |
| `whagent_net/mcp` | MCP server, `external-api` | `start_session`, `send_turn`, `get_session`, `read_transcript` over `api`. Phase-1 test surface (Claude Code drives it directly) and, later, how agents spawn agents. Same `web` + `mcp` sibling shape as `audience_score_system`. |
| `whagent_net/embed` | Go package | The shareable orb: a `templ` chat surface (transcript, turn composer) + `embed.Mount(mux, apiClient, opts)` registering fragment and stream routes under a host-chosen prefix + a persona-mapping hook. Reads and streams go through `api` only; no broker connection. Replies render via `embed/render` (inert). Cross-app primitives only, per `libs/go/htmxui`'s rule. |
| `whagent_net/conversation` | Go package | Client a host imports for one private conversation per signed-in user. The host owns conversation storage, before-send hook, usage limits and identity linkage; the client calls `api` only. See [Embeddable session UI](#embeddable-session-ui). |
| `whagent_net/ui` | Web UI, `external-api` | Standalone agent UI: `/` is the dashboard (today's UTC sessions and turns per agent, total cost today; backed by `GetDashboardSummary`), `/cost` the usage/cost page (grouping controls, totals, estimated-cost flags; UTC-day buckets), `/sessions` the session list, session view, "run an agent" form, view any session. `htmxui.Shell` + `embed` + an `htmxsse.Hub` on `whagent/events`. First consumer of `embed`; first *clean* `htmxui` adopter. |
| `whagent_net/migrate` | Job | Applies `session` migrations, then (up/default path only, never `-down`) registers the agents in the embedded `config/agents.yaml` via `migrate/register`: an `agent_definition` is inserted only when its `agent_id` has no row at all, so a retired agent stays retired (single `INSERT ... WHERE NOT EXISTS ... ON CONFLICT DO NOTHING` against `idx_agent_definition_current`, so concurrent runs leave one row), and `model_definition` rows only when the name is absent. Existing rows are never updated from yaml; changes go through `UpdateAgent` and `RetireAgent`. A session pins `agent_definition.id` (via `session_agent.agent_definition_id`) and is resolved by id; superseded rows stay readable by id. |
| `whagent_net/config` | Go package | Documents the `agent_definition` row shape (`agents.yaml` + `Load`/`Validate`) — LB5/NFR6: `agent_definition` stays a real, versioned table, never a config-lookup shortcut. `whagent_net/api/main.go` is the only production caller of `Load`, for `RequiredRoles`/`DevRoles`. Also documents the `model_definitions` shape (below), decoded via the same `Load`. |
| `agent_definition` SCD2 | Table | `agent_definition` is SCD2 (`valid_from`/`valid_to`, partial unique index `idx_agent_definition_current` on `agent_id` where `valid_to IS NULL`); `session_agent` and `turn_usage` carry `agent_definition_id` (migration 017). |
| `model_definition` | Table (`whagent_net/session`) | A named, reusable model id + OpenRouter provider-routing preference bundle (`session.ModelDefinition`/`ProviderPreferences`) an `agent_definition` row may reference (`model_definition_id`) instead of naming a model directly — exactly one of `agent_definition.model` / `model_definition_id` is set (migration 006's CHECK constraint). Documented by `agents.yaml`'s `model_definitions` the same way `agent_definition` is (created by the migrate job only when the name is absent), but NOT versioned/SCD2 itself — see `session/modeldef.go`'s `ModelDefinitionStore` doc comment for why. This is what "target specific providers"/quantization/etc. per agent is configured through, not an env var. |
| `whagent_net/llm` | Go package | The OpenRouter model client (issue #2112): a single OpenAI-wire `Client` pointed at OpenRouter's base URL, `Catalog` (FR5's "does the provider serve this model" gate, cached), and per-turn cost accounting (`cost.go`/`pricing.go`, FR7/LB6). One LLM provider, one client — see [Open items](#open-items) "Provider abstraction"; `Request.Provider` (OpenRouter's own upstream-provider routing, resolved from `model_definition` above) does not revisit that non-goal. Each model call sends the whagent session id as `x-session-id`, so OpenRouter groups a session's calls and routes them to the same prompt cache. |
| `//libs/go/whagent` | Go package | Tool contract for domain-owned MCP servers: idempotency-key field, persona claim shape, agent definition registration format. |

## Transcript storage tiers

RabbitMQ is a bus, not a database — classic queues are consume-once and
neither classic queues nor streams are queryable by session. So:

| Tier | Store | Role |
|---|---|---|
| **Bus** | RabbitMQ exchange `whagent/events` | Every transcript event, published on commit. First-party consumers only, each binding its own TTL'd queue: `ui`'s SSE hub, `api`'s shared `StreamEvents` queue, metrics. Host apps and other programmatic clients never bind to it; they read through `api`. Never the system of record — `worker`'s archive workflow does not consume it either (see the component map above). |
| **Hot** | Postgres `transcript_event` | Append-only. Serves `ReadTranscript` and the worker's context build. Retention = TTL. |
| **Cold** | S3 `sessions/{session_id}.jsonl.gz` | Written by `worker`'s `ArchiveWorkflow`/`RunArchiveBatch` once a session is terminal and past TTL; hot-tier bodies trimmed, index row (`transcript_archive`) keeps the pointer. `ReadTranscript` hydrates from S3 transparently. |

Postgres is the queryable tier because it already exists in every domain;
adding a second query engine for transcripts is not justified at this scale.

### Cold-object contract (FR8/FR7, issue #2240)

This is the interop contract between `session`'s tier-transparent reader
(issue #2240) and `worker`'s `ArchiveWorkflow`/`RunArchiveBatch` (FR7,
issue #2244, `worker/archive.go`): both agree on the exact object shape
without either owning the other's code.

- **Index row:** `transcript_archive` (migration 002), one row per archived
  session — `session_id` (PK, `REFERENCES sessions`), `s3_bucket`, `s3_key`,
  `event_count`/`min_seq`/`max_seq` (let a reader sanity-check what it
  downloads without opening it), `archived_at`, and `hot_trimmed_at`
  (`NULL` until `RunArchiveBatch` trims the session's hot rows).
  Append-only-ish, like `transcript_event` —
  explicitly **not** SCD2 (a session is archived at most once;
  `hot_trimmed_at` is the one field ever revised after insert). A row
  existing here is itself the "hydrate from S3" signal — readers never
  consult `hot_trimmed_at` to decide whether to hydrate.
- **Object key:** `sessions/{session_id}.jsonl.gz`.
- **Object body:** gzip-compressed JSON Lines, one `whagent_net/events.Event`
  per line (`event_id`, `session_id`, `seq`, `turn`, `type`, `payload`,
  `committed_at` — LB1's single record definition, the same JSON shape as
  the Postgres row and the bus message), in ascending `seq`, covering
  exactly `[min_seq, max_seq]` with `event_count` lines. Never summarized,
  reshaped, or dropped (LB1) — the cold copy is byte-for-byte the same
  events the hot tier held, not a derived digest.
- **Read-side merge:** `TranscriptStore.Read` (`session/transcript.go`)
  serves from `transcript_event` first; when the requested range is not
  fully satisfied from hot rows and a `transcript_archive` row exists, it
  hydrates the object via `//libs/go/s3`, decodes it, and merges hot +
  cold in ascending `seq` with hot rows winning on a duplicate `seq` (the
  same event committed to both tiers is emitted once, never twice). No
  archive row and no hot rows is an empty result, not an error; an archive
  row whose object is missing is an `Internal` error (ERROR-level log),
  never a silently truncated transcript.

## Immutable context chain & cold archive (M12)

`session` also owns an immutable, linked context chain: `context_record`
(migration 029) is append-only, with no update/delete API anywhere in
`session.ContextStore`. `PutRecord` stores a verbatim payload byte-for-byte
with its `byte_size` and `sha256` under a time-ordered UUIDv7, and links to
prior context through at most one mode — a single `parent_head_id` or an
explicit `explicit_ref_ids` list (enforced by a CHECK constraint). Reads
expose the two lookup shapes the Context API serves: `GetRecordsByIDs`
preserves first-seen request order, collapses duplicate IDs, and reports
every missing ID via `ErrContextNotFound`; `ResolveHeadChain` walks parent
links iteratively oldest-first within `ChainLimits` (defaults
`WHAGENT_CONTEXT_CHAIN_MAX_HOPS` = 1024, `WHAGENT_CONTEXT_CHAIN_MAX_BYTES` =
32 MiB), returning `ErrContextCycle`, `ErrContextMissingLink`, or
`ErrContextChainLimitExceeded`.

- **Cold context archive.** `context_archive` is a separate index table
  from `transcript_archive` and its object is the sibling key
  `sessions/{session_id}/context.jsonl.gz` — the transcript cold object
  `sessions/{session_id}.jsonl.gz` is never touched (LB1). The object is
  gzipped JSON Lines in the same record shape with verbatim payload bytes
  (`EncodeContextArchive`/`DecodeContextArchive`). `RunArchiveBatch`
  archives context rows after the transcript with the same crash-safe
  ordering: upload, verify the uploaded object round-trips, commit the
  `context_archive` row, then `TrimHot` and `MarkHotTrimmed`.
  `TrimHot` refuses without a committed index row
  (`ErrNoContextArchiveIndex`). `GetRecordsByIDs`/`ResolveHeadChain`
  hydrate missing hot rows transparently from the cold object.
- **Shared in-process cache.** `CachingContextStore` wraps any
  `ContextStore` with the bounded LRU `ContextCache` (record-count and
  byte-count bounds; records larger than the byte bound bypass the
  cache). `api` and `worker` each build one from
  `LoadContextCacheConfigFromEnv`; writes write through and misses
  populate it. A fully warm bulk read performs zero DB/S3 calls.
  `WHAGENT_CONTEXT_CACHE_MAX_RECORDS`, `WHAGENT_CONTEXT_CACHE_MAX_BYTES`,
  `WHAGENT_CONTEXT_CHAIN_MAX_HOPS`, and `WHAGENT_CONTEXT_CHAIN_MAX_BYTES`
  are documented in ENV.md.
- **Read-only gRPC Context API.** `SessionService.GetContext` serves
  `ContextRecord`s for one session. `GetContextRequest` has a `oneof
  lookup` with two modes: an ordered `explicit_ids` list (duplicates
  collapsed, first-seen order preserved) or a single `head_id` whose
  parent chain is resolved oldest-first. There are no Create/Update/Delete
  context RPCs. Authorization matches `GetSession`/`ReadTranscript`: any
  authenticated caller may read any session. Errors map cleanly:
  `NOT_FOUND` lists every missing ID, `INVALID_ARGUMENT` covers bad UUIDs
  and neither/both lookup modes, `FAILED_PRECONDITION` covers a cycle or
  missing chain link, and `RESOURCE_EXHAUSTED` covers a hop/byte limit.
- **Compact workflow references.** Gated behind the
  `session-workflow-context-chain` `workflow.GetVersion` change ID,
  `BuildContext` stores the turn's ordered event-ID list in an immutable
  `turn.context` record and returns only `ContextHeadID` (and `DefinitionID`)
  to workflow history; `CallModel`/`CommitTurn` expand it inside the
  activity through `ContextStore`. Pre-v1 replays keep the old
  `EventIDs`/`Definition` payload shape. `run_python` expands
  `input_context_ids` against `ContextStore` only under the
  `session-workflow-run-python-context-refs` gate, mounting each record
  read-only at `/in/context/<id>`.
- **Structured artifact context.** Under the same context-chain gate,
  `BuildContext` writes one immutable `artifact.reference` record per
  session artifact and links those IDs from the `turn.context` head's
  `explicit_ref_ids`. `CallModel` resolves them and inserts one
  deterministic RoleSystem entry per artifact after the static system
  prefix, so the prefix stays stable as artifacts accumulate and there is
  no 50-row truncation ceiling. Tool-result event payloads use the uniform
  plural `artifacts` list; `DispatchTool`/`run_python` link each artifact
  back via `session_artifacts.event_id` (`LinkArtifactsToEvent`), and
  `ListArtifactsByEventID` answers the inverse navigation. Legacy singular
  `artifact` payloads still decode into the plural list on read, while new
  writes never emit the singular field.

## Service boundary vs. package boundary

The **service boundary is the gRPC API** in `api`: that is what `ui`, `mcp`,
`embed` hosts, other domains, and programmatic integrators talk to.
**Internally, `api` and `worker` share `session` as a Go package** — no
network hop on the hot path. This is the same shape as manmanv2's
`control-api` + `event-processor` sharing one database with compare-and-swap
on status transitions. #1552's motivation for a separate context service
(keep Temporal history small) is satisfied by activities passing event IDs
rather than transcript bodies; it does not require a process boundary.

If a non-Go consumer ever needs direct transcript access, `session` is the
seam to promote to a service.

## Activity payload discipline

Temporal permanently records both an activity's input (`ActivityTaskScheduled`)
and its result (`ActivityTaskCompleted`) into workflow history. For
`SessionWorkflow` — long-lived, signal-per-turn, with a turn's own inner tool
loop able to call the model (and rebuild context) several times (see
[Session workflow](#session-workflow) step 4) — anything large crossing that
boundary is duplicated into history once per crossing, not once per turn.
The rule: **an activity crossing the workflow boundary carries references
(IDs, small structs), never the bodies those references resolve to; the body
is re-read or resolved inside the next activity, which is invisible to
workflow history.**

Two concrete applications:

- **Transcript context.** `BuildContext`'s result is never the assembled
  message bodies: pre-context-chain runs returned `EventIDs []uuid.UUID`,
  and M12's `context-chain` version replaces that list with a single
  immutable context record `ContextHeadID` plus `DefinitionID`. `CallModel`
  re-reads the event rows from `session.TranscriptStore.ReadByIDs` itself
  after expanding the head inside the activity. This was the original
  motivation the [Service boundary vs. package
  boundary](#service-boundary-vs-package-boundary) section's `#1552`
  reference describes.
- **Tool catalog.** `ListToolDefinitions` resolves the full tool list (JSON
  schemas included) once per turn. Forwarding that result directly into
  `CallModelInput.Tools` (and, for a search-mode turn's budget accounting,
  `BuildContextInput.Tools`) would duplicate it into workflow history on
  every turn AND on every tool-loop iteration a turn's own loop runs — up to
  several times per turn. Instead, `ListToolDefinitions` persists the list
  to a `turn_tool_defs` row (`session.TranscriptStore.SaveTurnToolDefs`,
  keyed on `(session_id, turn)`, the same shape as `turn_context`) and
  returns nothing; both `CallModel` and `BuildContext` (for a search-mode
  turn) re-read it via `ReadTurnToolDefs`/`readTurnToolDefs` using the
  `SessionID`/`Turn` they already carry. No new activity-call sequence, no
  `workflow.GetVersion` gate needed — only the content of already-scheduled
  activities' input/internal logic changed, not the set, order, or count of
  activities `processTurn` issues.
- **Session artifacts and `run_python` (M11).** Raw artifact bytes never
  cross the Temporal workflow boundary. `DispatchTool` persists offloaded
  tool-result bodies directly to S3 (`session_artifacts`) and returns only a
  bounded preview (`ToolResultPreviewBytes = 512`) plus a small
  `ToolResultArtifactRef` (`artifact_id`, `virtual_path`, `size_bytes`,
  `content_type`). Likewise, `RunPythonInput` carries only
  `InputArtifactIDs []uuid.UUID`, `IdempotencyKey`, `CallID`, and the
  model's `RawArguments`/`Code` — never staged file contents. Inside the
  `RunPython` activity, input bytes are fetched from S3, staged in the
  Monty virtual filesystem, output files written to `/out/...` are uploaded
  back to S3, and `RunPythonResult` returns only capped stdout/value
  (`DefaultRunPythonMaxStdoutBytes = 16 KiB`) plus `RunPythonArtifactRef`
  metadata (`artifact_id`, `virtual_path`, `content_type`, `size_bytes`,
  `sha256`).

## Event bus

`whagent/events` is a topic exchange. Routing key `session.{id}.{event_type}`.
Payloads are the same event records committed to `transcript_events`
(full-state, not deltas — matching `htmxsse`'s fragment-swap model). The
worker publishes *after* commit, from the activity, so a retry can
re-publish but never publish an uncommitted event; consumers must tolerate
duplicates (event IDs are stable).

Host apps never bind to `whagent/events`, never declare a queue on it and
hold no broker credentials. A host follows a session through
`api.StreamEvents` (live previews of an in-flight turn go through `api`'s
preview surface), under the transcript read rules, private sessions
included.

`api`'s `StreamEvents` RPC (FR5/C17, issue #2239) is a programmatic
consumer of this same exchange: at startup `api` declares the exchange and
binds one shared, per-process ephemeral queue to it (`"#"`, mirroring
`tools/app_registry/ui/main.go`'s `initializeSSEHub` attach shape) — never
a queue per stream, so no client of the RPC ever needs its own broker
connection or credentials. A `StreamEvents` call backfills from
`session.TranscriptStore.Read` starting at the request's `from_seq`, then
tails the shared queue's deliveries filtered to that session's routing
keys, emitting strictly in `seq` order and deduplicating on `event_id`
(NFR4/LB1) across the backfill/tail handoff the same way a polling
`ReadTranscript` client's `next_from_seq` cursor does, just pushed instead
of polled.

## Session workflow

One `SessionWorkflow` per session, started by `api.StartSession` with
workflow ID = session ID. Turns arrive as signals (`SendTurn`); the workflow
never returns between turns. Per turn:

1. Activity: resolve the session's *current* agent definition (never cached in
   workflow history — sessions are long-lived and agent definitions drift).
2. Activity: build context (event-ID list + summaries, budgeted).
3. Activity: LLM call.
4. While the model's response carries tool calls: dispatch each one to the
   agent definition's MCP server(s), carrying the idempotency key and
   persona claim, commit an intermediate assistant-message event, rebuild
   context, and call the model again — until a response carries no more
   tool calls, or the agent definition's `max_tool_iterations` is reached
   (default 10; see [Guardrails](#guardrails)), in which case the turn ends
   `capped` instead of looping without bound. A caller of `SendTurn` never
   drives this inner loop itself — one signalled turn can make several
   model calls before it returns.
5. Activity: commit the turn's final response to `session`. Every response's
   usage is already in the turn's one `turn_usage` row (recorded on arrival,
   see Guardrails); only a response whose record write failed is added here.
   Publish to the bus.
6. Workflow updates status (`awaiting_input` / `done`), records the turn's
   context event-ID list.

**Idle timeout.** The effective idle timeout (override > definition >
`WHAGENT_DEFAULT_IDLE_TIMEOUT`) is resolved once per session by an activity
(`ResolveIdleTimeout`) and reaches the workflow as a recorded result, never
via an env or DB read in workflow code. The idle clock is a workflow timer
armed on entering `awaiting_input` and cancelled when a turn starts.

**Tool-loop commit order vs. the wire protocol.** Step 4 dispatches a
response's tool calls and commits the `assistant_message` carrying them
*afterwards*, so one iteration's transcript segment is seq-ordered
`tool_call:N … tool_result:N … assistant_message:I(tool_calls=[N…])`. The
OpenAI wire protocol requires the opposite: a `tool` message must answer a
tool call in a *preceding* assistant message. Rendered in raw seq order a
turn's context is therefore a hard 400 on every model call after its first
tool use, and the malformed events persist in the transcript, poisoning
every later turn. This went unnoticed only because the model used in dev
tolerated it.

The repair lives in the projection, not the transcript:
`worker/context.go`'s `eventsToMessages` runs `hoistAssistantToolCalls`,
moving an assistant message ahead of the run of results it answers (and
nothing else). Context is by definition "a projection over the transcript
… derived, ephemeral, rebuilt every turn", so protocol validity belongs
there; doing it in the projection also repairs sessions *already* stored
in the broken order rather than only new ones, with no
`workflow.GetVersion` gate and no event-schema change. The reordering is a
pure function of the transcript, so already-rendered messages keep their
relative order as a session grows and the prompt-cache prefix survives
(`worker/context_test.go`'s `…RendersPriorTurnsAsAnUnchangedPrefix`).

**Activity timeouts.** `workflow.go`'s `defaultActivityOptions` (2-minute
`StartToCloseTimeout`, 5 attempts) is sized for the store-backed
activities, which are Postgres reads and writes. `CallModel` overrides it
with `callModelActivityOptions` (5 minutes, 3 attempts): an LLM completion
is bounded by neither a database nor our latency budget, and the 2-minute
default was measurably wrong — dev model calls ran 95s, 96s, 99s, 89s and
150s, each either brushing or crossing the ceiling, with the 150s one
completing only because Temporal retried it. Note the cost consequence: a
timed-out attempt records `PromptTokens: 0`, so a retry the provider
*billed* is invisible to the cost cap. `callModelActivityOptions` reduces
that exposure; it does not eliminate it.

**Idle timeout precedence.** A session's effective idle timeout is its
`StartSession` override (`idle_timeout_override`) if set, else its agent
definition's `idle_timeout`, else the platform default
`WHAGENT_DEFAULT_IDLE_TIMEOUT`. `api` resolves it once at StartSession and
pins it in workflow history; the agent definition is never mutated.

**Idle clock and expiry.** Entering `awaiting_input` arms a workflow timer
for the session's effective idle timeout, resolved once at run start by
`ResolveIdleTimeout` and recorded in history (replay never re-reads config).
A `SendTurn` or `Stop` selected in that wait cancels the timer; no timer runs
during `runTurn`, so a long turn is never interrupted or counted as idle, and
a completed turn re-arms a fresh full timeout. When the timer fires first the
workflow writes `expired` with a `status_change:expired` event carrying
`reason: idle_timeout`, then returns. Races with `Stop` or `SendTurn` are
decided by workflow event order, and the status CAS never overwrites a
terminal status. Pre-change sessions parked in `awaiting_input` get the clock
from the one-time `ArmIdleTimer` sweep (`worker/idle_sweep.go`).

Bounded tasks (~100 turns) are the target; Continue-As-New is deferred
until that assumption changes. `parent_session_id` is set from day one so a
session started via `mcp` by another session is an ordinary session.

**Deploy note: pre-deploy `awaiting_input` sessions.** A run parked in
`awaiting_input` on code from before the idle-expiry change has no idle
clock. On every worker startup, `worker/idle_sweep.go`'s `RunIdleSweep`
lists `awaiting_input` sessions and sends each an `ArmIdleTimer` signal
carrying its resolved effective timeout. The workflow arms the clock from
the signal's arrival; repeat sweeps are no-ops, so a clock is never
extended. Sessions already on the new path ignore the signal. Logs: per
session failures at WARNING, a summary at INFO (`idle sweep finished`).
To re-run it, restart the `worker` process.

**Web search.** When the agent definition has `web_search` on, every
`CallModel` of a turn carries `CallModelInput.WebSearch` (max searches per
model call, `web_search_max_searches`). The provider runs the searches inside
that one call, so there is no tool dispatch, transcript `tool_call` or new
workflow command for them, and a definition with no `tool_set` can search.
`llm` sends OpenRouter's `openrouter:web_search` server tool alongside any
function tools, pinned to a non-native engine so the limit is enforced for
every model; engine, result count and context size are platform constants in
`llm/client.go`. Cited pages are stored on the assistant message's payload as
`"sources": [{"url","title"}]` (deduplicated by URL, omitted when empty), on
both `assistant_message` and `assistant_message:<iteration>` events. Sources
are never replayed to the model or charged to the context budget. The
provider-reported search count is `llm.UsageReport.WebSearchRequests` (nil
when not reported).

**Response contracts.** An agent definition revision may pin an optional
response schema and attempt limit (`agent_definition.response_settings`);
sessions keep the settings of their pinned revision. Each `SendTurnRequest`
may carry a one-turn `response_override` (inherit, replace, or disable, plus
an optional 1–10 attempt limit); omission inherits the pinned settings and no
override persists into later turns. Invalid overrides are rejected by `api`
before signalling, and the workflow resolves the effective contract with
`responsecontract.Resolve` before any model call.

With an effective schema, `CallModel` adds the contract to the model context
before its first answer and requests `llm.ResponseModeBuffered` so no candidate
content can stream. The first-pass tool loop is unchanged and its responses
are tool progress, not candidates; only a response with no tool calls counts
as an answer candidate. Validation is local and provider-independent
(`responsecontract.ValidateCandidate`): it accepts exactly one strict JSON
value, rejects prose/fences/duplicate keys/non-JSON numbers, and returns only
a safe path and reason. Rejected candidates and offending values stay inside
the activity invocation — never in Temporal history, transcript events,
errors, logs or traces. After an invalid candidate with attempts remaining,
the activity records a safe `response_progress:<attempt>` event and asks the
provider for a correction using only the failing path and reason, with all
tools (including built-ins such as web search) disabled. Every attempt is
charged against the original turn's cost cap and activity deadline;
provider, cancellation and budget outcomes keep their existing failure
categories rather than becoming schema retries.

The terminal outcome is committed once through the response event contract:
an accepted answer is one `assistant_message` carrying the validated JSON
with embedded `response_outcome` metadata; exhaustion writes one
`response_outcome` failure event with code `response_validation_exhausted`,
attempt counts, limit and safe path/reason, and no assistant answer. Usage
from every attempt is folded into the turn's single `turn_usage` row. An
override with no effective schema preserves ordinary text streaming behavior.

## Workflow versioning (NFR1)

`SessionWorkflow` is long-lived and signal-per-turn (unlike every other
in-repo workflow, which is one-shot or scheduled -- "Language and stack"
above), so it is the first workflow in this repo that can have open runs
spanning a worker deploy that changes its own code. Every behavior-changing
edit to `SessionWorkflow` or `processTurn`'s control flow must go through
`workflow.GetVersion`, from the first one onward, so a run already open
across that deploy keeps replaying its recorded history correctly instead
of hitting a non-determinism error.

Convention (established in `whagent_net/worker/workflow.go`, issue #2114):
one change ID per behavior-changing edit, named
`session-workflow-<short-slug>`, added at the exact point the new branch
diverges from old behavior:

```go
v := workflow.GetVersion(ctx, "session-workflow-<slug>", workflow.DefaultVersion, 1)
if v >= 1 {
    // new behavior
} else {
    // old behavior, preserved for any run already open when this change deployed
}
```

`workflow.go`'s `updateSessionStatus` (change ID
`session-workflow-status-transitions`, issue #2114) was the first real
usage: the Scaffold-phase loop never wrote `sessions.status` at all, so
Implementation phase's addition of that write was a genuine new branch,
not just documentation. Issue #2119 (`session-workflow-cap-enforcement`)
added the turn/cost cap checks and failure-classification path. Issue
#2121 (`session-workflow-tool-dispatch`) added the `ActivityListToolDefinitions`
call ahead of the model call and the per-tool-call `ActivityDispatchTool`
loop after it — the tool-dispatch step `processTurn` had left a no-op hook
since #2114. "Add the inner tool loop" (`session-workflow-tool-loop`)
replaced that single dispatch-once pass with the bounded loop back to the
model [Session workflow](#session-workflow) step 4 describes. Issue #2669
(`session-workflow-tool-search-loading`, M4/#2602) added the
`ActivityUnlockedTools` call ahead of `ActivityListToolDefinitions`, gated
so it only ever runs for a `search`-mode agent definition — see
"Search-based tool loading" in
[Domain-owned MCP servers and the tool contract](#domain-owned-mcp-servers-and-the-tool-contract)
above. `session-workflow-code-execution` (M11) gates offering and dispatching
the built-in `run_python` tool and passing `code_execution` /
`tool_result_offload_mode` context guidance.
`session-workflow-context-chain` (M12) gates compact context references
(`ContextHeadID`/`DefinitionID`) in activity inputs/results instead of full
event-ID lists and `session-workflow-run-python-context-refs` gates
`input_context_ids` expansion in `run_python`. `session-workflow-response-contract`
gates response contract resolution, buffered enforced calls, progress/outcome
commits and correction cap handling. Every later task that changes
`SessionWorkflow`/`processTurn`'s control flow inherits this convention
rather than reinventing it.

## Domain-owned MCP servers and the tool contract

An **agent definition** is a named, role-shaped tool set: a list of MCP endpoints plus
allowed tool names (v1: static, config- or table-driven; e.g. manmanv2's
`/mcp/readonly` vs `/mcp/ops`). Agent definitions are assigned to sessions with SCD2
history so a session's tool set can be tightened or widened mid-flight and
the change is auditable.

`//libs/go/whagent` defines what a domain MCP server must accept to be
usable from an agent definition:

- the idempotency-key field for any tool that mutates state,
- the persona claim shape (see [Identity](#identity-and-auth-chaining)),
- the agent definition-registration format the domain publishes.

**Tool selection** — an agent definition names which of a server's tools an agent may
see, so an agent can be focused. This is the intersection of two filters: the
MCP server side (the server exposes a pre-filtered tool list at the agent
definition's endpoint, e.g. `/mcp/research`) and, when a `tool_set` entry's
`allowed_tools` is non-empty, whagent-side narrowing (C22) enforced by
`whagent_net/worker/tools`' `ListToolDefinitions` (what the model is offered)
and `Dispatch`'s `resolveTarget` (what is actually callable) — the same
allowlist check in both places, so a server-exposed-but-not-allowed tool is
never offered to the model and never dispatchable even if requested anyway.
An empty/nil `allowed_tools` means "whatever the server exposes," matching
the M1 default of relying entirely on the server-side pre-filtered endpoint.
`allowed_tools` is manually authored today (`agents.yaml`'s `tool_set`
entries, or a direct `agent_definition.tool_set` row edit); a UI for
selecting/searching tools to populate it is a later capability (open item
below).

First consumer: `audience_score_system/mcp` (exists; research tools are the
embedded-agent target). `manmanv2` is out of scope for this product — it
would need the `ControlClient` extraction described in #1552 first.

**Search-based tool loading (M4, root plan #2602)** — an agent definition's
`tool_loading_mode` column (`bulk` — the default/zero value, or `search`)
picks between two shapes for a turn's `Tools`:

- `bulk` (or unset): unchanged from the description above — every turn
  offers the definition's full post-`allowed_tools` candidate set.
- `search`: turn 1 offers exactly one tool, the reserved `search_tools`
  meta-tool (`whagent_net/worker/tools/search.go`) — a natural-language
  query the model can call to unlock real tools from the candidate set. A
  later turn offers `search_tools` plus every name unlocked by a
  `search_tools` call so far (FR6, "sticky" — once unlocked, a tool stays
  offered for the rest of the session; the read side derives this list from
  the session's whole transcript, not a mutable counter, the same
  never-a-separately-mutated-counter discipline [Guardrails](#guardrails)
  uses for cost). Unlocking never widens what `allowed_tools` permits: a
  name unlocked on an earlier turn that no longer matches the current
  candidate set (`allowed_tools` narrowed since) is silently dropped from
  `Tools`, never offered, and never an error.

`Tools`' render order is pinned — `search_tools` first, then unlocked names
in unlock order — and never re-sorted or re-filtered by later state. This is
a prompt-caching prefix-stability concern: `tools` is byte-stable across
every turn of a session, so any reordering of that block invalidates the
request's cache (`cache_read_input_tokens` silently drops to zero). (The
block is *not* rendered first in the request body — openai-go's encoder
emits `messages` ahead of `tools` — but stability of the `tools` array is
the property that matters, and is what is pinned here.) The same concern
governs the context projection: a turn's already-rendered messages must
keep their exact relative order as the session grows, which is why
`worker/context.go`'s `hoistAssistantToolCalls` repairs the tool-loop
commit order by a deterministic projection rule rather than re-deriving it
per turn, and why `fitToBudget` returns a contiguous newest-suffix (a
stable prefix until a trim is forced). M4 does not implement caching
itself; it only avoids foreclosing it.
A model-issued `search_tools` call is answered entirely in-process
(`whagent_net/worker.Activities.SearchTools`, `activities.go`) — it is never
dispatched to a domain server, so it never appears as an `mcp.ClientSession.
CallTool` invocation against any configured server, and never mints a
credential beyond what resolving the candidate pool itself requires. The
match runs against the same allowed-tools-narrowed candidate pool
`ListToolDefinitions` builds `Tools` from (`tools.Candidates`, factored out
of `listdefs.go`) via case-insensitive keyword matching on name or
description: the query is split on whitespace, words shorter than 3
characters are dropped (a bare "a"/"to" substring-matches nearly everything,
which is as useless as matching nothing), and a candidate matches if any
remaining word is a substring of its name or description (`tools.Match` —
no embeddings, no ranking, out of scope for M4). Matching the query as one
whole-string substring, rather than per word, was tried first and matched
almost nothing in practice — a natural-language query essentially never
appears verbatim inside a short tool name or description.
`processTurn`'s tool-dispatch loop (`workflow.go`) recognizes the call
by name and search-mode status and routes it to `ActivitySearchTools`
instead of `ActivityDispatchTool`; a `search_tools` call arriving in a
bulk-mode session is not special-cased and falls through to the ordinary
dispatch path, where it fails with "no configured server exposes this
tool" (correct — `search_tools` is never offered in bulk mode and no domain
server may expose it, FR8's global reservation).

Answering the call still produces the ordinary `tool_call:<idx>`/
`tool_result:<idx>` transcript event pair every dispatched tool call
produces — indistinguishable in shape, so `eventsToMessages`' assistant-
message-then-tool-result pairing requirement holds the same way — with the
`tool_result` payload naming every matched tool. In addition to, never
instead of, that pair, the call also commits a `tool_unlock:<idx>` event
(FR5/FR6) carrying the matched names and the query, even when nothing
matched — the search happened, so the transcript says so, and this is the
event `UnlockedTools` reads back into the next turn's sticky-unlocked set.
A malformed or absent `query` argument is answered as an ordinary
`IsError: true` tool result, not a session failure — the same "isError is
not a whagent-net failure" boundary `whagent_net/worker/tools/dispatch.go`
documents for a domain server's own results.

**Session artifacts and sandboxed code execution (M11, C40/C41).** Tool
results and generated files are stored in S3 via `//libs/go/s3` under the
session prefix and indexed in `session_artifacts`
(`whagent_net/session/artifacts.go`, migration `025_session_artifacts`),
leaving only small ID/metadata records in transcript events and Temporal
workflow history (see [Activity payload discipline](#activity-payload-discipline)).

- **Tool result offloading (`tool_result_offload_mode`).** Each
  `agent_definition` chooses `threshold` (default: offload when the raw
  body exceeds `WHAGENT_TOOL_RESULT_OFFLOAD_BYTES`, default 20,000 bytes;
  `0` disables threshold offloading), `always` (offload every tool result
  when S3 is configured), or `off` (keep all results inline). When offloaded
  in `whagent_net/worker/tools/dispatch.go`, the full body is written to S3
  via `session.ArtifactStore.PutArtifact`, and the committed `tool_result`
  event holds only a 512-byte preview (`ToolResultPreviewBytes`) plus
  `ToolResultArtifactRef`. When `WHAGENT_S3_BUCKET` is unset, offloading
  degrades gracefully to inline results.
- **Built-in `run_python` tool and Monty `OsCall` flow.** When an agent
  definition has `code_execution: true` (default on as of migration
  `028_agent_definition_code_execution_default_true`, which superseded
  migration `027`'s `false` default; set `false` to opt out),
  `SessionWorkflow` exposes the reserved `run_python` tool
  (`whagent_net/worker/tools/run_python.go`, instructing callers to use
  `pathlib.Path` because built-in `open()` is rejected by `VirtualFS`) and
  reserved `run_python` tool (`whagent_net/worker/tools/run_python.go`) and
  routes its calls to `ActivityRunPython` (`whagent_net/worker/run_python.go`)
  behind the `session-workflow-code-execution` `workflow.GetVersion` gate —
  the same in-worker dispatch pattern as `search_tools`. The activity:
  1. Appends `tool_call:<idx>` idempotently and reserves the deterministic
     LB4 key derived from `(session_id, turn, call_index)` in
     `session.IdempotencyLedger` so Temporal retries replay the cached
     outcome without re-executing Python or duplicating output artifacts.
  2. Fetches each UUID in `input_artifact_ids` from S3 via
     `ArtifactStore.GetArtifact` and mounts it read-only under `/in/...` in
     a per-run `monty.VirtualFS` (`//libs/go/monty/vfs.go`), deduplicating
     path collisions with the artifact UUID. When the version-gated
     `ContextRefsVersion` is set, it also resolves each UUID in
     `input_context_ids` through `session.ContextStore` and mounts the
     record payload read-only at `/in/context/<id>`.
  3. Checks out a pooled Monty subprocess (`WHAGENT_MONTY_BIN`, bounded by
     `WHAGENT_MONTY_MAX_MEMORY_BYTES`, `WHAGENT_MONTY_MAX_FEED_DURATION`,
     and `WHAGENT_MONTY_MAX_SUSPENSIONS`) and executes the snippet. All
     filesystem `OsCall` suspensions are served in-memory by
     `vfs.Host()` — reads resolve against `/in/...` and writes are captured
     under `/out/...`; no host filesystem is ever exposed. `os.scandir`/
     `os.walk` and `Path.glob` are answered by the VFS `scan` handler, and
     unregistered stdlib imports (`struct`, `zlib`, `bytearray` absent) raise
     the sandbox's own errors rather than a protocol failure. Non-filesystem
     host function calls fall through to the tool bridge below.
  4. On success, uploads every file written under `/out/...` to S3 via
     `PutArtifact`, records the outcome in the idempotency ledger, and
     commits `tool_result:<idx>` with capped stdout/value (16 KiB) plus
     output `ToolResultArtifactRef` entries. Missing input artifacts,
     malformed arguments, or an unset `WHAGENT_MONTY_BIN` return ordinary
     `IsError: true` tool results rather than failing the session.
- **Host MCP tool calls inside `run_python` (M13).** When the session has
  an assigned agent definition and a dispatcher is configured,
  `ActivityRunPython` builds a `RunPythonToolBridge`
  (`whagent_net/worker/run_python_tools.go`) and passes its `Host()` as
  `VirtualFSOptions.Fallback`, exposing three host functions to the
  sandbox: `list_tools()`, `describe_tool(name)`, and
  `call_tool(name, args)`. `list_tools`/`describe_tool`/`call_tool` only
  see tools on the agent definition's resolved allowlist
  (`ListToolDefinitions`), and `run_python`/`search_tools` are rejected as
  reserved tools so a snippet cannot recurse into itself or the tool-search
  surface. Each `call_tool` dispatch reserves a per-subcall idempotency_key
  derived from `(session_id, turn, outer call_index, seq)` (using a
  negative ledger `call_index` so it cannot collide with the outer
  `run_python` key) and is capped per run by `WHAGENT_MONTY_MAX_SUBCALLS`
  (default 50). Oversized subcall results (per the agent definition's
  `tool_result_offload_mode` and `WHAGENT_TOOL_RESULT_OFFLOAD_BYTES`) are
  persisted via `PutArtifact` and mounted read-only at
  `/in/subcalls/<seq>.json` or `/in/subcalls/<seq>.txt` in the run's
  `VirtualFS`, returning a bounded preview plus artifact/virtual-path
  metadata to the sandbox. Each `call_tool` invocation appends a bounded
  `RunPythonSubcall` audit record (`seq`, `tool_name`, `is_error`,
  `duration_ms`, optional `artifact_id`) to `RunPythonResult.Subcalls` (at
  most 100 records, `MaxRunPythonSubcallAuditRecords`) and the committed
  `tool_result` payload.

## Guardrails

Every session carries a **model** (chosen per agent definition, overridable
per session — model selection is a hard requirement) and three **caps**: max
turns, max cost, and max tool iterations — defaults 100 turns / $1 / 10
iterations, overridable per agent (`agent_definition.max_turns`/
`max_cost_usd`/`max_tool_iterations`, `whagent_net/config/agents.yaml`'s
per-agent fields of the same names). The turn cap is evaluated only after a
turn's final response (never inside its tool loop), and the cost cap after
every LLM response. A session's `max_turns_override` / `max_cost_usd_override`
(pinned on the sessions row at `StartSession`) replaces the definition's value
for that session only; the effective turn limit is override, else definition,
else 100 when unset or 0. A `max_turns` of 1 is single-turn: the session ends
`done` (status_change:done with reason `single_turn`) after that turn's final
response, unless the cost cap is also reached on that turn, in which case it is
`capped`. Sessions whose workflow started before that change keep the capped
behaviour (`workflow.GetVersion`). Cost accrues from provider-reported
usage (`usage.include=true` on OpenRouter); when the provider omits cost it
is estimated from tokens against a configurable per-model price table and
the turn's usage record is flagged `estimated` — never treated as free.
Tripping any cap ends the session in `capped`, a terminal status distinct
from `done` with its own transcript event, so consumers can react to "ran
out" differently from "finished"; `GetSession`'s `cap_kind` names which one
(`turns` / `cost` / `tool_iterations`). Cap evaluation always reads
`UsageStore.SumCost`'s running total, never a separately-mutated
counter, and the turn/cost cap check itself (`whagent_net/worker/caps.go`'s
`checkCaps`) reads the effective (pinned override or definition) values. Every
effective cost cap is at most $10 (`session.MaxCostUSDCeiling`), enforced by
StartSession, MCP `start_session`, the UI start form, UpdateAgent (only when
the value changes) and `config.Validate`. The
`GetSessionUsage` read path
(`whagent_net/api/handlers/usage.go`, backed by `UsageStore.Summary`) sums
the same `turn_usage` rows `SumCost` does — one COUNT/COALESCE(SUM)/bool_or
query, not a separately-mutated counter. Mid-turn checks exclude the current
turn from that sum before adding its running tally.

Each model response's cost is written to `model_call_usage` when the response
arrives (`UsageStore.RecordModelCall`, keyed by a `call_id` minted before the
write) and folded into its turn's `turn_usage` row in the same transaction. A
turn that fails, is stopped, or trips a cap keeps the cost of every response it
received, and a response that arrives after Stop is still recorded; a model call
that never returns leaves no record. A write that still fails after retries is
logged at ERROR. The turn commit adds the unrecorded charge; an unusable
response carries it to the failure-event commit without retrying the model.

Turn counts: `turns_used` (`UsageStore.Summary`) counts `turn_usage` rows, so a
turn counts from its first recorded response, including one that then fails,
is stopped, or caps. The turn cap reads the workflow's turn ordinal, not this
count, so it is unchanged. `SendTurn` returns `turns_used` + 1, including when the
previous turn is still running but has a recorded response.

Speech costs live in their own append-only `speech_usage` table, outside
`turn_usage` and turns; see [docs/VOICE.md](docs/VOICE.md) "Cost records".

Each `turn_usage` row also records `web_search_requests`, summed over the
turn's model calls, and `web_search_count_incomplete`, set when a call made
with search on reported no count; `GetSessionUsage` returns the sum and the
OR.

`GetUsageReport` (`UsageStore.UsageReport`, `session/usage_report.go`) is the
cross-session cost read: one SQL statement aggregating `turn_usage` by UTC
calendar period (day/ISO week/month/all-time), agent and model in any
combination, with the ungrouped total from the same statement. Agent
attribution comes from `turn_usage.agent_definition_id` joined to
`agent_definition.agent_id` (no temporal join to `session_agent`), so a turn
is attributed to the agent that ran it. Only buckets with usage appear. Any
authenticated caller may call it.

**Max tool iterations** bounds the *inner* tool-call loop [Session
workflow](#session-workflow) step 4 runs within a single external turn: the
number of model calls one `SendTurn` may trigger while the model keeps
requesting tool calls before the turn ends `capped` (`tool_iterations`)
rather than looping without bound. This is a genuinely different kind of
cap from turns/cost — it is checked *inside* processTurn's loop, against
that turn's own in-flight iteration count and running cost (the latter
combined with the session's committed cost, with this turn's own responses
left out via `UsageStore.SumCostExcludingTurn`, since each one is already in
`turn_usage` — the loop's tally, `worker/activities.go`'s
`CommitToolLoopIteration`, supplies this turn's cost instead), not against
`UsageStore.SumCost` directly. A turn that loops still produces exactly one
`turn_usage` row and one final `assistant_message` transcript event once it
finishes normally — every intermediate iteration's usage is folded into
that one row, and its own message is a distinct
`assistant_message:<iteration>` event, never a second `turn_usage` write.

There is no human-approval gate for tool calls (non-goal for now).

### Terminal outcome classification (FR2, FR3)

A session's `GetSession` result reports which of `done` / `stopped` /
`failed` / `capped` it ended in; for `capped`, which cap (`cap_kind`:
`turns` or `cost`); for `failed`, an **error category** of `retryable` or
`non_retryable` plus a short human-readable `error_detail`. A session that
ends `failed` also commits a failure transcript event carrying the exact
same category and detail `GetSession` reports — one classification
(`whagent_net/worker/classify.go`'s `classifyError`), computed once per
failure, never independently re-derived for the transcript event and the
session row. A tool result a domain server returns with its own `isError`
flag set is an ordinary tool-result event, never this failure event or an
input to this classification — that boundary is whagent-net's own
judgement, never originated or tagged by a domain server.

The same rule covers input the model got wrong rather than a server that
failed. Tool-call arguments that do not decode as JSON are answered to the
model as an ordinary `IsError: true` tool result
(`worker/tools/dispatch.go`'s `Dispatch`), never a Go error: a hard error
would fail the turn and end the session `failed` over one bad argument
blob, and would classify as `non_retryable`, so retrying the session could
never rescue it. This matches how `search_tools` has always handled a
malformed query (`worker/activities.go`'s `decodeSearchQuery`) — the
boundary is *recoverable-by-the-model* vs. *not*, not *domain server* vs.
*not*.

Classification rules:

| Category | Causes |
|---|---|
| `retryable` | A provider rate limit (HTTP 429); a transient transport failure (connection reset, DNS failure, a provider 5xx); a timeout (the activity's `StartToCloseTimeout` elapsing, or a lower-level transport timeout). |
| `non_retryable` | A model the provider does not serve; an auth/permission failure (HTTP 401/403); a malformed agent definition; an exhausted retry budget (Temporal's `MaximumAttempts` exhausted with no more specific cause identified) — also the safe default for any error this classification does not otherwise recognize. |

The goal: an operator can decide retry-vs-escalate from `GetSession`'s
category alone, without reading the transcript.

## Embeddable session UI

Every web UI in this repo is Go + `templ` + htmx, so "a session component
other UIs can embed" is a **Go package, not a JS bundle**. `ui` renders its
session components in place today (`whagent_net/ui/components`). At M3 they
are extracted into two packages a host binary imports:

- **`whagent_net/conversation`** — the client. It gives a signed-in user one
  private conversation. The host supplies its conversation store, a
  before-send hook and usage limits, and it owns the identity link. A user
  with no linked issuer and subject gets no start, read or send. A
  conversation started for one linked identity is never read or written for
  another; the next send starts a new one. A send to a session that is not
  private fails closed: the text and host context are not recorded, and the
  host is told it is misconfigured. A browser-supplied session ID has no
  effect.
- **`whagent_net/embed`** — the orb. `embed.Mount(mux, apiClient, opts)`
  registers fragment and stream routes same-origin under a host-chosen
  prefix, so the host's existing authn applies unchanged. Replies render
  through `embed/render`: no script, no remote loads, followable links only
  for http, https and host-relative addresses.

**Security boundary.** The host calls `api` with its own service account (a
Keycloak client credential) and acts on behalf of the signed-in user (see
[Identity](#identity-and-auth-chaining)). The service account's
`client_id` must be on `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`, and its
role must match the agent definition. Browsers never hold `api` credentials.

**Host context.** A host may attach context to a turn, up to 8 KiB; larger
context is refused with a distinct invalid-input error and nothing is
written. The context is recorded as its own transcript event type, and it
reaches the model at its own turn, marked as untrusted host-supplied data,
never in the system prompt. The user message holds only what the user sent.

**Live updates.** Hosts never subscribe to RabbitMQ. The orb reads turns
through `api`, and opens `api.StreamEvents` only while a turn is in flight,
closing it at completion or failure. The latest turn is reported as pending
from acceptance, then complete or failed (a turn capped or errored without a
reply counts as failed). If whagent-net cannot be read, the host is told it
is unavailable, never given an empty conversation. A host with no SSE of its
own gains none beyond these embedded routes.

**First consumer.** LeafLab (leaflab M19) is the first host. Embedding in
`audience_score_system/web` follows later and is not M3's first consumer.

## Identity and auth chaining

Identity provider is **Keycloak over OIDC** for every caller. Two kinds of
subject, treated uniformly:

- a **human** (signed into a host UI, or Claude Code holding a token), and
- a **service account** (a scheduler, another domain's worker, a parent
  agent session) — a Keycloak client credential, no human behind it.

`api` authenticates the OIDC token on every call and **authorizes** the
subject against the requested agent definition ("may this subject run this
agent?") before starting a session. Authorization is by **Keycloak realm /
client roles**: an agent definition declares a required role and `api`
checks it against `grpcauth`'s `Claims.Roles` — no whagent-side ACL table.
A caller may act **on behalf of** a user (a host UI starting a session for its signed-in user; a service
account running a job for someone); the session records both the acting
subject and the on-behalf-of subject as `(iss, sub, kind)`. `on_behalf_of`
is always populated — it equals the acting subject whenever a caller acts
for itself, whatever its kind. Setting it to a *different* subject is a
`StartSessionRequest.on_behalf_of`, and `api` gates that on the caller's own
Keycloak `client_id`: only a `client_id` in the
`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` allowlist (ENV.md "`api` server")
may assert one, so being authenticated is never by itself enough to run as
someone else. An unset or empty allowlist fails closed — every
`on_behalf_of`-carrying request is `PermissionDenied`. Keeping `iss` a real
column is what lets a non-Keycloak identity (an ASS Person is keyed on
Google `sub`) be an on-behalf-of subject later without a schema change; C8's
role check applies to the *acting* subject, identically for a human or a
service account — `api`'s `StartSession` runs the same `required_role` check
either way (FR6/#2243), never a service-specific branch.

**Kind (FR6/#2243).** `grpcauth.Claims.IsServiceAccount` (derived from a
Keycloak client-credentials token's `preferred_username`, see
`libs/go/grpcauth/KEYCLOAK.md` § "Service accounts") is what
`callerSubject` (`whagent_net/api/handlers/session.go`) maps to
`SubjectKindService` vs. `SubjectKindHuman` when it reconstructs the
acting subject — the only place kind is decided. `StartSession` then
writes `on_behalf_of = subject` whenever the request did not assert one (the
caller-acts-for-itself default, above), so a service account's non-delegated
session records `kind = service` on both columns with no other code path aware
of the distinction — `worker`'s claim-minting and tool-dispatch paths
(`api/persona`, `worker/tools/dispatch.go`) carry no service-specific branch
(LB3): the stored `on_behalf_of.kind` is the only thing that differs. On a
delegated start the asserted subject's own kind is stored instead, which is
why the allowlist gate above is on the *acting* subject's `client_id` and
never inferred from the asserted value.

**Read vs. control are two different rules, not one ownership check
(#2237, FR10/FR13).** By default `SessionService`'s read RPCs (`GetSession`,
`ReadTranscript`, `StreamEvents`, `GetContext`, `GetSessionUsage`) apply no
ownership check at all — any authenticated caller may read any session,
whoever started or controls it (FR2/C14: on-call viewers are the point). An
agent definition can opt a session into private reads with `private_sessions`
(migration 031): the value is snapshotted on the `sessions` row at start, so
later definition updates cannot change an existing session's visibility, and a
derived session inherits the restriction. A private session is readable only
by its `on_behalf_of` subject, or by the subject that started it while calling
from a client on `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`; everyone else,
including admins, gets `NOT_FOUND`, and `ListSessions`, dashboard and usage
reports omit it. The two write RPCs that act on a running session (`SendTurn`,
`StopSession`) are gated by `canControl`, which grants control through either
of two independent rules:

- **(a) the on-behalf-of subject.** The caller may control a session when it
  *is* (or is acting for) the session's `on_behalf_of` `(iss, sub)` pair
  (FR1/C13), matched on both fields per LB2 (same `sub` under a different
  `iss` does not control). `on_behalf_of == subject` for every non-delegated
  row, so this rule is behavior-preserving on existing data.
- **(b) the allowlisted starting caller.** The caller is the session's
  `subject` — the identity that actually started it — *and* the current
  call's own Keycloak `client_id` is on the same allowlist
  (`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`) that gates the delegated
  `on_behalf_of` start. This lets the client that started a delegated
  session keep driving it after handing it off, without widening control to
  arbitrary callers. The `client_id` is read fresh from the current call's
  `grpcauth.Claims.ClientID` — never persisted on the session row, never
  derived from `sess.Subject`, never cached — so removing a client from the
  allowlist takes effect on the very next `SendTurn`/`StopSession`. The
  allowlist is fail-closed (NFR1): empty/unset means branch (b) never
  grants.

There is no admin override in M1 — a caller that is neither the acting nor
the on-behalf-of subject, nor an allowlisted starter, simply cannot control
a session it didn't start. `whagent_net/api/handlers/session.go`'s
`canControl` is the single place this control rule lives; no other handler
re-derives it.

**`mcp`'s delegated-grant credential acquisition (FR7/FR8/FR9, plan
#2421).** `api` verifies real Keycloak-signed JWTs and nothing else —
that verifier is unchanged by this design (`libs/go/grpcauth`). `mcp`
accepts a second credential shape alongside the manual Keycloak access
token (`README.md` "Browser-based sign-in"): an opaque bearer credential
`ui`'s own OAuth2 authorization-server front end (`libs/go/auth.Provider`,
mounted by `whagent_net/ui/auth.go`) mints for an operator already
signed in there. That credential resolves (via
`auth.CredentialStore.Verify`) to the operator's own real Keycloak
`(iss, sub)` — packed into `auth.CredentialStore`'s opaque `Identity`
string by `whagent_net/mcpidentity.Encode`/`Decode`, the one place that
packing happens — never a new whagent-net-only identity.

Because `api` cannot verify that opaque credential directly, a *working*
Keycloak-signed JWT still has to come from somewhere — but `mcp` no
longer mints one itself. `whagent_net/mcp/server/auth.go`'s
`AuthMiddleware` places the resolved `(iss, sub)` on ctx
(`mcpidentity.ContextWithIdentity`) and stops there: it exchanges or
mints nothing (issue #2430 deleted `server/tokenexchange.go`'s
`KeycloakExchanger` and its RFC 8693 impersonation-exchange call
entirely, not left dormant — FR19). Acquisition happens later, at
MCP tool-dispatch time (`whagent_net/mcp/tools/dispatch.go`), once a
call's target scope is actually known — `AuthMiddleware` has no notion
of "which scope" for any given call, since that requires the request's
own `agent_id`/`session_id`, which only a tool handler has parsed (FR7):

- `start_session` resolves the target scope via `ScopeForAgent(ctx,
  agentID)` (backed by the chosen `AgentDefinition.Scope`, FR1/#2424);
  every other tool (`send_turn`/`stop_session`/`get_session`/
  `read_transcript`) resolves it via `ScopeForSession(ctx, sessionID)`,
  backed by that session's already-recorded agent-definition assignment
  — never a scope re-derived from a fresh `agent_id` on every call.
- The resolved scope becomes a grant key via `whagent_net/grantkey.ForScope`
  — the *only* permitted derivation (FR4): the grant key for scope `d`
  is `d` itself, once validated as well-formed. Deriving one from
  `agent_id`, `required_role`, or `tool_set[].server_url` is forbidden.
- `dispatch.go`'s `acquireGrantToken` calls `grant.TokenSource(identity.Sub,
  grantKey).Token(ctx)` (`libs/go/grpcauth.DelegatedGrantSource`, keyed
  on the operator's raw Keycloak `sub`, never the mcpidentity-encoded
  composite) to obtain a real, working access token — re-read from
  `Store` on every call, never cached here or anywhere else (FR8:
  `tokenexchange.go`'s in-memory per-identity cache is gone, not
  replaced with a new one).
- A scope with no active grant (`grpcauth.ErrGrantNotFound`) or a
  revoked one (`ErrGrantRevoked`) fails the call outright — there is no
  fallback to any other credential path.
- `AgentDefinition.Scope` is nullable (migration 010): when
  `ScopeForAgent`/`ScopeForSession` resolves a nil scope, dispatch skips
  grant-key derivation and token acquisition entirely and forwards the
  call unchanged — a scope-less agent definition carries no
  delegated-grant scoping at all, but still runs with whatever
  `tool_set` it is configured with.

The result is the same as before: a session started through the
browser/OAuth2 path is indistinguishable downstream from one started
with a manually-pasted token — same `subject` shape for every rule
above — just acquired through a scoped grant instead of an
impersonation exchange.

**Definition calls use a reserved framework scope.** Model definitions, and
agents that are unscoped or do not exist yet, have no scope to derive a
grant from. On the browser/OAuth2 path their dispatch
(`resolveFrameworkGrantToken`) always acquires the operator's grant for
`grantkey.FrameworkScope` (`whagent_net`), never the target agent's. A
missing, revoked, needs-reauth or unconfigured grant fails the call and
writes nothing. `ListAgentDefinitionScopes` always includes this scope, so
the grants page offers it. The manual-token path forwards the caller's own
token.

`mcp`'s definition tools (`list_agents`, `get_agent`, `create_agent`,
`update_agent`, `retire_agent`, `list_model_definitions`,
`get_model_definition`, `create_model_definition`,
`update_model_definition`, `retire_model_definition`) all dispatch this way,
scoped agents included. They hold no validation or role logic: `api` checks
the forwarded token.

**Session agents cannot write definitions.** An agent whose `tool_set` points
at `mcp` calls it with the persona credential `worker` mints (`api/persona`).
`mcp` forwards it unexamined, and `api` trusts only the Keycloak issuer, so
every such call fails `Unauthenticated` before any handler runs, whatever
roles the on-behalf-of user holds and whatever `tool_set`/`allowed_tools` say.
This rests on `api` never trusting the persona issuer, and on
`GRPC_AUTH_MODE=oidc` (`none`, development only, authenticates everything).

**One-time per-scope consent (FR2/FR3/FR5/FR6, issue #2428).** The
token a `TokenSource` call above resolves only exists once the operator
has completed a one-time, per-scope browser consent:
`whagent_net/ui/handlers_consent.go`'s `GET`/`POST
/mcp/consent(?scope=<d>)` drives `DelegatedGrantSource.BeginAuthorization`/
`CompleteAuthorization` (requesting `offline_access`) for one explicit
scope and records a bookkeeping-index entry (FR12, `grantindex`) on
success — this route never infers or guesses a scope itself.
`authorizeConsentGate` wraps `GET /authorize` (`ui`'s auth-hosted
OAuth2 endpoint for the MCP client) with a prerequisite that the operator
hold an active grant for `WHAGENT_UI_DEFAULT_SCOPE` before a credential
is minted — deliberately scope-agnostic at the OAuth layer rather than
resource/scope-driven: `libs/go/auth` is scope-agnostic by design
(its own "zero scope-specific types" NFR) and `mcp`'s RFC 9728 resource
identifier is one single, instance-wide URL, not one per scope —
per-scope resolution happens later, at dispatch time (above). Consent
for scope `D` grants standing access to `D` only (FR3): an operator who
has only consented for `audience_score_system` cannot reach `manmanv2`'s
agent without separately consenting for it, and there is no
session-based shortcut around this for an already-`ui`-authenticated
operator (FR6) — accessing a new scope for the first time is routed
through this same flow at the moment of first access (FR5), never at
`ui` sign-in.

**Mid-call reauth (FR18, issue #2431).** A stored refresh token can stop
working after it had been working (Keycloak rejects it in a way only
re-consent fixes) — `acquireGrantToken` detects this distinctly
(`errors.Is(err, grpcauth.ErrGrantNeedsReauth)`) and returns a
`reauthRequiredError` naming the scope, rather than a plain acquisition
failure, whether the failing call is `start_session`'s initial connect
or an existing session's mid-call dispatch. No retry is attempted and no
other grant is substituted — the operator is routed back through the
consent flow above for that scope specifically, the next time they
access it through `ui`. Logged at WARNING (this is a genuine deviation
needing a human, not an ERROR — the system itself behaved correctly).

**Self-service and admin grant lists (FR14–FR17, issues #2432/#2433).**
`GET /cost` (`whagent_net/ui/handlers_cost.go`) is the UTC usage report (tokens, cost, turns by period, agent and model) built on `GetUsageReport`.

`GET /grants` (`whagent_net/ui/handlers_grants.go`) lists the signed-in
operator's own delegated grants with a live per-scope status read
(`grpcauth.Store.Status`, never the bookkeeping index, which carries no
status column of its own — FR12) and lets them revoke any one
individually (`POST /grants/revoke`); it never shows another operator's
grants (FR16). `GET /admin/grants` (`handlers_grants_admin.go`) is the
equivalent for every operator's grants, reachable only to an operator
whose token carries the `WHAGENT_GRANT_ADMIN_ROLE` realm role (FR14/FR15)
— checked against the roles on a freshly-refreshed access token
(`htmxauth.DBSessionManager.GetAccessToken`), never the 24h-cached
`htmxauth.GetUser(ctx).Roles` snapshot, so a revoked admin role stops
working on the very next request rather than up to a day later (NFR3).
Both revoke actions are scoped to exactly one `(subject, grant)` pair
(FR17) and take effect immediately — there is no cache for a revoke to
race against (FR8/NFR7).

**NFR2 — scope isolation is a property of whagent_net's own dispatch
code, not of the Keycloak JWT.** The underlying Keycloak-signed JWT
`TokenSource(...).Token(ctx)` returns is not scope-narrowed by which
grant produced it — nothing at the IdP layer or in `grpcauth` itself
prevents a JWT obtained via scope A's grant from being technically
usable against scope B's `required_role` check if it were ever
forwarded there. The guarantee this design makes is **structural
correctness of whagent_net's own grant→scope routing**: FR4's grant key
ties one grant to exactly one scope, and no code path in `mcp` ever
resolves or forwards a grant for any scope other than the one the
current call (above) is actually targeting — there is no code path that
accepts a caller-supplied or mismatched grant/scope pair. This is
**not** a claim that the JWT itself is cryptographically restricted to
one scope; it is a claim about what whagent_net's dispatch code will
and will not do with the JWT it obtains.

**NFR1 — what compromising a secret alone can and cannot do.** No single
secret held by `mcp` or `ui` — including `WHAGENT_GRANT_CLIENT_SECRET`,
the one shared confidential client's secret (NFR5, below) — can mint a
working credential for an operator who has not personally completed that
scope's consent; it only lets a holder refresh already-consented,
still-active grants it can otherwise reach. This is a materially smaller
blast radius than the removed impersonation-exchange design, whose
equivalent secret could mint a JWT as *any* operator currently signed
into `ui`, for any scope, without that operator ever having consented
to anything.

**NFR5 — one shared client, not one per scope.**
`WHAGENT_GRANT_CLIENT_ID`/`_CLIENT_SECRET`/`_REDIRECT_URI`/
`_ENCRYPTION_KEY` (`ENV.md`) configure a *single* confidential Keycloak
client used as the caller identity by both `ui` and `mcp` — distinct
from `WHAGENT_OIDC_CLIENT_ID`/`_CLIENT_SECRET` (which only ever verifies
or forwards a token neither binary minted itself) and unlike
`KEYCLOAK.md`'s usual "one client per caller identity" principle: scope
isolation for this flow is carried entirely by the grant key derived
from `AgentDefinition.Scope` (FR4/NFR2 above), not by provisioning a
separate Keycloak client per scope. The secret is read from the
environment only, provisioned as a Kubernetes secret, never checked in,
never logged, never echoed in an error. See
`libs/go/grpcauth/KEYCLOAK.md` § 11 (and its whagent-net-specific runbook
subsection) for the Keycloak-side client and admin-role setup this
requires.

**NFR6 — why the grant index is not a local identity store.** "No new
local identity table" means no new whagent-net-only *user/account*
identity, not "no new table": grant lookups still key on Keycloak `(iss,
sub)` plus domain (FR4) — nothing here mints, verifies, or stores a
whagent-net-local notion of "who this operator is" that could drift from
Keycloak. FR12's bookkeeping index (`grantindex`,
`(subject_iss, subject_sub, domain, preferred_username, granted_at)`) is
compatible with this: it is a pure existence index over
already-Keycloak-resolved identities, written once at successful consent
and never updated afterward — it carries no status column (every render
reads live status from `grpcauth.Store.Status` instead, so this index
and `grpcauth`'s own store never need to be kept in sync), and its one
non-identity field (`preferred_username`) is a captured display-only
snapshot, not a live lookup, since the admin page has no way to
re-derive another operator's username later.

**Cutover (FR11/NFR8, issue #2434).** Migration `009_mcpauth_cutover` is
a single, one-time deploy: every row in `mcp_credential`/`mcp_auth_code`
is deleted outright (not revoked, not time-boxed), so every
previously-minted opaque `auth` credential stops working immediately
and permanently, and every operator who used the browser-OAuth2 path
before cutover must redo the per-domain consent above to regain access.
There is no feature flag, dual-read, or coexistence window between the
old and new paths. RFC 7591 client registrations (`mcp_oauth_client`)
are left alone — a registration identifies the MCP client software, not
an operator's authority. See `README.md` "Cutover" for the full
operator-facing runbook note.

Chain: subject → `api` → `worker` → domain MCP server → domain API. A
short-lived **whagent-signed JWT** (`sub` + `sub_iss` = the on-behalf-of
subject and its issuer, exactly the session's stored shape; `act` =
agent/session; `aud` = the domain server) is minted and forwarded by
`worker` on every tool call; domains verify it against whagent-net's
public key via the `//libs/go/whagent` adapter, and own the mapping from
Keycloak `sub` to their local identity (e.g. ASS `person_id`). whagent-net
is the trust root for agent actions — no Keycloak token-exchange
configuration per domain. "Which agent, for which user, did X" is then
answerable from any domain's audit log. The Phase-3 goal (an ASS research
agent acting *as the signed-in ASS user* against ASS's own MCP tools) is
the first concrete exercise of this. This is a load-bearing decision for
the product brief.

**Issuance mechanism (issue #2115, corrected by issue #2595/NFR6).**
whagent-net has **two independent signing/JWKS surfaces**, not one shared
key with a single owner — each with its own key, `ENV.md` entry, and
rotation posture:

- **`api`'s persona-credential key** (this subsection) — mints the
  per-tool-call `whagent.Claim` every agent action carries (LB3, FR10).
  `api` owns this key and publishes its public JWKS:
  `whagent_net/api/persona`'s `KeySet`/`LoadKeySet` load the active
  asymmetric signing key (plus any retired keys kept only for JWKS
  publication during a rotation window) from config/secret — never
  checked in, never a symmetric fallback, fatal at startup if
  unconfigured — and `JWKSHandler`/`NewMux` serve them at the fixed
  `/.well-known/jwks.json` path over a small `net/http` mux alongside
  `api`'s gRPC surface. Rotation has a grace period
  (`WHAGENT_SIGNING_KEYS_ADDITIONAL`).
- **`ui`'s link-assertion key** (issue #2595) — `ui` is a second,
  independently-custodied signing/JWKS surface: `whagent_net/ui/linkassert`
  holds a purpose-built asymmetric key (`WHAGENT_UI_SIGNING_KEY`/
  `WHAGENT_UI_SIGNING_KEY_ID`, `ENV.md` "Persona claim issuance") and
  serves its own public JWKS at the same fixed `/.well-known/jwks.json`
  path, alongside `ui`'s own HTTP surface — distinct key material and a
  distinct k8s secret from `api`'s key above, never interchangeable with
  it. `ui` is the more externally-exposed of the two binaries (already
  holding `WHAGENT_OIDC_CLIENT_SECRET`, `WHAGENT_GRANT_CLIENT_SECRET`,
  `WHAGENT_GRANT_ENCRYPTION_KEY`, and `SECRET_KEY`, none of which are
  asymmetric signing keys). This key mints FR2's short-lived link
  assertion (`linkassert.Key.Mint`) for the browser-identity handshake
  that lets an Operator link their whagent-net Keycloak identity to an
  existing identity on another domain (e.g. ASS) — a narrower claim shape
  than `whagent.Claim`, with no `Actor`/session fields, and deliberately
  not minted from the persona-credential key above (see the root plan's
  FR2 for the rejected alternatives). Rotation is a **hard cutover** — no
  grace-period ledger, unlike the persona key's
  `WHAGENT_SIGNING_KEYS_ADDITIONAL`.

Minting itself happens **in `worker`'s own process**, not over an RPC to
`api`: `worker` is configured with the identical signing-key material (the
same `WHAGENT_SIGNING_KEY`/`WHAGENT_SIGNING_KEY_ID`/`WHAGENT_ISSUER` values
`api` reads — see `ENV.md`) and constructs its own `persona.Issuer` (via
`persona.LoadKeySet` + `persona.NewIssuer`) to mint each tool call's Claim
locally, immediately before dispatch (#2118) — one call per target server,
never reused across servers. This mirrors the "no RPC hop" package-boundary
`api` and `worker` already share for `session` (see
[Service boundary vs. package boundary](#service-boundary-vs-package-boundary)
above) rather than adding a new internal RPC surface purely to move a JWT
from one process to another.

`persona.Issuer.Issue` is therefore never registered on any gRPC or MCP
service, public or otherwise — there is nothing to reach over the network
at all. The only way to obtain a token is to already be the trusted
`worker` process, holding both the signing-key secret and direct `session`
store access needed to resolve a real session's `on_behalf_of`/`subject`
columns; there is no code path by which an external gRPC or MCP caller (or
a compromised public RPC) can mint a credential for a subject other than an
existing session's own (NFR4).

## Idempotency

Temporal guarantees at-least-once activity execution. Every tool call that
mutates state carries a key derived from `(session_id, turn, call_index)`;
`session`'s idempotency ledger records outcomes so a retried activity
returns the recorded result instead of re-executing. Domain MCP servers
must honour the key end-to-end for mutating tools (#1552 noted manmanv2's
API lacks such a field — one reason it is not a consumer of this product).

## Phasing

1. **gRPC + MCP, no UI** — `session`, `migrate`, `api`, `worker`, `mcp`
   (`worker`'s archive workflow + S3 may trail). Driven from Claude Code,
   with an agent definition targeting `audience_score_system/mcp`.
2. **Agent UI** — `embed` + `ui`.
3. **Embedded agent in a host app** — LeafLab (leaflab M19) imports
   `conversation` and `embed`; agent definition targets
   `audience_score_system/mcp`, persona chaining live. ASS `web` embedding
   follows later.

Milestone cuts are owned by `PRODUCT.md` / `product/03-roadmap.md`; this
list is the architectural dependency order, not the roadmap.

## Agent definitions API

`agent_definition` rows are SCD2 (`valid_from`/`valid_to`); sessions pin a
row by id. `SessionService.ListAgents` returns every current row ordered by
`agent_id`; `GetAgent` returns one current row (`NOT_FOUND` if absent). Both
are open to any authenticated caller. `GetAgent{include_history}` returns
all rows for the agent by `valid_from` and requires the caller's token roles
to include `WHAGENT_API_ADMIN_ROLE` (`handlers.isAgentAdmin`); an unset role
fails closed. The response carries no version number.

A retired agent has rows but no current one. `RetireAgent` closes the current
row with no successor, so no new session can start on it, while sessions keep
resolving their pinned row by id. It is visible only to admins
(`ListAgents{include_retired}`, `GetAgent`, marked `retired`); everyone else
gets `NOT_FOUND`. Its `agent_id` is never reused: `CreateAgent` returns
`ALREADY_EXISTS` for any id that has a row.

`CreateAgent`, `UpdateAgent` and `RetireAgent` are the in-service write paths
(admin only, `PERMISSION_DENIED` otherwise, before any DB write). Create and
update share one set of validation rules; the cost ceiling always applies on
create. `UpdateAgent` takes the full desired
definition (full replacement, no field mask) and calls
`AgentDefinitionStore.Supersede`: one transaction that locks the current row
`FOR UPDATE`, sets its `valid_to` and inserts the new row with the same
timestamp as `valid_from`. A concurrent supersede hits the partial unique
index or finds the row closed and maps to `ABORTED`; an unknown or retired
agent is `NOT_FOUND`. Running sessions keep their pinned definition id. Omitted
`web_search` / `web_search_max_searches` reset to off / 1; a set limit
outside 1..5 is `INVALID_ARGUMENT`.

`code_execution` and `tool_result_offload_mode` are the exception to full
replacement: an update that omits them keeps the current row's values, read
under the same row lock. A create that omits them gets `true` (opt out
explicitly with `false`) / `threshold`. A set mode other than `off`,
`threshold` or `always` is `INVALID_ARGUMENT`. Every definition read returns both.

`SessionService.ListModelDefinitions` returns non-retired `model_definition`
rows ordered by model then id, open to any authenticated caller; it feeds the
agent edit form's model-definition choice. An admin can also read retired ones
(`include_retired`, `GetModelDefinition`).

`CreateModelDefinition`, `UpdateModelDefinition` and `RetireModelDefinition`
are admin only. Retirement is a `retired_at` soft delete (not SCD2): the row
stays readable by id, so sessions pinned to it keep running, and its name is
never reused. Update is allowed only while no `agent_definition` row, current
or closed, references it; retire only while no current row does. Agent writes
hold the model row `FOR SHARE` and update/retire take it `FOR UPDATE`, so the
reference checks cannot race. Registration skips, with a warning, a new yaml
agent that references a retired model.

## `mcp`'s start_session: two RPCs, one tool (issue #2120)

`mcp`'s `start_session` tool takes an optional `first_turn` field
(issue #2120's Implementation section: "agent name, optional first turn,
optional model override"), but `StartSessionRequest` (`protos/session.proto`,
issue #2117) carries no such field — the RPC surface only ever grew a
`StartSession` and a separate `SendTurn`. Rather than adding a first-turn
field to the proto (which would special-case `start_session`'s first turn
differently from every later one, for no real benefit — `SendTurn` already
exists and does exactly this job), `start_session`'s handler
(`mcp/tools/start_session.go`) calls `StartSession`, then, only if
`first_turn` was given, calls `SendTurn` against the session it just
created — two RPCs under one MCP tool call. This is a narrow, deliberate
exception to "one tool per RPC, no more" (the issue's own Implementation
section), justified because it is what lets an operator start a session
and immediately queue its first turn in one Claude Code round-trip, which
is the issue's stated intent. If `SendTurn` fails after `StartSession`
already succeeded, the tool's error says so explicitly (session created,
first turn not queued) rather than reading as if `start_session` failed
outright — the session still exists and a caller should retry with
`send_turn`, not `start_session`, against the returned `session_id`.

## Open items

- **Front door for humans before Phase 2**: `mcp` from Claude Code is the
  v1 answer; Slack via `friendly_computing_machine` is plausible later.
- **Context budgeting strategy** (summarization vs. truncation, when to
  write summary events): **truncation is now answered for both modes** —
  `worker/budget.go`'s `fitToBudget` charges each turn's transcript
  content against a character budget, unit'd as a character count over the
  wire-bound content (no tokenizer dependency, monotonic in real token
  cost). Search mode (M4, issue #2673, FR10) shares one
  `searchModeContextBudget` across its tool definitions *and* transcript
  content; bulk mode uses `bulkModeContextBudget` over transcript content
  alone, because `processTurn` runs `ActivityListToolDefinitions` *after*
  `ActivityBuildContext` for a bulk turn, so no `turn_tool_defs` row exists
  to charge yet. A bulk turn additionally keeps the older
  `maxContextEvents` count ceiling, which bounds the `turn_context` row's
  event-ID list rather than the request; the two are applied count-first,
  characters-second, so a cut between an assistant message and its tool
  results is always repaired afterwards. **Summarization** — replacing
  dropped turns with summary events rather than losing them — remains the
  open half, deferred to whatever milestone first wants it.
- **Provider abstraction**: non-goal — one provider (OpenRouter) and a
  base-URL swap covers the foreseeable need.
- **Cron-scheduled sessions**: non-goal *as a service offering* — a
  consumer wraps `StartSession` in its own Temporal schedule/workflow.
- **Human approval gate for tool calls**: non-goal for now.
- **UI-driven tool selection**: an operator picking/searching tools to
  populate an agent definition's `allowed_tools` from `ui` rather than
  hand-editing `agents.yaml`/the row directly — later capability, no UI
  work done yet (C13–C16, the UI milestone, land first).
- **Deferred/searched tool loading**: shipped as M4 (root plan #2602),
  including answering a `search_tools` call in-process — see "Search-based
  tool loading" in
  [Domain-owned MCP servers and the tool contract](#domain-owned-mcp-servers-and-the-tool-contract).

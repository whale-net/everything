# krill

krill is the spec-of-record and work-tracking substrate for agent swarms —
see [`PRODUCT.md`](PRODUCT.md) for the vision, personas, load-bearing
decisions, and milestone roadmap.

This task (issue #2487) stands krill up as a Bazel domain following the
`whagent_net` / `audience_score_system` template: a `migrate` job, an `api`
binary skeleton, and the `scope` table (LB1) every other table in this
milestone hangs off. No spec entities exist yet — that is later M1 work.

## Binaries

| Binary | Target | Type | Description |
|--------|--------|------|-------------|
| `migrate` | `//krill/migrate` | job | Applies `krill/migrate/schema/migrations` and seeds the one `scope` row with this repo's forge coordinates (LB1, NFR2). |
| `api` | `//krill/api` | external-api | HTTP server; `/healthz` (a live DB ping), `POST /sessions/init` (FR3's `init` primitive, issue #2489), the M1 entity write API (FR1/FR2/FR4, issue #2490), the FR5-FR9 scoped-slice query surface (`GET /slices/{feature-sets,features,requirements,products}/{id}`, issue #2491), the pointer-artifact create endpoint (`POST /pointer-artifacts`, FR20, issue #2496), and (M3, issues #2683-#2689) the delivery-axis surface -- milestone/milepebble authoring, status, shipment, re-cut, backlog, and abandon. See "Delivery-axis endpoints" below. |
| `import` | `//krill/importer/cmd` | CLI (not deployed) | The one-way markdown importer (FR16, FR17, issue #2492): parses a `PRODUCT.md` + `product/*.md` doc set into `krill/store`'s spec entities and prints the entity-id report. Gated on a valid `init` session, same as every other write path. Records a one-time, one-way `import_completion` marker after a successful run and refuses a second import for the same path before parsing (FR12, NFR3, issue #2548). Run with `bazel run //krill/importer/cmd:import -- --path <dir> --session-id <uuid> --source-revision <sha>`. See `ARCHITECTURE.md` "The markdown importer and the delivery-axis association". |
| `mcp` | `//krill/mcp` | external-api | krill's MCP surface: the FR5-FR9 scoped-slice query over MCP at `/mcp/spec`, the FR1-FR10 design-session/mediated-intake surface plus (M3, issues #2683-#2689) the delivery-axis tool set at `/mcp/design` (issue #2547), the work axis's task-lifecycle tool set at `/mcp/work` (M4, `init_session`/`get_task`/`list_tasks`/`abandon_task` also on `/mcp/design`), and (M5, issues #2867-#2876) the Swarm Operator-only console-query and operator-verb tool set at `/mcp/ops` -- all four behind the auth (human) + whagent-net (agent) two-front-door auth pattern. `/mcp` offers every tool, narrowed by the URL's filters, and accepts only a token bound to that exact URL. See "Filtered MCP endpoint", "MCP spec surface", "Design-session MCP surface", "Operator MCP surface", and "Delivery-axis endpoints" below. |
| `ui` | `//krill/ui` | external-api | Keycloak sign-in plus the operator nav shell behind it: gives auth's `/authorize` endpoint (mounted here) a `SignInURL` to redirect a not-yet-signed-in caller to, so the human front door above can actually mint a credential end to end, and serves a persistent nav (ops console, design-session browser, spec+delivery browser, credential widget) once signed in. See "The sign-in flow and the operator nav shell" below. |

## Endpoints

| Endpoint | Description |
|----------|-------------|
| `GET /healthz` | Live DB connectivity check. Never gated. |
| `POST /sessions/init` | Mints a krill-native session id (FR3). Requires a bearer token; the body is ignored -- identity is derived from the verified credential and scope from the deployment's sole scope. Returns `{"session_id": "<uuid>", "scope_id": "<uuid>"}`. Every route but `/healthz` needs `Authorization: Bearer` (reads: reader or operator role; writes: operator role), and every write endpoint below also requires the session id on an `X-Krill-Session-Id` header (`api/handlers/gate.go`'s `RequireSession`); sessions expire after 12 idle hours (`session_expired`). See `ARCHITECTURE/16-init-and-write-gate.md` and `ENV.md`. The importer (`//krill/importer/cmd`, issue #2492) takes the resulting id as a `--session-id` flag, or mints its own from `--api-url` plus client credentials (see `ENV.md`). |
| `POST /products` | Creates a Product (FR1). Body: `{"name", "vision"}`. No parent -- top of the spec chain. Gated. Returns `{"id": "<uuid>"}` (the surrogate id, LB2 -- never a display number). |
| `GET /products?scope_id=<uuid>` | Lists every current Product in a scope as `{"products": [{"id", "name", "vision"}]}`, ordered by position then name — the discovery entry point for the Product id every slice read needs (issue #2941). `scope_id` is a required query parameter. Never gated. Also exposed as the `list_products` MCP tool on `/mcp/design`. |
| `POST /feature-sets` | Creates a FeatureSet under a Product (FR2). Body: `{"product_id", "name", "description"?}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /features` | Creates a Feature under a FeatureSet (FR2). Body: `{"feature_set_id", "name", "description"?}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /requirements` | Creates an FR or NFR under a Feature (FR2). Body: `{"feature_id", "kind": "FR"\|"NFR", "name", "body"?}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /load-bearing-decisions` | Attaches a Load-Bearing Decision to the FeatureSet it constrains (FR4) — not a Product, not a Feature (C2). Body: `{"feature_set_id", "name", "body"?}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /personas` | Creates a Persona under a Product (FR 7a3906a3) — one of the two product-level spec documents that were correctable (`POST /personas/{id}/amend`, `POST /personas/{id}/void`) but not creatable over HTTP until this endpoint. Body: `{"product_id", "name", "description"?}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /non-goals` | Creates a Non-Goal under a Product, in either of PRODUCT.md's two buckets (FR 7a3906a3). Body: `{"product_id", "kind": "permanent"\|"deferred", "name", "body"?}` — `kind` is validated server-side, and anything but those two is a 400. Gated. Returns `{"id": "<uuid>"}`. A `deferred` Non-Goal is the only kind with a resolution (`POST /non-goals/{id}/resolve`); neither kind is yet readable back over HTTP. |
| `POST /pointer-artifacts` | Creates krill's one thin GitHub pointer issue for a Product (FR20, C9) — so existing PR/commit/conversation cross-linking keeps working now that the spec lives in krill instead of a file. Body: `{"product_id"}`. Gated. Creates the issue via `//krill/forge.GitHubClient` (`KRILL_GITHUB_TOKEN`, see `ENV.md`) against the caller's scope's `repo_full_name`, records it as a `pointer_artifact` row (both LB4 subjects always recorded), and mirrors the issue number onto `scope.pointer_issue_number` (LB1). Rejects a product that already has one with 409 (`pointer_artifact_product_idx`). Returns `{"id": "<uuid>", "issue_number": <int>, "issue_url": "<string>"}`. Retrievable afterward through `GET /slices/products/{id}`'s `pointer_artifacts` field (FR8). |
| `GET /slices/feature-sets/{id}` | Returns the FR5 scoped slice: a FeatureSet, its Features, their FRs/NFRs, and only the LoadBearingDecisions attached to that FeatureSet. Never gated (read-only). |
| `GET /slices/features/{id}` | Returns the FR6 scoped slice: a Feature and its FRs/NFRs. Never gated. |
| `GET /slices/requirements/{id}` | Returns the FR7 scoped slice: a single FR or NFR by surrogate id. Never gated. |
| `GET /slices/products/{id}` | Returns the FR8 scoped slice: every FeatureSet, Feature, FR, NFR, LoadBearingDecision, and PointerArtifact beneath a Product. Never gated. |

Every gated endpoint above:
- requires `X-Krill-Session-Id` (`api/handlers/gate.go`'s `RequireSession`) — rejects with 401 if missing/unknown;
- takes exactly one parent reference as a request field (never a list) — an unrecognized extra field is rejected with 400 (strict JSON decoding);
- writes `scope_id` from the session's scope (LB1) — never a client-supplied field;
- rejects a nonexistent or cross-scope parent with 400, and a scope-qualified duplicate name with 409 (never a 500 for either).

The four `GET /slices/...` endpoints above are read-only and carry no
`RequireSession` gate (FR3's `init` gate is write-only) — see
`ARCHITECTURE.md` "The scoped-slice query" for the shared `slice.Document`
response shape (FR9) all four return.

## Delivery-axis endpoints (M3, issues #2683-#2689)

M3 adds the delivery axis on top of the spec entities above: milestone
authoring, milepebbles, status history, per-item shipment, re-cut, the
backlog bucket, and abandon. See `ARCHITECTURE.md` "M3's delivery axis,
end to end" for the design; every endpoint here follows the same gating
rules the table above states (`RequireSession` on every write, never on a
read) unless noted otherwise.

| Endpoint | Description |
|----------|-------------|
| `POST /milestones` | Creates a milestone under a Product with an outcome sentence and an optional FR budget (FR1, FR2, issue #2683). Body: `{"product_id", "name", "outcome", "fr_budget"?}`. Gated. Returns `{"id": "<uuid>"}`. The 12-FR default budget applies per milepebble, so a milestone itself has no cap. |
| `POST /milestones/{id}/fr-budget` | Revises a milestone's or milepebble's FR budget (FR2) — the current value after this call is the only one that reads back; the prior value is not resurrected. Gated. |
| `POST /milestones/{id}/delivers` | Adds a Feature or LoadBearingDecision to a milestone's Delivers set (LB6 — an `entity_milestone` row, never a column on the entity). Idempotent. Gated. |
| `POST /milestones/{id}/must-not-foreclose` | Adds a LoadBearingDecision to a milestone's Must-not-foreclose set, the same association mechanism as Delivers, discriminated by `relation`. Idempotent. Gated. |
| `POST /milestones/{id}/deferrals` | Records one deliberately-deferred item on a milestone, with a required destination (FR1). Gated. |
| `GET /milestones/{id}` | Returns a milestone's authoring fields, Delivers/Must-not-foreclose association sets, and deferrals. Never gated. |
| `POST /milestones/{id}/milepebbles` | Cuts a new milepebble from a milestone (FR3, issue #2684). Body: `{"name", "outcome", "fr_budget"?}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /milepebbles/{id}/delivers` | Adds an entity to a milepebble's Delivers set — rejected if the entity is not already in the parent milestone's own Delivers set (FR3's subset invariant). Gated. |
| `POST /milepebbles/{id}/discovered-scope` | Lands mid-milestone discovery as a real Feature or Requirement row, associated to the milepebble and, in the same transaction, to its parent milestone's Delivers set (FR4). Gated. |
| `GET /milepebbles/{id}` | Returns a milepebble's own fields and Delivers set. Never gated. |
| `GET /milestones/{id}/milepebbles` | Lists a milestone's milepebbles in position order, each with its `fr_budget`. Never gated. |
| `POST /milestones/{id}/status` | Appends a status transition for a milestone or milepebble (FR8, FR9, issue #2685) — a re-affirmation of the current status still appends a new row. Gated. |
| `GET /milestones/{id}/status` | Returns the current (latest) status, or "not started" when no transition has ever been recorded. Never gated. |
| `GET /milestones/{id}/status/history` | Returns every status transition in chronological order, each with its actor and timestamp (FR12). Never gated. |
| `POST /milestones/{id}/shipped` | Records that a specific delivered entity has shipped as part of this container (FR10, issue #2686). Gated. |
| `GET /milestones/{id}/delivery` | Returns the shipped/unshipped breakdown of a container's Delivers set, as typed entities (FR10). Never gated. |
| `POST /delivery/move` | Re-cuts not-yet-shipped scope between milestones, milepebbles, or the backlog bucket (FR5, issue #2687) — refuses (writing nothing) if any entity is already shipped in its from-container. Gated. |
| `GET /products/{id}/backlog` | Returns a product's backlog bucket: its `milestone_ref` id (usable as `POST /delivery/move`'s `to`) plus its contents as typed entities. Creating the bucket on a product's first read, so the id is nameable before anything has been moved in. Never gated. |
| `POST /milestones/{id}/abandon` | Marks a milestone or milepebble abandoned, sweeping its not-yet-shipped scope into the backlog bucket in one transaction; cascades to every live milepebble when the target is a milestone (FR6, issue #2688). Not reversible — there is no un-abandon endpoint. Gated. |
| `GET /products/{id}/delivery` | Returns every milestone and milepebble under a product, filtered by status (FR11, issue #2689) — an empty filter means "all". Never gated. |
| `GET /products/{id}/task-progress` | Returns a product's per-container task progress in one read: for every milestone and milepebble in scope (`?scope=incomplete` by default, or `milestone`/`milepebble` with `container_id`), the total task count, the count in each of the five lanes, the Done count, and the cancelled count (FR 59f664ff). A milestone's counts include its milepebbles' tasks; a container with no tasks reports `total: 0` with `has_tasks: false`. Cancelled tasks count in the total and in the lane they were left in, never in `done`. **The container rows are not additive:** a milestone's row already covers its milepebbles' tasks, so a consumer must never derive a product-wide task total by summing `containers[].total` — read `GET /products/{id}/tasks/count` for that figure instead. Never gated. |

The MCP surface below mirrors every endpoint above one-to-one (same
persona/session rules as the design-session tools) — see "Design-session
MCP surface" below for the mount and auth pattern these delivery-axis
tools share.

| Tool | Wraps |
|------|-------|
| `create_milestone`, `set_fr_budget`, `add_delivers`, `add_must_not_foreclose`, `add_deferral`, `get_milestone` | `MilestoneAuthoringStore` (FR1, FR2, LB6) |
| `create_milepebble`, `add_milepebble_scope`, `add_discovered_scope`, `list_milepebbles` | `MilestoneAuthoringStore` (FR3, FR4) |
| `set_milestone_status`, `get_milestone_status`, `get_milestone_status_history` | `MilestoneStatusEventStore` (FR8, FR9, FR12) |
| `mark_delivered_item_shipped`, `get_delivery_breakdown` | `DeliveryShipmentStore` (FR10) |
| `move_delivery_scope`, `get_backlog` | `RecutStore` (FR5) |
| `abandon_milestone` | `AbandonStore` (FR6) |
| `list_product_delivery` | `slice.Querier.ListProductDelivery` (FR11) |
| `amend_milepebble` | `AmendStore.AmendMilepebble` (FR c3455d39) -- replaces name + outcome as a new SCD2 revision under the same id; FR budget, status history and delivery axis untouched. Also `POST /milepebbles/{id}/amend`. |
| `amend_note` | `TaskStore.AmendNote` (FR e18afe39) -- appends a new note row superseding the old (retained, linked by `supersedes_note_id`, migration 030); the new row keeps kind and lifecycle status. Also `POST /notes/{id}/amend`. |

## Work-axis endpoints (M4, issues #2719-#2728)

M4 adds the work axis on top of the milestones/milepebbles above: a task
scoped to exactly one milepebble (or to a milestone directly when it has
no milepebble cut), dependency declaration, claim/heartbeat/complete/
abandon on a task's current claim, a lease-expiry reclaim sweep, and flat,
immutable notes against a task or any spec-axis entity. See
`ARCHITECTURE.md` "The work axis (M4): task, claim, lease, attempt, note"
for the design; every endpoint here follows the same gating rules the
tables above state (`RequireSession` on every write, never on a read)
unless noted otherwise.

| Endpoint | Description |
|----------|--------------|
| `POST /tasks` | Creates a task under a milepebble or milestone, with a lane sequence and starting lane (FR1). Body: `{"milestone_id", "title", "body"?, "lane_sequence", "starting_lane"}`. Gated. Returns `{"id": "<uuid>"}`. |
| `POST /tasks/{id}/dependencies` | Declares that a task depends on one or more other tasks (FR2). Body: `{"depends_on_task_ids"}`. Gated. |
| `GET /tasks/{id}/dependencies` | Lists the task ids a task depends on. Never gated. |
| `GET /milestones/{id}/tasks` | Lists every task scoped to a milepebble (or uncut milestone), oldest-created first, as `{"tasks": [{"id", "title", "current_lane", "attempt_count", "has_live_claim"}]}` — task discovery without already knowing ids (issue #2941). Never gated. |
| `GET /tasks/{id}` | Returns the task's payload document (current lane, live claim if any, dependency and note summaries) — the same document claim/complete/abandon return, whether or not a claim is currently live (FR4/FR10). Never gated. |
| `POST /tasks/{id}/claim` | Claims a task for the caller's session, mints a lease, and records one attempt — race-safe via a row lock, not an application mutex (FR3/FR5). Gated. Returns the task payload document. |
| `POST /tasks/{id}/heartbeat` | Extends the caller's current claim's lease (FR6). Body: `{"claim_id"}`. Gated. Rejects a stale/superseded claim id with 409, never a silent no-op. Returns `{"task_id", "claim_id", "extended_to"}`. |
| `POST /tasks/{id}/complete` | Reports a pass/fail verdict against the claim the caller holds — krill, not the caller, decides whether the task advances or reverts one lane (FR8). Body: `{"claim_id", "verdict", "summary"?}`; a caller-supplied destination lane field is rejected outright. Gated. Returns the task payload document. |
| `POST /tasks/{id}/abandon` | Releases the claim the caller holds without reporting a verdict — `current_lane` is unchanged, and the abandon counts as an attempt against the same cap reclaim enforces (FR9). Body: `{"claim_id", "reason"?}`; a caller-supplied verdict field is rejected outright. Gated. Returns the task payload document. Distinct from the delivery-axis `POST /milestones/{id}/abandon` above. |
| `POST /tasks/reclaim` | Sweeps the caller's own scope for lease-expired tasks and reclaims them, or reclaims one named task instead (FR7). Body: `{"task_id"?}` (empty/absent sweeps the whole scope). Gated. Returns `{"reclaimed": [{"task_id", "cap_exhausted"}]}`. |
| `POST /notes` | Records a flat, immutable note against a task or a spec-axis entity — any Agent, claimant or not (FR11/FR12). Body: `{"task_id"?, "entity_kind"?, "entity_id"?, "kind", "body"}` (exactly one of `task_id` or `entity_kind`+`entity_id`). Gated. Never accepts a status/lifecycle field. |
| `GET /tasks/{id}/notes` | Lists every note recorded against a task. Never gated. |
| `GET /{products,feature-sets,features,requirements,load-bearing-decisions}/{id}/notes` | Lists every note recorded against that spec-axis entity, oldest first, any lifecycle status; scope resolved from the entity. Returns `{"entity_kind", "entity_id", "notes"}`. Never gated. |

The MCP surface below mirrors every endpoint above one-to-one, mounted on
its own `/mcp/work` server (`krill/mcp/tools`' `RegisterWorkAll`) rather than
the `/mcp/design` mount the delivery-axis tools above use — so the
`krill-work` Claude Code plugin (see "Claude Code plugins" below) never
needs the design-session/milestone/delivery write surface just to reach
its own task-lifecycle verbs. Every write tool still requires the same
krill-session-derived subject pair. `get_task`, `list_tasks`, and
`abandon_task` are the deliberate exception: all three also mount on
`/mcp/design`, so a `krill-design` caller keeps ad hoc task
discovery/read/cleanup access (`get_task`/`list_tasks` need no session at
all — ungated reads).

| Tool | Kind | Wraps | Persona | Mount(s) |
|------|------|-------|---------|----------|
| `create_task` | write | `TaskStore.CreateTask` (FR1) | Swarm Operator | `/mcp/work` |
| `declare_task_dependencies` | write | `TaskStore.DeclareDependency` (FR2) | Swarm Operator | `/mcp/work` |
| `get_task` | read | `work.Assembler.Assemble` (FR4, FR10) | any resolved persona | `/mcp/work`, `/mcp/design` |
| `list_tasks` | read | `TaskStore.ListTasksByMilestone` (issue #2941) | any resolved persona | `/mcp/work`, `/mcp/design` |
| `list_product_tasks` | read | `TaskStore.ListProductTasks` (FR cfcd1104) -- one paged, filterable list of a product's tasks over its incomplete milestones, one milestone, or one milepebble | any resolved persona | `/mcp/work` |
| `get_product_task_progress` | read | `TaskStore.SummarizeProductTaskProgress` (FR 59f664ff) -- one read of a product's per-container task totals, per-lane counts and Done counts, so "N of M tasks done" never costs a read per container | any resolved persona | `/mcp/work` |
| `claim_task` | write | `TaskStore.ClaimTask` (FR3, FR5) | Agent | `/mcp/work` |
| `heartbeat_task` | write | `TaskStore.Heartbeat` (FR6) | Agent | `/mcp/work` |
| `complete_task` | write | `TaskStore.CompleteTask` (FR8) | Agent | `/mcp/work` |
| `abandon_task` | write | `TaskStore.AbandonClaim` (FR9) | Agent | `/mcp/work`, `/mcp/design` |
| `record_note` | write | `TaskStore.RecordNote` (FR11, FR12) | Agent | `/mcp/work` |
| `transition_note_lifecycle` | write | `TaskStore.TransitionNoteLifecycle` (M5, FR11, issue #2874) | any resolved persona | `/mcp/work` |
| `list_entity_notes` | read | `TaskStore.ListNotesForEntity` via `handlers.ListEntityNotes` | any resolved persona | `/mcp/design` |

`declare_task_dependencies`/`get_task`/`heartbeat_task`/`complete_task`/
`abandon_task`/`record_note`/`transition_note_lifecycle` return the same
wire types their HTTP counterparts above do (`handlers.IDResponse`,
`work.Payload`, or `handlers.HeartbeatResponse`), never a bespoke MCP-only
shape (LB7). There is no MCP tool for `POST /tasks/reclaim`,
`GET /tasks/{id}/dependencies`, or `GET /tasks/{id}/notes` in this
milestone — those three stay HTTP-only. `transition_note_lifecycle`
mounts here, on `/mcp/design`, not on the Swarm-Operator-only `/mcp/ops`
below — FR11 says any persona may transition a note's lifecycle, the same
"any Agent, claimant or not" posture `record_note` already has.

## Escalation/intervention/console endpoints (M5, issues #2867-#2877)

M5 adds the escalation/intervention/console axis on top of the work axis
above: automatic escalation when a task thrashes lanes or exhausts its
attempt cap, manual escalation, the operator verbs that resolve or
terminate an escalation, note lifecycle status, and four console queries
that answer "what is claimed, stuck, dead-lettered, or open" from krill
alone. See `ARCHITECTURE.md` "The escalation/intervention/console axis
(M5)" for the design; every write endpoint here still requires
`X-Krill-Session-Id` (`RequireSession`) exactly like every other write
endpoint above — the **Swarm Operator persona restriction** FR6-FR9 name
is enforced only on the MCP side (`/mcp/ops`, below), never on HTTP.

| Endpoint | Description |
|----------|-------------|
| `POST /tasks/{id}/release` | Force-closes the active lease on a claimed task, independent of lease expiry (FR8). Counts as an attempt against the same cap `claim`/`reclaim`/`abandon` enforce; recording the attempt-cap escalation in the same call if that increment reaches it. Body: `{"reason"?, "expected_claim_id"?}`. Optional `expected_claim_id` carries the claim the caller's own row read returned: a supplied id that is no longer current — including the task holding none — is refused with `ErrObservedStateMismatch` and 409, before anything is written. Omitted, the call is unguarded. Gated. Returns the task payload document. |
| `POST /tasks/{id}/escalate` | Manually escalates a task at any time (FR9) — the same `task_escalation_event` shape FR2/FR3 record automatically, but `reason: "manual"` and no triggering counter. Force-closes any open claim and counts that force-close as an attempt; refuses an already-escalated task (`ErrTaskEscalated`, never a silent no-op) and a cancelled one. Body: `{"reason"?, "expected_claim_id"?}`. Optional `expected_claim_id` carries the claim the caller's own row read returned: a supplied id that is no longer current — including the task holding none — is refused with `ErrObservedStateMismatch` and 409, before anything is written. Omitted, the call is unguarded. Gated. Returns the task payload document. |
| `POST /tasks/{id}/requeue` | Returns an escalated task to claimable (FR6) — resets exactly the counter named by the resolved escalation's own reason, preserves the held lane, and never counts as an attempt itself. Refuses a task with no active escalation and a cancelled one. Body: `{"reason"?, "expected_escalation_id"?}`. Optional `expected_escalation_id` carries the escalation the caller's own row read returned: a supplied id that is no longer current — including the task holding none — is refused with `ErrObservedStateMismatch` and 409, before anything is written. Omitted, the call is unguarded. Gated. Returns the task payload document. |
| `POST /tasks/{id}/cancel` | Moves a task — escalated or not — to a dead-lettered terminal state a later `requeue` can never reopen (FR7), distinct from lane `Done`. Force-closes any open claim; refuses an already-cancelled task. Body: `{"reason"?, "expected_claim_id"?, "expected_escalation_id"?}`. Optional `expected_claim_id`/`expected_escalation_id` carries the claim or escalation the caller's own row read returned: a supplied id that is no longer current — including the task holding none — is refused with `ErrObservedStateMismatch` and 409, before anything is written. Omitted, the call is unguarded.  Gated. Returns the task payload document. |
| `POST /notes/{id}/lifecycle` | Transitions a note's lifecycle status — `noted` → `carried-over`/`deferred`/`closed`, or back (FR11). Open to any persona, the same "no claim/ownership check" posture `POST /notes` already has. Body: `{"status"}`. Gated (session only, no persona restriction). |
| `GET /console/claimed` | Returns every currently-claimed task (FR4) with claimant (acting/on-behalf-of subjects and session id), lane, lease expiry, attempt count, title, and delivery reference — one row per live claim, soonest lease to lapse first, so the claim about to need intervention reads first. See `ARCHITECTURE/31-escalation-console-m5.md` for why this one query joins `task`, `task_claim`, and `milestone_ref`. Query params: `scope_id` (required), `page_size`, `page_token`. Never gated (read-only). |
| `GET /console/escalated` | Returns every escalated task in a scope (FR5) — reason, triggering counter/cap (`null` for manual), the held lane, summary counts (attempt count, failing-verdict count, note count), and the most recent verdict where knowable — never the task's full attempt/verdict/note history inline. Query params: `scope_id` (required), `page_size`, `page_token`. Never gated. |
| `GET /console/cancelled` | Returns every cancelled task in a scope (FR10) — title, delivery reference, and the cancellation's own acting/on-behalf-of subjects and timestamp. Query params: `scope_id` (required), `page_size`, `page_token`. Never gated. |
| `GET /console/notes` | Returns every note still at status `noted` in a scope (FR12), across both target shapes (a task, or a spec-axis entity) — never a note that has been carried over, deferred, or closed. Query params: `scope_id` (required), `page_size`, `page_token`. Never gated. |
| `GET /console/claimed/count` | The claimed queue's full size (FR c4ab6c68) — `{"count": N}`, the number of rows `GET /console/claimed` would return **unpaged** under the same query params, never the length of one page. Takes the same `scope_id`, `product_id`, `milestone_id` (and accepts and ignores the paging pair) as its list. A count the store cannot compute is a 500, never a `0`. Never gated. |
| `GET /console/escalated/count` | The escalation queue's full size, as above — also takes `reason`. Never gated. |
| `GET /console/cancelled/count` | The cancelled queue's full size, as above. Never gated. |
| `GET /console/notes/count` | The open-notes queue's full size, as above. Per-product figures from this endpoint do **not** sum to the scope-wide one: an open note on a since-voided spec entity belongs to no product, so a console shows the current product's own figure and never derives a scope-wide total from per-product ones. Never gated. |
| `GET /console/overview` | Every console Overview figure in one call (FR c4ab6c68) — the four queue sizes plus escalations recorded in the last hour, claims whose lease expires within 10 minutes, and open notes of kind `scope-note`. The same `scope_id`/`product_id`/`milestone_id`/`reason` narrowing as above, applied to all four queues at once. A figure the store cannot count fails the whole read rather than reporting that figure as `0`. Never gated. |
| `GET /products/{id}/tasks/count` | The "Y" in "Showing X of Y tasks" (FR c4ab6c68) — the number of rows `GET /products/{id}/tasks` would return unpaged under the same `scope`/`container_id`/`lane`/`only_stuck` filters. A container outside the product is refused (404), never answered as `0`. Never gated. |

All four `GET /console/...` queries share one paging contract (NFR6): a
caller-supplied `page_size` (default 25, clamped to a max of 100) and an
opaque `page_token` from the prior page's `next_token` — see
`ARCHITECTURE.md`'s "console paging contract" section for the full
keyset/continuation-token design, including why a token is rejected when
resumed against a different scope than the one that issued it. The four
`/console/*/count` endpoints and `/console/overview` take the same query
string but ignore the paging pair entirely: a count is always of the whole
filtered set, never of a page.

The MCP surface below is a **separate, Swarm-Operator-only mount**,
`/mcp/ops`, not `/mcp/design` — see "Operator MCP surface" below.

| Tool | Kind | Wraps |
|------|------|-------|
| `release_task` | write | `TaskStore.ReleaseLease` (FR8) |
| `escalate_task` | write | `TaskStore.EscalateTask` (FR9) |
| `requeue_task` | write | `TaskStore.RequeueTask` (FR6) |
| `cancel_task` | write | `TaskStore.CancelTask` (FR7) |
| `list_claimed_tasks` | read | `TaskStore.ListClaimedTasks` (FR4) — one row per live claim, soonest lease to lapse first; see `GET /console/claimed` above |
| `list_escalated_tasks` | read | `TaskStore.ListEscalatedTasks` (FR5) |
| `list_cancelled_tasks` | read | `TaskStore.ListCancelledTasks` (FR10) |
| `list_open_notes` | read | `TaskStore.ListOpenNotes` (FR12) |
| `count_claimed_tasks` | read | `TaskStore.CountClaimedTasks` (FR c4ab6c68) — takes the same `scope_id`/`product_id`/`milestone_id` as `list_claimed_tasks` |
| `count_escalated_tasks` | read | `TaskStore.CountEscalatedTasks` — same filters as `list_escalated_tasks`, `reason` included |
| `count_cancelled_tasks` | read | `TaskStore.CountCancelledTasks` — same filters as `list_cancelled_tasks` |
| `count_open_notes` | read | `TaskStore.CountOpenNotes` — same filters as `list_open_notes`; per-product figures are not additive |
| `console_overview_counts` | read | `TaskStore.CountConsoleOverview` — the four queue sizes and the three sub-line figures in one call |
| `count_product_tasks` (on `/mcp/work`) | read | `TaskStore.CountProductTasks` — the "Y" in "Showing X of Y tasks" |

Each `count_*` tool takes the **same filter set as the list tool it
counts** — that pairing is the contract, not a convenience: a count
narrowed differently from the list beside it would answer a question
nobody asked. All of them accept `page_size`/`page_token` for parity and
ignore them; a count is always of the whole filtered set, never of a page.
A count the store cannot compute is a tool error, never a `0`.

Every write tool above returns the same task payload document
(`work.Payload`) its HTTP counterpart does; every read tool mirrors its
HTTP counterpart's response 1:1 (LB7), via `krill/api/handlers/console.go`'s
exported wire types.

## Local development

```sh
# Build everything in the domain
bazel build //krill/...

# Run the migrate job directly against a local Postgres
PG_DATABASE_URL=postgres://postgres:password@localhost:5432/krill?sslmode=disable \
  bazel run //krill/migrate

# Run api
PG_DATABASE_URL=postgres://postgres:password@localhost:5432/krill?sslmode=disable \
  bazel run //krill/api
curl http://localhost:8080/healthz

# Read a scoped spec slice (FR5-FR9) -- same call shape for all four
# granularities, only the path segment and id change:
curl -H "Authorization: Bearer $KRILL_TOKEN" http://localhost:8080/slices/products/<product-id>

# Mint a session, then import a product's doc set (issue #2492)
SESSION_ID=$(curl -s -X POST http://localhost:8080/sessions/init \
  -H "Authorization: Bearer $KRILL_TOKEN" \
  | jq -r .session_id)
PG_DATABASE_URL=postgres://postgres:password@localhost:5432/krill?sslmode=disable \
  bazel run //krill/importer/cmd:import -- --path krill --session-id "$SESSION_ID" \
  --source-revision "$(git rev-parse HEAD)"
```

`--source-revision` is required (FR12, NFR3, issue #2548): the commit SHA
`--path` was imported from, recorded on the `import_completion` row for
the audit trail only -- krill does not shell out to git itself, so the
caller supplies it. A second `import` run for a `--path` already recorded
as complete for the resolved session's scope refuses before parsing
anything; see `ARCHITECTURE.md` "The markdown importer and the
delivery-axis association" for the one-time, one-way guarantee.

`$KRILL_TOKEN` is a Keycloak access token with the operator role. Or bring up the whole domain (Postgres + migrate + api) via Tilt (the Tiltfile runs api with `KRILL_ENV=dev` and a static `KRILL_DEV_AUTH_TOKEN`, and `ui` forwards it, so UI writes work locally; for curl use `KRILL_TOKEN=krill-dev-token`):

```sh
cd krill && tilt up
```

See [`ENV.md`](ENV.md) for every environment variable `migrate` and `api`
read, and [`ARCHITECTURE.md`](ARCHITECTURE.md) for the component map and
the `scope` table's design rationale.

## Importing whagent_net's brief (FR11, issue #2549)

whagent_net's product brief (`whagent_net/PRODUCT.md` + `whagent_net/product/*.md`)
already follows the layout `krill/importer` parses. An Operator/Admin runs
the same `import` CLI described above, pointed at `whagent_net` instead of
`krill`:

```sh
SESSION_ID=$(curl -s -X POST http://localhost:8080/sessions/init \
  -H "Authorization: Bearer $KRILL_TOKEN" \
  | jq -r .session_id)
PG_DATABASE_URL=postgres://postgres:password@localhost:5432/krill?sslmode=disable \
  bazel run //krill/importer/cmd:import -- --path whagent_net --session-id "$SESSION_ID" \
  --source-revision "$(git rev-parse HEAD)"
```

This is a one-pass, one-time import (FR12, NFR3, issue #2548): a second run
against the same `--path` for the same session's scope refuses before
parsing anything.

**Expected report shape.** The printed report has two parts:

1. One line per entity created, exactly as the M1 self-import prints
   (`[<kind>] <source id> <name> -> <entity id>`) -- one for every persona,
   load-bearing decision, non-goal, capability, and milestone
   `whagent_net`'s brief defines.
2. A trailing **Coverage** section (FR11): a per-source-file count of
   recognized-but-unmapped items. `0` everywhere is the expected result for
   `whagent_net`'s current brief -- confirmation that nothing was lost in
   the import. A non-zero count fails the command (non-zero exit) unless
   rerun with `--allow-unmapped`, which downgrades it to a logged WARNING
   and proceeds anyway; never mistake a partial import for a complete one
   by rerunning with that flag out of habit.

See `ARCHITECTURE.md` "The markdown importer" for why `whagent_net` is the
first product krill holds that krill did not author.

## MCP spec surface (FR10/NFR1, issue #2494)

`mcp` exposes the FR5-FR9 scoped-slice query over MCP at `/mcp/spec` --
any MCP-capable harness (Claude Code today) reaches it with no
krill-specific harness code. Every tool is a thin wrapper over
`krill/slice`'s query layer (LB7): it returns `slice.Document` unchanged,
never a bespoke per-tool projection.

| Tool | Wraps | Description |
|------|-------|-------------|
| `get_feature_set_slice` | `slice.Querier.GetFeatureSetSlice` (FR5) | A FeatureSet, its Features, their FRs/NFRs, and only the LoadBearingDecisions attached to that FeatureSet. |
| `get_feature_slice` | `slice.Querier.GetFeatureSlice` (FR6) | A Feature and its FRs/NFRs. |
| `get_requirement_slice` | `slice.Querier.GetRequirementSlice` (FR7) | A single FR or NFR by surrogate id alone. |
| `get_product_slice` | `slice.Querier.GetProductSlice` (FR8) | Every FeatureSet, Feature, FR, NFR, and LoadBearingDecision beneath a Product. |

Every tool takes `{"id": "<uuid>"}` -- the surrogate id (LB2) of the
entity to slice from. None is gated by `init`/session (FR3's gate is
write-only); every call still requires an authenticated persona (see
below). No write tool is registered on this endpoint in M1.

**Auth (NFR1)** -- both front doors mounted at `/mcp/spec`, each
independently env-gated (see `ENV.md`), authorized by **persona** (Swarm
Operator / Requirement Contributor / Agent), never individual identity:

- human callers via `//libs/go/auth` (OAuth2-capable) -- resolves to
  `PersonaSwarmOperator` in M1 (see `krill/mcp/server/auth.go`'s doc
  comment for why no second human persona is distinguished yet);
- agent callers via the `//libs/go/whagent` verifier -- resolves to
  `PersonaAgent` unconditionally.

Both doors also exist at `/mcp`, but there a token must name the exact URL
requested, so a token for the original mounts does not work there (see
"Filtered MCP endpoint" below).

See `ARCHITECTURE.md` "The MCP spec surface" for the full design.

## Design-session MCP surface (FR1-FR10 over MCP, NFR4, issue #2547)

`mcp` also exposes the design-session/mediated-intake HTTP surface above
over MCP, at its own mount, `/mcp/design` -- never on `/mcp/spec`, and
never reachable from it. This is krill's first MCP **write** surface.

| Tool | Kind | Wraps | Persona |
|------|------|-------|---------|
| `open_design_session` | write | `DesignSessionStore.Open` (FR1, FR8) | any resolved persona |
| `append_revision_event` | write | `RevisionEventStore.Append` (FR2-FR4, FR7) | any resolved persona |
| `propose_entities` | write | `MediatedWriteStore.ProposeEntities` (FR9, FR10, NFR2) | **Agent only** |
| `get_design_session` | read | session + ordered revision log (FR2) | any resolved persona |
| `get_design_session_slice` | read | `slice.Querier.GetEntitySetSlice` over the session's id union (FR5) | any resolved persona |
| `list_open_questions` | read | derived open-question view (FR6) | any resolved persona |
| `list_product_design_sessions` | read | `DesignSessionStore.SummarizeByProduct` -- one product's sessions with derived stage and open-question counts | any resolved persona |

Every write tool takes a `krill_session_id` field -- the same id
`POST /sessions/init` mints and the HTTP surface's `X-Krill-Session-Id`
header carries, validated the same way (`api/handlers/gate.go`'s
`RequireSession`) but as an ordinary input field, since an MCP tool call
has no header to carry it. `propose_entities` is the one tool restricted to
the Agent persona (via the whagent-net front door): FR9/FR10's mediated
write requires a producer-role Agent acting on a Requirement Contributor's
behalf, which a human acting for itself can never satisfy. Every response
is one of `krill/api/handlers`' own exported types, or (`get_design_session_slice`)
`slice.Document` itself, unchanged (LB7) -- never a bespoke MCP-only shape.

See `ARCHITECTURE.md` "The design-session MCP surface" for the full design.

## Operator MCP surface (M5, issues #2867-#2876)

`mcp` also mounts a third, pre-filtered endpoint, `/mcp/ops`, alongside
`/mcp/spec` and `/mcp/design` -- the surface FR6-FR9's operator verbs
(`release_task`, `escalate_task`, `requeue_task`, `cancel_task`) and
FR4/FR5/FR10/FR12's console queries (`list_claimed_tasks`,
`list_escalated_tasks`, `list_cancelled_tasks`, `list_open_notes`) all
register onto -- see "Escalation/intervention/console endpoints" above
for each tool's own description.

**Auth -- Swarm Operator only.** Both front doors (auth/human,
whagent-net/agent) are mounted at `/mcp/ops` exactly as they are at the
other two mounts, but every tool registered here -- read or write, via
`krill/mcp/server/registry.go`'s `RegisterOpsRead`/`RegisterOpsWrite` --
additionally requires the caller's persona to be `PersonaSwarmOperator`;
any other resolved persona (`PersonaRequirementContributor`,
`PersonaAgent`) is rejected before the tool handler runs. This is the one
place the Swarm Operator restriction FR6-FR9 name lives: M5's mutating
HTTP endpoints keep using the existing `gate(...)` write gate
(`api/routes.go`, `api/handlers/gate.go`) unchanged, which has no persona
concept at all.

See `krill/mcp/server/transport.go`'s `opsMountPath` doc comment for the
full reasoning.

## Filtered MCP endpoint (`/mcp`)

`mcp` also serves every tool at one endpoint, `/mcp`. The URL decides which
tools a client sees:

| URL | Tools |
|-----|-------|
| `/mcp` | every krill tool |
| `/mcp?personas=spec,work` | the union of the named sets (`spec`, `design`, `work`, `ops`) |
| `/mcp?mode=readonly` | only tools that change nothing; combines with `personas` |

Every set includes `get_scope` and `list_products`, plus `init_session` when a
tool in it needs a krill session. An invalid filter gets 400 naming the invalid
part.

**Tokens.** `/mcp` accepts only a token bound to the exact URL requested,
filters included. A token from `POST /credentials` and one issued for the
original mounts are refused with 401.

**Agents.** A whagent-net token is accepted when its one audience is the
requested `/mcp` URL. whagent-net uses the tool server's configured URL as the
audience, so configure the full `/mcp` URL there, filters included. Slug order
and percent-encoding do not matter. A token for the base address or for another
filter gets 401. An agent may call the same tools it can on the original mounts,
narrowed by the filter.

**Connecting a client to `/mcp`.** Add the full URL, filters included, to the
MCP client, for example `http://localhost:8084/mcp?mode=readonly`. The first
request gets 401 and the client starts sign-in. Sign in with Keycloak; the
consent page names the URL the token will work for. Approve it. The token then
works only at that exact URL: another filter, the base address and the original
mounts all refuse it with 401. To end it, revoke it on the Credentials page
(`/account/credentials`); the client loses access at once.

**Creating a credential for a script.** On `/account/credentials`, choose
"Create credential", a name, and the tools: all tools, or any of `spec`,
`design`, `work` and `ops`, optionally read-only. The page shows the one `/mcp`
URL the credential works at and its expiry date, and shows the token once. Set
the URL and the token in the script's MCP client config. The credential works
only at that URL, for 30 days, and cannot be renewed; after 30 days its name
can be used again. A URL must be chosen, so no credential is created at the
base address or on an original mount.

**How long a sign-in lasts.** An access token works for one hour, and the
token response states it (`expires_in: 3600`). A client holding the renewal
token gets a new access token without a browser, and its open MCP session
continues. A sign-in ends when it has gone 30 days without a renewal, when it
is revoked, or when an old renewal token is reused after its replacement was
used. Then the client must sign in again. Revoking refuses the access token and
the renewal token at once. Renewal keeps the sign-in's role and URL and never
looks the user's role up again, so a role revoked elsewhere does not end a live
sign-in; revoke the sign-in on the Credentials page to end it.

Keep using the original mounts (`/mcp/spec`, `/mcp/design`, `/mcp/work`,
`/mcp/ops`) for clients already configured with them. Their sign-ins are
unchanged until the mounts are removed. The original mounts no longer get new
hand-made credentials; existing ones keep working until M16.

See `ARCHITECTURE.md` "The filtered `/mcp` endpoint" for the full design.

## The sign-in flow and the operator nav shell (`ui`)

`ui` mounts auth's OAuth2 authorization-server endpoints (`/authorize`,
`/token`, `/register`, and both discovery metadata documents) and the
Keycloak sign-in flow (`/login`, `/auth/callback`, `/logout`) they redirect
an unresolved caller to. This is what makes the auth (human) front door
on `mcp` actually usable end to end -- before `ui` existed, `/authorize`
had no `SignInURL` configured and any unresolved caller just got a 401
(see `ARCHITECTURE.md` "krill/ui and the auth front door").

Behind that sign-in, `ui` serves the persistent nav shell: a home page
plus one root per top-level area -- the ops console (`/ops`), the
design-session browser (`/design`), the spec+delivery browser (`/spec`) --
plus the credential widget at `/account/credentials`, all rendered inside
one shared chrome, which marks the link for the area being viewed. The
chrome is [`//libs/go/htmxui`](../../libs/go/htmxui)'s `Shell` (daisyUI 5
+ Tailwind 4 over pinned CDN tags, no bundler) wrapped by krill's own
`krill/ui/components/layout.templ`; `krill/ui/nav.go` keeps only the
nav-area table and the segment-boundary active-path rule, because
`htmxui.Shell` hardcodes no nav of its own.

Each area's real read surface has landed: the ops console's four read
views (claimed / escalated / cancelled / open notes) with the four task
interventions; the design-session browser (a product's session list, one
session's revision-event log and open questions) with the open-session and
follow-up writes; and the spec browser (product index, plus a per-product
tabbed Spec page whose four tabs are the capability map, load-bearing
decisions, personas and non-goals, and whose delivery/roadmap view is its
own area). Every view is a `templ` component under `krill/ui/pages/`, and
every mutating form is doubled so it works with and without JavaScript.
[`ui/README.md`](ui/README.md) is the guide to adding the next one.

`ui` also serves the two mutating actions an operator can perform -- `POST
/tasks/{id}/escalate` and `POST /design-sessions` -- each mounted behind
the sign-in gate plus the operator-identity resolver, so every write it
issues is attributed to the signed-in operator's real Keycloak `(iss, sub)`
and never to anything the browser supplies (see
`ARCHITECTURE/32-ui-write-identity.md`).

```sh
PG_DATABASE_URL=postgres://postgres:password@localhost:5432/krill?sslmode=disable \
  KRILL_UI_PUBLIC_URL=http://localhost:8085 \
  KRILL_MCP_PUBLIC_URL=http://localhost:8084 \
  KRILL_API_URL=http://localhost:8083 \
  bazel run //krill/ui
```

See `ENV.md` "`ui` (Keycloak sign-in shell, auth's `/authorize` front
end)" for every variable it reads.

## Claude Code plugins

`plugin/design/` (registered as `krill-design`) is the Claude Code plugin
layout that exposes MCP tools for the spec/design axis, mirroring
`whagent_net/plugin` / `audience_score_system/plugin`: `.mcp.json` /
`mcp_config.json` register `krill-mcp-tilt` (local Tilt,
`http://localhost:8084/mcp/spec`), `krill-mcp-dev`, and `krill-mcp-prod` for
the FR5-FR9 spec surface, plus (issue #2547) `krill-mcp-design-tilt`
(`http://localhost:8084/mcp/design`), `krill-mcp-design-dev`, and
`krill-mcp-design-prod` for the design-session surface above -- one entry
per mount per environment, since each is its own pre-filtered MCP endpoint.
It also carries the design-axis personas (`producer`/`architect`/`reviewer`/
`stakeholder`) and skills (`product`/`design`/`review`/
`stakeholder-meeting`/`loop-design-panel`), which call krill's own MCP tools
and record every design step, stakeholder round included, on the
DesignSession. See `plugin/shared/CONVENTIONS.md`.

`plugin/work/` (registered as `krill-work`) is the companion plugin for the
work/execution axis: `.mcp.json` / `mcp_config.json` register the same
`krill-mcp-{tilt,dev,prod}` spec servers plus `krill-mcp-work-{tilt,dev,prod}`
(the `/mcp/work` mount: task lifecycle, `record_note`, and the ungated
milestone/product discovery reads), plus the work-axis personas
(`planner`/`worker`/`validator`/`system-validator`/`mergepush`/`quick-task`)
and skills (`plan`/`implement`/`work-task`/`validate`/`loop-plan-implement-validate`).
Swimlane execution is entirely krill-native: tasks live under a krill
Milestone, and a missing Milestone is a hard stop ("cut the milestone
first"), never a GitHub issue/Project substitute. The only GitHub use is
`mergepush`'s code PRs. `quick-task` is the krill-aware lightweight persona
-- see its own file for why. See `plugin/shared/CONVENTIONS.md` for the
tool-by-tool contract.

`plugin/shared/` holds the `CONVENTIONS.md` and the `help`/`status`
persona/skill both plugins symlink in, so they never drift apart.

`plugin/data/` is the companion "-data" plugin, mirroring
`audience_score_system/plugin/data` / `leaflab/plugin/data`: direct
read-restricted crystaldba `postgres-mcp` access to the same `krill`
Postgres database `migrate`/`api`/`mcp` share, one server per environment
(`krill-pg-tilt`, `krill-pg-dev`, `krill-pg-prod` — see `ENV.md` "Postgres
MCP (Claude Code plugin)"). Registered as `krill-data`, unaffected by the
design/work split above.

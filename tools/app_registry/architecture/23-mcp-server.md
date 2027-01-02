# MCP server (`app-registry-mcp`)

`//tools/app_registry/mcp` is a streamable-HTTP MCP server exposing tools over
`app-registry-api`. It is a thin gRPC client like the CLI: no database, no
service account, no RabbitMQ connection, and no registry rules of its own.

## Components

| Path | Role |
|---|---|
| `mcp/main.go` | Binary: config, OIDC verifier, gRPC client, HTTP server, `logging.Shutdown` on every exit path |
| `mcp/server/server.go` | `NewServer` (tool registration + tracing middleware) and `NewHandler` (`/healthz`, RFC 9728 metadata, authenticated MCP endpoint) |
| `mcp/server/auth.go` | `HTTPAuth`, `CallerContext`, `ToolCallCaller` — inbound token verification and outbound forwarding |
| `mcp/server/client.go` | `RegistryClient` — gRPC stubs to `app-registry-api` via `libs/go/grpcclient` |
| `mcp/server/confirm` | Stateless preview/confirmation tokens and the `Gate` helper every mutating tool uses |
| `mcp/server/whoami.go` | `whoami` tool |
| `mcp/server/release.go` | `get_release` tool |
| `mcp/server/rollback.go` | `rollback` tool |
| `mcp/server/failure_logs.go` | `get_release_failure_logs` tool |
| `mcp/server/promote.go` | `promote` tool |
| `mcp/server/promotion.go` | `get_promotion` tool; `ReadPromotion` is the reusable read+mapping other tools summarise, over `readPromotionDetails`, the one `GetPromotionDetails` read every promotion tool shares |
| `mcp/server/consequence_report.go` | `get_consequence_report` tool — summarises the `get_promotion` read via `//tools/app_registry/consequence` |
| `mcp/server/promotion_history.go` | `get_promotion_history` tool |
| `mcp/server/urlref.go` | `ResolveRef` — turns a pasted web UI URL (`/releases/{id}`, `/promotions/{id}`) into an id; `PageURL` builds the reverse |
| `mcp/server/trigger_release.go` | `trigger_release` tool |
| `mcp/server/list_environments.go` | `list_environments` tool |
| `mcp/server/annotations.go` | `ReadOnlyAnnotations` / `DestructiveAnnotations` — the MCP tool annotations every registration sets |
| `mcp/server/list_apps.go` | `list_apps` and `list_charts` tools |
| `mcp/server/firmware_builds.go` | `list_firmware_builds` tool |
| `mcp/server/environment_state.go` | `get_environment_state` tool |

## Auth: bearer-token passthrough

1. `HTTPAuth` wraps the MCP endpoint in `sdkauth.RequireBearerToken`, verifying
   the caller's Keycloak token against `OIDC_ISSUER` with audience
   `OIDC_CLIENT_ID`. A missing or invalid token gets 401 with a
   `WWW-Authenticate` pointer to the protected-resource metadata (served only
   when `MCP_PUBLIC_URL` is set).
2. Each tool builds its outbound context with `CallerContext`, which attaches
   the caller's own token to the registry RPC. With no token it returns
   `ErrNoBearerToken` before any RPC is made.
3. `app-registry-api` enforces roles (see
   [13-authorization.md](13-authorization.md)) exactly as for a CLI or UI call.

There is **no service-account fallback**: the MCP server never holds a
credential of its own, so a tool can do nothing the caller couldn't do
directly. `/healthz` and the metadata endpoint are the only unauthenticated
routes.

## Preview and confirm

Every mutating tool wraps its registry write in `confirm.Gate`:

- **No `confirmation_token`** — Gate runs only the tool's preview (no
  registry write) and returns it with a token valid for 10 minutes.
- **Token present** — `Confirmer.Verify` must pass before the write runs.
  A token bound to a different tool, caller subject or argument set returns
  `ErrArgsDiffer`; past its window `ErrExpired`; altered `ErrMalformed`. None
  of these reach the registry.

The token is `base64url(claims).base64url(HMAC-SHA256)`, where claims hold
the tool name, caller subject (`CallerSubject`), expiry and a SHA-256 of the
canonical arguments (`confirm.Canonical`: sorted-key JSON of the full input
minus `confirmation_token`, so the idempotency key and any override
acknowledgement are bound). Nothing is stored, so tokens survive restarts
and work across replicas sharing `CONFIRM_SIGNING_KEY`.

The streamable-HTTP handler runs `Stateless` (no `Mcp-Session-Id`), so a
request can land on any replica; with in-memory sessions a multi-replica
deployment answers `404 session not found` once a client's next request
reaches a different pod.

## Observability

`main.go` configures `libs/go/logging` with `EnableOTLP` and `EnableTracing`.
`mcpobs.NewHTTPHandler` wraps the HTTP server, and
`mcpobs.ToolCallMiddleware` (registered last, so outermost) emits one span and
log line per tool call — including refused calls — tagged with the caller
from `ToolCallCaller`.

## Tools

| Tool | What it does |
|---|---|
| `whoami` | Read-only: returns the caller's subject, registry `roles` (`[]` when none) and `environments` in rank order, each `{key, can_promote}`, straight from `GetCallerAccess` -- the server evaluates the same check `Promote` enforces |
| `get_release` | Read-only: a release run by id or pasted `/releases/{id}` URL — `GetRelease` plus one `GetBuild` per distinct build for the commit, as the UI page does. Returns per-target state, error detail, build (`/builds/{workflow_run_id}`) and commit links, the server-derived `artifact_id` Promote accepts (a succeeded target without one is marked `nothing_new_to_promote`), the resolved plan, and a run-level `terminal` flag (every target succeeded or failed) |
| `rollback` | Mutating, preview/confirm: rolls an app, chart or firmware (named by `artifact_id` — read back via `GetArtifact` plus `GetApp`, or `ListCharts` for a chart — or by `owner_full_name`+`kind`) in an environment back to its previously current artifact via `Rollback`. Preview is a dry-run `Rollback` as the caller with the caller's reason unchanged (the registry's above-dev reason rule applies, not tightened), returning the from/to transition; no prior promotion fails with nothing changed; result is the new promotion id and `/promotions/{id}` URL. Idempotent on `idempotency_key` |
| `get_release_failure_logs` | Read-only: a release run's failed-build logs by id or pasted `/releases/{id}` URL — one `GetReleaseFailureLogs` call (the registry server holds the GitHub credential; the MCP holds none). Per failed build: failing job and step, the last 200 lines of the step log, the targets sharing that build (with their error detail) and the GitHub Actions link; or `unavailable.reason` (`logs_expired`, `build_never_started`, `github_unreachable`, `credential_missing_or_expired`, `failed_after_build`) with detail, still with the link |
| `promote` | Mutating, behind `confirm.Gate`: promotes an `artifact_id` (as `get_release` returns it) to an environment. Preview is `GetArtifact` plus a dry-run `Promote` as the caller, giving the from/to transition; an image of a chart-deployed app (`PROMOTABILITY_VIA_CHART`, the UI's RequireOverride) is dry-run with `allow_override` and flagged `override_required` with the reason. A confirmed call without `acknowledge_override` on such an artifact is refused before any write. `reason` is passed through unchanged (the registry requires it only above dev); `idempotency_key` is forwarded, so a retry returns the original promotion. Result: promotion id, `/promotions/{id}` URL, state as returned, and `terminal` (`pending_approval` is not terminal) |
| `get_promotion` | Read-only: a promotion by id or pasted `/promotions/{id}` URL — the `GetPromotionDetails` read the promotion detail page makes. Returns requester, request time, from/to versions, writeback outcome, the full ArgoCD sync/health history (oldest first), the derived `sync_outcome`, and a `terminal` flag (sync settled as `synced_healthy`/`sync_failed`, or state `failed`/`superseded`); `pending_approval` is a distinct, non-terminal state |
| `trigger_release` | Mutating, gated by `confirm.Gate`: `domain` or `apps`/`charts` (exactly one) plus a required `idempotency_key`. Resolves targets with `releasescope.ResolveSelections` — the UI picker's resolver — at the UI's default version selection (patch bump, prod channel). Without `confirmation_token` returns the target list and a token; a confirmed call re-resolves and calls `TriggerRelease` with the key, so a retry returns the original run. An in-flight conflict (`FailedPrecondition`) fails as `already releasing`. Returns `release_run_id` and its `/releases/{id}` URL |
| `get_consequence_report` | Read-only: a promotion by id or pasted `/promotions/{id}` URL, summarised — the same `GetPromotionDetails` read as `get_promotion` passed through `consequence.SummarizeAs`. Returns a one-line `artifact: from -> to in environment` summary (`(rollback)` suffix on a rollback), the artifact (the artifact repository; when that is blank, as it usually is for charts, the chart or app name, looked up with `ListCharts`/`GetApp`, falling back to the bare id), from/to versions, environment, and the registry's promotion outcome unchanged (`pending`, `synced healthy`, `sync failed`) — the values the promotion detail page's consequence section shows |
| `list_apps` / `list_charts` | Read-only: every app (`ListApps`) or chart (`ListCharts`) for an optional `domain` (omitted = every domain), as the web UI catalog lists them — `ACTIVE` and `MISSING`, plus `ARCHIVED` with `include_archived`. Each entry has `domain`, `name` (the full name `trigger_release`, `rollback`'s `owner_full_name`, `get_environment_state` and `get_promotion_history` accept), `kind` in rollback's spelling (`image`, `binary`, `firmware` from `releasescope.TargetKindFromApp`; always `chart` for charts) and `status`. Firmware apps are listed with the other apps. Paged via `PaginateRegistry` (`more`/`next_cursor`, cursor bound to tool+filters); an unknown domain fails with `ResolveDomain`'s error listing the known domains |
| `list_environments` | Read-only: one `ListEnvironments` read as the caller — every non-archived environment in the registry's rank order with `key` (what the `environment` input of `promote`, `rollback`, `get_environment_state` and `get_promotion_history` accepts), `display_name`, `rank`, `requires_approval` and `allowed_principals`. Unpaged registry read served through `PaginateSlice`: `more` + `next_cursor`, `cursor` input |
| `list_firmware_builds` | Read-only: a firmware app's recorded builds (named as `list_apps` returns a `kind: firmware` entry), newest first — every `ListFirmwareArtifacts` page as the caller, as the UI firmware page reads them. Per build: `artifact_id` (feeds `promote`), version, build number, published time, git commit, hardware target, channel, key slot, image sha256/size. A non-firmware name is rejected as not firmware; an unknown name lists valid firmware names. Paged by the shared cursor, pinned to the newest build at the first page so later builds never shift a walk |
| `get_environment_state` | Read-only, exactly one mode. `environment` (+ optional `domain`): one `GetEnvironmentState` read, every app, chart and firmware currently promoted there (the `/deployments` column). `name` (+ optional `kind`): that target's current promotion in every non-archived environment in rank order, one `GetEnvironmentState` per environment; an environment with no current promotion has no entry. Each entry: `name`/`kind` (rollback's owner_full_name/kind), `domain`, `version`, `artifact_id` (promote), `promotion_id` (`get_promotion`), `outcome` (promotion state), `is_override`, and the server-computed `latest_sync` as `sync_status`/`health_status` (`not_applicable` for firmware, `not_observed` before any ArgoCD event). Unknown environment/domain/name errors list valid values; an ambiguous name lists kinds. Paged with the shared cursor, bound to mode and inputs |
| `get_promotion_history` | Read-only: an app, chart or firmware (`name`, optional `kind`; ambiguous names list the kinds) in one `environment`, newest first — `ListPromotions` with `include_history`, filtered to the resolved kind, paged by the shared cursor (bound to name, kind and environment). Action (`promote`/`rollback`) and actor come from the originating `ListPromotionEvents` event for each page's promotions; `outcome` is the recorded promotion state, never the sync result. Entries carry `version`, `time`, `is_override`, `promotion_id` (for `get_promotion`/`get_consequence_report`), `artifact_id` (for `promote`) and, on a below-ratchet firmware rollback, `anti_rollback_acknowledged_by` |

New tools register in `registerTools` and must obtain their context from
`CallerContext`. Every tool sets `Annotations`: `trigger_release`, `promote`
and `rollback` use `DestructiveAnnotations()` (`destructiveHint: true`,
`readOnlyHint: false`) so MCP clients prompt the human; every other tool uses
`ReadOnlyAnnotations()` (`readOnlyHint: true`).

## Deployment status

`release_app` `mcp` (domain `app-registry`, port 8001) defines the
`app-registry-mcp` image and is in `APP_REGISTRY_APPS`, so the app-registry
chart ships it; its ingress host and secrets are set in argok8s values. There is
no Tilt wiring (see ENV.md "No Tilt entry"). The plugin already lists
`app-registry-mcp-{dev,prod}` and the `app-registry-mcp` Keycloak client is
documented in [DEPLOY.md](../DEPLOY.md) (audience mappers, no server change).
Env vars: [ENV.md "MCP"](../ENV.md#mcp-app-registry-mcp).

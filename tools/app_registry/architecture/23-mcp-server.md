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
| `mcp/server/whoami.go` | `whoami` tool |
| `mcp/server/release.go` | `get_release` tool |
| `mcp/server/promotion.go` | `get_promotion` tool; `readPromotionDetails` is the one `GetPromotionDetails` read every promotion tool shares |
| `mcp/server/consequence_report.go` | `get_consequence_report` tool — summarises the `get_promotion` read via `//tools/app_registry/consequence` |
| `mcp/server/urlref.go` | `ResolveRef` — turns a pasted web UI URL (`/releases/{id}`, `/promotions/{id}`) into an id; `PageURL` builds the reverse |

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

## Observability

`main.go` configures `libs/go/logging` with `EnableOTLP` and `EnableTracing`.
`mcpobs.NewHTTPHandler` wraps the HTTP server, and
`mcpobs.ToolCallMiddleware` (registered last, so outermost) emits one span and
log line per tool call — including refused calls — tagged with the caller
from `ToolCallCaller`.

## Tools

| Tool | What it does |
|---|---|
| `whoami` | Read-only passthrough check: returns the caller's subject and how many environments `ListEnvironments` returned with their token |
| `get_release` | Read-only: a release run by id or pasted `/releases/{id}` URL — `GetRelease` plus one `GetBuild` per distinct build for the commit, as the UI page does. Returns per-target state, error detail, build (`/builds/{workflow_run_id}`) and commit links, the server-derived `artifact_id` Promote accepts (a succeeded target without one is marked `nothing_new_to_promote`), the resolved plan, and a run-level `terminal` flag (every target succeeded or failed) |
| `get_promotion` | Read-only: a promotion by id or pasted `/promotions/{id}` URL — the `GetPromotionDetails` read the promotion detail page makes. Returns requester, request time, from/to versions, writeback outcome, the full ArgoCD sync/health history (oldest first), the derived `sync_outcome`, and a `terminal` flag (sync settled as `synced_healthy`/`sync_failed`, or state `failed`/`superseded`); `pending_approval` is a distinct, non-terminal state |
| `get_consequence_report` | Read-only: a promotion by id or pasted `/promotions/{id}` URL, summarised — the same `GetPromotionDetails` read as `get_promotion` passed through `consequence.Summarize` (no extra registry call). Returns a one-line `artifact: from -> to in environment` summary (`(rollback)` suffix on a rollback), the artifact, from/to versions, environment, and the registry's promotion outcome unchanged (`pending`, `synced healthy`, `sync failed`) — the values the promotion detail page's consequence section shows |

New tools register in `registerTools` and must obtain their context from
`CallerContext`.

## Deployment status

`release_app` `mcp` (domain `app-registry`, port 8001) defines the
`app-registry-mcp` image, but it is not yet in `APP_REGISTRY_APPS` — no
chart/ingress or Tilt wiring yet. Env vars: [ENV.md "MCP"](../ENV.md#mcp-app-registry-mcp).

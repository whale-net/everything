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
| `mcp/server/urlref.go` | `ResolveRef` — turns a pasted web UI URL (`/releases/{id}`, `/promotions/{id}`) into an id; `PageURL` builds the reverse |
| `mcp/server/trigger_release.go` | `trigger_release` tool |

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
| `trigger_release` | Mutating, gated by `confirm.Gate`: `domain` or `apps`/`charts` (exactly one) plus a required `idempotency_key`. Resolves targets with `releasescope.ResolveSelections` — the UI picker's resolver — at the UI's default version selection (patch bump, prod channel). Without `confirmation_token` returns the target list and a token; a confirmed call re-resolves and calls `TriggerRelease` with the key, so a retry returns the original run. An in-flight conflict (`FailedPrecondition`) fails as `already releasing`. Returns `release_run_id` and its `/releases/{id}` URL |

New tools register in `registerTools` and must obtain their context from
`CallerContext`.

## Deployment status

`release_app` `mcp` (domain `app-registry`, port 8001) defines the
`app-registry-mcp` image, but it is not yet in `APP_REGISTRY_APPS` — no
chart/ingress or Tilt wiring yet. The plugin already lists
`app-registry-mcp-{dev,prod}` and the `app-registry-mcp` Keycloak client is
documented in [DEPLOY.md](../DEPLOY.md) (audience mappers, no server change).
Env vars: [ENV.md "MCP"](../ENV.md#mcp-app-registry-mcp).

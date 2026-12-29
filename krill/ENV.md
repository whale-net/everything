# krill — Environment Variables

M1 scaffolding (issue #2487) ships two binaries: `migrate` and `api`. Both
read the variables below. `krill/importer/cmd`'s `import` CLI (issue
#2492) reads `PG_DATABASE_URL` too (via a `--database-url` flag that
defaults to it), but is not a deployed binary and takes its other inputs
(`--path`, `--session-id`) as flags -- with no `--session-id` it mints one
from the api using the client-credentials variables below -- see `krill/README.md`'s Binaries
table. `mcp` (issue #2494, FR10/NFR1) is a third binary and `ui` (the
auth `/authorize` sign-in shell) a fourth; see their own sections
below.

## Database

Read via `//libs/go/db` (`api`) and `//libs/go/migrate` (`migrate`, which
falls back to the discrete `DB_*` vars below if `PG_DATABASE_URL` is unset
-- see `libs/go/migrate/README.md`).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `PG_DATABASE_URL` | migrate, api | *(required)* | PostgreSQL connection string. `migrate` applies `krill/migrate/schema/migrations` (starting with `001_scope`) and then seeds the one `scope` row (LB1, NFR2) -- see `migrate/seed`'s package doc comment. `api` uses this to construct its connection pool (`libs/go/db.NewPool`), which `/healthz` pings on every request. |
| `DB_HOST` | migrate | `localhost` | Used only when `PG_DATABASE_URL` is unset. |
| `DB_PORT` | migrate | `5432` | Used only when `PG_DATABASE_URL` is unset. |
| `DB_USER` | migrate | `postgres` | Used only when `PG_DATABASE_URL` is unset. |
| `DB_PASSWORD` | migrate | `""` | Used only when `PG_DATABASE_URL` is unset. |
| `DB_NAME` | migrate | `postgres` | Used only when `PG_DATABASE_URL` is unset. |
| `DB_SSL_MODE` | migrate | `disable` | Used only when `PG_DATABASE_URL` is unset. |
| `MIGRATE_AUTO_DOWN` | migrate | `false` | Allow the default run to auto-migrate DOWN when the DB is ahead of this image's migrations (e.g. after a rollback), instead of failing loudly. See `libs/go/migrate/README.md` "Rollback detection" -- a standing switch, not scoped to one rollback. |
| `MIGRATE_BYPASS_VERSION` | migrate | off | Ceiling, not a target: if the DB is ahead of this image's migrations but at or below this version, leave the schema as-is (no migration runs). |

krill's forge coordinates (`repo_full_name`, `default_branch`) are **not**
environment-driven -- `migrate/seed` seeds them explicitly as constants
(NFR2: "the seeder to do this explicitly rather than leaving it to
template inference"), since M1 runs against exactly one repo/scope.

## `api` server

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `KRILL_API_ADDR` | api | `:8080` | Address `api`'s HTTP surface listens on. |

### `api` auth front door and roles

Every `api` route except `/healthz` and `/readyz` requires
`Authorization: Bearer` (401 without a valid one). Reads need the reader or
operator persona, writes need operator (403 otherwise). Two doors verify the
token: an opaque mcpauth credential (looked up in `mcp_credential`, whose
`persona` column supplies the persona) or a Keycloak JWT. See
`ARCHITECTURE/16-init-and-write-gate.md`.

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `KRILL_ROLE_OPERATOR` | api, mcp, ui | `""` | Keycloak realm role (read from `realm_access.roles` only -- never client roles) that resolves to the `swarm_operator` persona. **Unset means no identity is an operator: every write is refused (403).** |
| `KRILL_ROLE_READER` | api, mcp, ui | `""` | Realm role that resolves to the `reader` persona (operator implies read). Unset means no identity is a reader. |
| `KRILL_OIDC_ISSUER` | api, ui | `""` | Keycloak issuer. On `api` (which is where OIDC JWTs are verified) a JWT is verified only if its unverified `iss` equals this **exactly** -- the in-cluster and public URLs are different strings, so it must be the issuer the tokens actually carry. Needs `KRILL_OIDC_CLIENT_ID` too; with either unset the OIDC door is off and JWTs are rejected. `mcp` does not read it. |
| `KRILL_OIDC_CLIENT_ID` | api, ui | `""` | On `api`, the audience expected in verified Keycloak tokens: the Keycloak client that mints them must carry an audience mapper (`aud` = this client id); see `libs/go/grpcauth/KEYCLOAK.md`. |

Keycloak setup: create the two realm roles named by the variables above and
grant them to the right principals. Machine callers need the **operator**
role on their service account if they write, as the importer does. Read-only
callers need the reader role. (`krill/render` reads Postgres directly and the
Claude Code plugins call `mcp`, so neither calls `api`.)

`api` also builds an `auth.CredentialStore` over the same `PG_DATABASE_URL`
pool with `PersonaColumn: "persona"` (migrations 027/028 add `persona` to
`mcp_credential` and `mcp_auth_code`). If the store cannot be built (table
missing), `api` logs a warning and rejects opaque tokens rather than failing
to boot; the Keycloak door is unaffected.

#### Finding calls accepted with an MCP credential

Only the `krill-api` app records this, so the running `krill-api` release
must include it. Each accepted call sets `krill.auth.door` on its server span
(`mcp_credential`, `oidc` or `dev_token`). A call accepted with an MCP
credential also logs one INFO line, `api call accepted with mcp credential`,
with `credential_id`, `method` and `route` (the route pattern, or `unmatched`
for a 404/405). Calls refused with 401 or 403 record neither.

1. In Grafana, Explore, Loki (LogQL), set the time range to the period being
   checked and run this as an instant query. No rows means no such calls.

   ```logql
   sum by (deployment_environment, k8s_namespace_name, credential_id, method, route) (
     count_over_time({service_name="krill-api"} |= "api call accepted with mcp credential" [$__range])
   )
   ```

   For the individual lines, run only the part from `{service_name` up to
   the `[`.

2. An empty result counts only if telemetry was arriving. Check both, over
   the same period and in the same environment:

   - Loki: `{service_name="krill-api"} |= "logging configured"` shows each
     start of `krill-api`; its `service_version` is the release. Widen the
     range if it started earlier.
   - Tempo (TraceQL): the query below lists the accepted calls and the door
     each used. Every known caller should appear with `oidc`. Change
     `!= nil` to `= "mcp_credential"` to cross-check step 1.

     ```traceql
     { resource.service.name = "krill-api" && span.krill.auth.door != nil } | select(span.krill.auth.door)
     ```

3. To find a credential's owner, look up the logged id in that environment's
   krill database (read-only):

   ```sql
   SELECT identity, name, persona, created_at, last_used_at, revoked_at
   FROM mcp_credential WHERE id = '<credential_id>';
   ```

   `last_used_at` alone does not show API use: `mcp` updates it too.

These queries assume the collector's usual OTLP mapping to Loki labels and
structured metadata. If `service_name` matches nothing, pick the `krill-api`
stream in the label browser and keep the message filter.

### Importer client credentials

| Variable (flag) | Purpose |
|---|---|
| `KRILL_API_URL` (`--api-url`) | api base URL; with no `--session-id`, `import` POSTs `/sessions/init` here. |
| `KRILL_TOKEN_URL` (`--token-url`) | Keycloak token endpoint for the client_credentials grant. |
| `KRILL_CLIENT_ID` / `KRILL_CLIENT_SECRET` (`--client-id` / `--client-secret`) | Service-account credentials (needs the operator role). |

### Sessions

`krill_session` rows expire after 12 hours idle (`store.SessionIdleTTL`, a Go
constant, not configurable; migration 026's `last_used_at`, refreshed on
mint and on each session-gated write). An expired session is refused with
code `session_expired` (HTTP 401 / MCP tool error); a row with NULL
`last_used_at` -- every session minted before the rollout -- counts as
expired. Re-run `init_session` / `POST /sessions/init`.

`api` exposes `/healthz` (a live database connectivity check, not a static
200 -- `krill/api/main.go`'s doc comment), `POST /sessions/init` (FR3), the
M1 entity write endpoints (FR1/FR2/FR4, issue #2490), and the
pointer-artifact create endpoint (FR20, issue #2496) -- see
`krill/README.md`'s Endpoints table. No new configuration was added for the
FR1/FR2/FR4 write endpoints; they read the same `PG_DATABASE_URL` pool as
`/healthz`. `POST /pointer-artifacts` is the one exception -- see "Forge"
below for the one extra variable it reads.

## Forge (pointer-artifact create, issue #2496, FR20)

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `KRILL_GITHUB_TOKEN` | api | `""` | Bearer token `//krill/forge.GitHubClient` sends when creating a Product's thin pointer issue (`POST /pointer-artifacts`). Needs "Issues: write" on the scope's `repo_full_name` (a fine-grained PAT or GitHub App installation token is enough — no GitHub App credential set like `tools/app_registry`'s `GitHubDispatcherConfig` is needed for this one write). Unset leaves every other endpoint unaffected; only `POST /pointer-artifacts` fails (a GitHub 401) if it is missing or invalid. |

## `mcp` server (FR10/NFR1, issue #2494)

`mcp` exposes the FR5-FR9 scoped-slice query over MCP at `/mcp/spec`,
behind the two-front-door auth pattern already shipped in
`audience_score_system/mcp` and `whagent_net/mcp` -- see
`ARCHITECTURE.md` "The MCP spec surface" for the full design. It shares
`PG_DATABASE_URL` with `api` (same pool, both the `//krill/slice` query
layer and the auth credential store read from it).

| Variable | Default | Description |
|----------|---------|--------------|
| `KRILL_MCP_ADDR` | `:8080` | Address `mcp`'s HTTP surface listens on. |
| `KRILL_MCP_PUBLIC_URL` | — | This instance's own externally reachable URL. Passed as the RFC 9728 protected-resource `resource` value and as the audience a whagent Claim must carry at the original mounts (at `/mcp` the audience must be the requested `/mcp` URL instead). Leaving it unset skips serving RFC 9728 metadata (`server.ResourceMetadataConfig.enabled`). It is also the base of every URL a `/mcp` token is bound to, whagent tokens included: unset or not an absolute http(s) URL, `/mcp` refuses every token (one WARNING at boot) and the original mounts are unaffected. Changing it invalidates every bound token. |
| `KRILL_MCP_OAUTH_ISSUER` | — | The auth (human) front door's OAuth2 authorization server issuer identifier, advertised in RFC 9728 metadata's `authorization_servers`. |
| `KRILL_MCP_WHAGENT_JWKS_URL` | — | whagent-net's own JWKS endpoint. Both this and `KRILL_MCP_WHAGENT_ISSUER` must be set to enable the agent front door (`server.WhagentAuthConfig`) -- left unset, `mcp` mounts only the auth door, mirroring `audience_score_system/mcp`'s own pre-FR12(a) fallback, and `/mcp` refuses every whagent token. |
| `KRILL_MCP_WHAGENT_ISSUER` | — | whagent-net's own issuer identifier, verified against every whagent Claim `mcp` accepts, at the original mounts and at `/mcp`. |
| `KRILL_ROLE_OPERATOR` | api, mcp | `""` | Keycloak realm role (from `realm_access.roles`) that resolves to the `swarm_operator` persona. Unset means no identity is an operator. |
| `KRILL_ROLE_READER` | api, mcp | `""` | Keycloak realm role that resolves to the `reader` persona (operator implies read). Unset means no identity is a reader. |
| `KRILL_OIDC_ISSUER` | api | `""` | Keycloak issuer for the api's OIDC door; a JWT is verified only if its unverified `iss` equals this exactly. Needs `KRILL_OIDC_CLIENT_ID` too. |
| `KRILL_OIDC_CLIENT_ID` | api | `""` | Audience the api expects in verified Keycloak tokens (see `libs/go/grpcauth/KEYCLOAK.md`). |
| `KRILL_ENV` | api | `""` | Deployment environment; only `dev` permits `KRILL_DEV_AUTH_TOKEN`. |
| `KRILL_DEV_AUTH_TOKEN` | api | `""` | Dev only. A static bearer that authenticates as a fixed operator (`krill-dev\|dev-operator`). The api refuses to boot if set while `KRILL_ENV` is not `dev`. Never set in prod. |

The auth (human OAuth2) front door additionally requires its
`mcp_credential`-shaped table to exist against the same `PG_DATABASE_URL`
pool (`libs/go/auth.NewCredentialStore`'s preflight). Migration
`006_mcpauth_credential` now provides it (mirroring
`audience_score_system`'s own migration 006 and `whagent_net`'s migration
004) -- until it is applied, `mcp` still degrades that door to reject
every call (`main.go`'s `rejectingCredentialStore`) rather than failing to
boot; the agent front door never depends on it either way.

The filtered `/mcp` endpoint needs migration `040_mcp_bound_credential` in the
same way: until it is applied, `/mcp` refuses every sign-in token, `mcp` logs one
WARNING, and the original mounts are unaffected.

## `ui` (Keycloak sign-in plus the operator nav shell)

`ui` gives auth's `/authorize` endpoint (mounted here, not on `mcp`) a
`SignInURL` to redirect a not-yet-signed-in caller to -- see
`krill/ui/main.go`'s package doc and `ARCHITECTURE.md` "krill/ui and the
auth front door" for why `mcp`'s own door had nowhere to send a caller
before this binary existed -- and serves the operator nav shell behind
that sign-in. It reads no variable the nav shell does not already read.
It shares `PG_DATABASE_URL` with `api`/`mcp` (its own `ui_sessions` table,
migration `007_ui_sessions`, plus the same `mcp_credential`/
`mcp_oauth_client`/`mcp_auth_code` tables `mcp` verifies against,
migration `006_mcpauth_credential`). Its credentials page also reads migration
`040_mcp_bound_credential`; `krill/ui/README.md` "The credentials page" says
what happens when that is not applied yet.

| Variable | Default | Description |
|----------|---------|--------------|
| `KRILL_UI_ADDR` | `:8080` | Address `ui`'s HTTP surface listens on. |
| `AUTH_MODE` | `none` | `none` (dev-only synthetic user, no Keycloak) or `oidc` (real Keycloak sign-in). Under `none` the synthetic operator resolves to the dev identity (`krill-dev` / `dev-operator`, the pair api's own dev token resolves to), so identity-bearing surfaces — **`/account/credentials` in full: list, mint, and revoke** — are exercisable locally with no Keycloak. `oidc` is unchanged: a session that does not resolve still yields no identity. |
| `KRILL_OIDC_ISSUER` | `""` | Keycloak realm issuer URL. Required when `AUTH_MODE=oidc`. |
| `KRILL_OIDC_CLIENT_ID` / `KRILL_OIDC_CLIENT_SECRET` | `""` | Keycloak client credentials. Required when `AUTH_MODE=oidc`. |
| `KRILL_DEV_API_TOKEN` | `""` | Dev only; honored only under `AUTH_MODE=none`. Forwarded to api as the bearer for writes; must equal api's `KRILL_DEV_AUTH_TOKEN`. |
| `KRILL_OIDC_REDIRECT_URI` | `http://localhost:8080/auth/callback` | OIDC redirect URI registered on the Keycloak client. |
| `SECRET_KEY` | `dev-secret-key-change-in-production` | Encrypts the DB-backed session store's access/refresh tokens (`//libs/go/htmxauth`). |
| `PG_DATABASE_URL` | *(required)* | Backs both the `ui_sessions` table and the auth Postgres-backed credential/client/auth-code stores. |
| `KRILL_UI_PUBLIC_URL` | *(required)* | This instance's own externally reachable URL -- `auth.ProviderConfig.Issuer`, the base every auth endpoint URL (`/authorize`, `/token`, `/register`, discovery metadata) is built from. Must match what `mcp`'s own `KRILL_MCP_OAUTH_ISSUER` advertises. |
| `KRILL_MCP_PUBLIC_URL` | *(required)* | `mcp`'s own externally reachable URL -- `auth.ProviderConfig.Resource`. Must be byte-identical to `mcp`'s own `KRILL_MCP_PUBLIC_URL`. |
| `KRILL_API_URL` | *(required)* | `api`'s base URL, the target `ui`'s app write client mints krill sessions against (`POST <KRILL_API_URL>/sessions/init`) and issues every mutating request to. Unset fails `ui`'s boot: a UI with no configured `api` cannot attribute a write to a real operator identity. |
| `KRILL_ROLE_OPERATOR` / `KRILL_ROLE_READER` | `""` | Realm roles resolved into the persona stored on each minted mcpauth credential; see "`api` auth front door and roles" above. Unset operator role means credentials minted here carry no operator persona. |

`ui` authenticates to `api` by forwarding the signed-in operator's own
Keycloak access token (read from the DB-backed htmxauth session), so its
`KRILL_OIDC_ISSUER` / `KRILL_OIDC_CLIENT_ID` must agree with `api`'s.

The UI ships no bundler assets and no Node/npm toolchain: Tailwind and
daisyUI reach the browser from pinned CDN `<link>`/`<script>` tags
hard-coded in `krill/ui/templ_render.go`'s `buildHead`, exactly as
`manmanv2/ui` does. There is deliberately **no** environment variable to
override them — a deployment that needs a different asset origin would
need a code change, matching every other htmxui-adopting UI in the repo.
See `ui/README.md`.

## M5 (escalation/intervention/console axis, issues #2867-#2877)

No new environment variable. Every M5 tunable — `store.DefaultThrashCap`,
the shared `store.DefaultAttemptCap` (both `task_claim.go`), and the
console queries' `store.DefaultConsolePageSize`/`store.MaxConsolePageSize`
(`paging.go`) — is a provisional Go constant, the same "config-free in
this milestone" posture `ARCHITECTURE/28-work-axis-m4.md` already
documents for `DefaultAttemptCap`/`DefaultLeaseDuration`. `/mcp/ops`
(the M5 operator mount) shares `mcp`'s own `KRILL_MCP_*` variables above
verbatim — it is a third mount on the same binary, not a separate one.

## Postgres MCP (Claude Code plugin)

`.mcp.json` at the plugin root (`krill/plugin/data/.mcp.json`, symlinked to
`.agents/plugins/krill-data` — see `.claude-plugin/marketplace.json`)
wires up three read-restricted (`--access-mode=restricted`) crystaldba
`postgres-mcp` servers via `uvx`, one per environment, following
`tools/app_registry` / `audience_score_system/plugin/data`'s identical
plugin pattern:

| Server | Connection |
|---|---|
| `krill-pg-tilt` | Hardcoded to the local default (`postgres://postgres:password@localhost:5432/krill`) — not a secret |
| `krill-pg-dev` | `KRILL_DEV_DATABASE_URI` (shell env var, not set by default) |
| `krill-pg-prod` | `KRILL_PROD_DATABASE_URI` (shell env var, not set by default) |

These are separate from `PG_DATABASE_URL` above (which `migrate`/`api`/
`mcp` read) so that tilt, dev, and prod can be queried side by side from
the same Claude Code session without swapping a single variable. This is
also separate from the `krill-design`/`krill-work` plugins
(`krill/plugin/design`, `krill/plugin/work`), which give streamable-HTTP MCP
access to `mcp`'s own FR5-FR9 slice query tools (and, for `krill-design`,
the design-session surface) rather than direct Postgres access.

## Telemetry

Read via `//libs/go/logging` (`api`, `mcp`, `ui`).

| Variable | Component | Default | Description |
|----------|-----------|---------|-------------|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | api, mcp, ui | — | OTLP collector endpoint for traces/logs. Unset leaves telemetry export inert rather than failing boot, same convention every other domain's binaries follow. |

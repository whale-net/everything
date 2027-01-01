# whagent-net

WHale AGENT NETwork — the Temporal-backed AI agent framework for this repo.
Sessions run as long-lived Temporal workflows, transcripts live in a
hot/cold tiered store, and every UI is a stateless reader — so an agent
session survives worker restarts, can be watched from several UIs at once,
and can be embedded into any other domain's web UI as a Go component.

Language/runtime is **Go throughout**, reusing `//libs/go/temporal`,
`//libs/go/db`, `//libs/go/migrate`, `//libs/go/rmq`, `//libs/go/htmxsse`,
and the `htmx*` UI libraries. See [`ARCHITECTURE.md`](ARCHITECTURE.md) for
the component map and design decisions.

## Status

**Pinned context shipped.** `StartSession`/MCP `start_session` accept a
caller-owned `pinned_context` (32,000 UTF-8 bytes max, immutable, shown to
the model every turn after the definition prompt) — see
[docs/INTEGRATING.md](docs/INTEGRATING.md) "Pinned context".

**M1 shipped.** An operator can run a capped, tool-enabled session as
themselves against `audience_score_system`'s MCP server from Claude Code,
and read its transcript — the milestone's outcome sentence, exercised end
to end (issue #2121). `migrate`, `api`, `worker`, and `mcp` all exist and
build; `whagent_net/config/agents.yaml` documents one real agent definition
(`audience-score-system-research`) targeting `audience_score_system/mcp` —
see "Agent definition config" below for how it gets inserted.
Deferred to M2/Later per the roadmap: transcript archival (C18, now a
Temporal-scheduled workflow inside `worker` rather than a separate
binary — see `worker/archive.go`), `ui`/`embed` (C13–C16), `StreamEvents`
(C17). Whagent-side `allowed_tools` enforcement (C22) now ships:
`worker/tools`' `ListToolDefinitions`/`Dispatch` narrow to a `tool_set`
entry's `allowed_tools` when non-empty, on top of whatever the server
itself exposes — see "Agent definition config" below. A
service-account caller (C10) can now start, send
turns to, and stop a session exactly as a human operator can (FR6/#2243) —
see "Client credentials (service accounts)" below. The product brief
(`PRODUCT.md`) is produced by `/project-manager:product`; milestones are
then specced with `/project-manager:design --milestone M<n>`. Origin
discussion: GitHub issue #1552.

## Binaries

| Binary | app_type | Responsibility | `bazel run` |
|--------|----------|-----------------|-------------|
| `migrate/` | `job` | Applies `session` store migrations, then registers `agents.yaml` agents that never existed (see "Agent definition config" below). | `bazel run //whagent_net/migrate:migrate` |
| `api/` | `external-api` | Session service gRPC: start/send-turn/stop/get/list/read-transcript; publishes the JWKS every domain-owned MCP server verifies a `worker`-minted persona credential against. | `bazel run //whagent_net/api:api` |
| `worker/` | `worker` | Temporal `SessionWorkflow` + activities: resolve agent definition, build context, list/attach tools (FR8), call the model, dispatch each requested tool call — looping back to the model with the tool results until it stops requesting tools or `max_tool_iterations` is reached — commit the turn, enforce turn/cost/tool-iteration caps. Also hosts `ArchiveWorkflow` (FR7/C18, issue #2244, `worker/archive.go`): a Temporal Schedule periodically batches a terminal session's transcript out of Postgres past `WHAGENT_TRANSCRIPT_TTL`, gzips and uploads it to S3, commits the `transcript_archive` index row, and only then trims the hot-tier rows — registered only when `WHAGENT_S3_BUCKET` is set; there is no separate archiver binary. | `bazel run //whagent_net/worker:worker` |
| `mcp/` | `external-api` | MCP surface over `api` — how Claude Code and other agents drive agents. | `bazel run //whagent_net/mcp:mcp` |
| `ui/` | `external-api` | Standalone agent web UI (M2, issue #2236): Keycloak sign-in (NFR1) guards every app route, forwards the signed-in operator's own access token to `api` on every call (never a shared service account). A signed-in operator can start a session, watch its live transcript, send follow-up turns, and stop it (FR1/FR2, issues #2242/#2246) — a second way to drive a session alongside Claude Code/`mcp` and raw gRPC, going through the exact same `api` SessionService either way. Turn/stop controls are ownership-gated: only the session's `on_behalf_of` subject sees or can use them (LB2/NFR3). FR4's usage panel is the remaining piece. | `bazel run //whagent_net/ui:ui` |

Shared Go packages: `session/` (store), `config/` (the agent-definition
reference config), `llm/` (the OpenRouter model client), `worker/tools/` (tool
dispatch to domain-owned MCP servers), and `//libs/go/whagent` (the tool
contract those servers implement).

## Connecting Claude Code to `mcp`

The easiest path is the bundled plugin (`whagent_net/plugin/user`, listed
in the repo's marketplace as `whagent-net`, symlinked at
`.agents/plugins/whagent-net`): `claude plugin install whagent-net` (or
enable it from `/plugin`) wires up three MCP servers —
`whagent-net-mcp-tilt` (local Tilt, `localhost:8082`),
`whagent-net-mcp-dev`, and `whagent-net-mcp-prod`.

`whagent-net-mcp-tilt` forwards a fixed `Authorization: Bearer dev-local`
placeholder, per `mcp/server/auth.go`'s `PassthroughVerifier`, which
rejects any call with no bearer token even locally (Tilt's
`GRPC_AUTH_MODE=none` only skips *verifying* the token at `api`, hence the
placeholder). `whagent-net-mcp-dev` and `whagent-net-mcp-prod` ship with no
`Authorization` header at all — both environments have FR9's OAuth2 path
(below) configured, so your MCP client discovers it automatically and
walks you through a browser sign-in the first time you connect; no token
to copy or env var to set. The dev/prod hostnames follow the same
`[dev-]mcp.<domain-slug>.whalenet.<dev|app>` convention as
`audience_score_system`'s plugin.

If you'd rather use a manually-obtained bearer token against dev/prod
instead (e.g. scripting/CI, or a client that doesn't speak MCP OAuth2),
add an `Authorization: Bearer <token>` header back to that server's entry
in your own `.mcp.json` — the manual-token recipe below still works
unconditionally on every environment; the plugin just no longer assumes
you want it by default.

`mcp` (issue #2120) is a thin MCP facade over `api`'s `SessionService`:
`start_session`, `send_turn`, `stop_session`, `get_session`, and
`read_transcript` -- identical to what's available over gRPC (FR1/FR2/FR3) --
plus the agent definition tools below (no wait-for-completion tool -- see
`ARCHITECTURE.md` "Open items"). It runs it as an unauthenticated
`GET /healthz` plus a streamable-HTTP MCP endpoint at `/` that requires a
bearer token -- your own Keycloak access token, forwarded byte-for-byte to
`api` as the caller (never a shared service account, per FR10/`ARCHITECTURE.md`
"Identity and auth chaining").

Add it to Claude Code's MCP config (`claude mcp add` or your
`.mcp.json`) as a streamable-HTTP server pointed at `mcp`'s listen address
(`WHAGENT_MCP_ADDR`, see `ENV.md`), e.g.:

```json
{
  "mcpServers": {
    "whagent-net": {
      "type": "http",
      "url": "http://localhost:8082/",
      "headers": {
        "Authorization": "Bearer <your Keycloak access token>"
      }
    }
  }
}
```

For a service-account/CI caller (no human, no browser), mint that token
with `whagent_net/scripts/kc-token.sh` (client_credentials grant against a
confidential Keycloak client with "Service accounts roles" enabled --
`libs/go/grpcauth/KEYCLOAK.md` step 4), e.g.
`export WHAGENT_DEV_ACCESS_TOKEN="$(WHAGENT_KC_TOKEN_URL=... WHAGENT_KC_CLIENT_ID=... WHAGENT_KC_CLIENT_SECRET=... whagent_net/scripts/kc-token.sh)"`.

`start_session`'s optional `first_turn` field sends that turn as soon as
the session has started (two RPC calls under the hood --
`ARCHITECTURE.md` "`mcp`'s start_session: two RPCs, one tool"). `send_turn`
returns as soon as `api` has accepted and queued a turn, never once it has
completed (FR1) -- follow up with `read_transcript` or `get_session` to see
the result.

### Agent definition tools

`list_agents`, `get_agent`, `create_agent`, `update_agent` and `retire_agent`
forward to the matching `api` RPCs; `api` alone validates and authorizes, so
writes (and retired or history reads) need the API admin role (see "Keycloak
role"). `update_agent` replaces the whole definition: read it first and send
every field. Retirement is permanent and the `agent_id` is never reusable.

`list_model_definitions`, `get_model_definition`, `create_model_definition`,
`update_model_definition` and `retire_model_definition` do the same for model
definitions. Only an unreferenced model definition can be updated, one a
current agent uses cannot be retired, and a name is never reusable. An omitted
`provider` on update clears the stored preferences.

A whagent session's agent cannot use any of these to write: see
`ARCHITECTURE.md` "Session agents cannot write definitions".

On browser sign-in these tools use your consent for the `whagent_net` scope
(`/mcp/consent?scope=whagent_net`, or the grants page). The admin role reaches
`api` in that grant's `realm_access.roles`, so the grant client must keep
Keycloak's default `roles` client scope and "Full scope allowed" (or map the
admin role into its scope).

### Browser-based sign-in (FR9)

The `Authorization: Bearer <your Keycloak access token>` recipe above --
copy a token out of band and paste it into your MCP client config -- still
works and remains supported; nothing about it changed. FR9 (issue #2245)
adds a second, interactive option for any MCP client that speaks standard
OAuth2 authorization-code + PKCE (per the MCP spec's own auth
requirements): `ui` hosts the authorization server, `mcp` is the protected
resource, and Claude Code (or any other conformant client) walks the flow
itself the first time you connect, no manual token copy required.

Point your MCP client at `mcp`'s streamable-HTTP endpoint with no
`Authorization` header at all -- an unauthenticated request there returns a
`WWW-Authenticate` challenge naming `mcp`'s own protected-resource metadata
(RFC 9728), which points at `ui` (`WHAGENT_UI_PUBLIC_URL`) as the
authorization server. From there the client performs RFC 8414 discovery
against `ui`, dynamically registers itself (RFC 7591, `POST /register`),
and opens `ui`'s `/authorize` in a browser: if you're already signed in to
`ui` it asks you to confirm the app and where access will be sent, otherwise it sends you to `/login`
first (your normal Keycloak sign-in) and resumes `/authorize` once that
completes. `POST /token` then exchanges the resulting code for the bearer
credential the client uses on every subsequent `mcp` call -- functionally
the same kind of token as the manual recipe's, just minted through a
browser flow instead of a `curl`.

The credential this mints resolves to your Keycloak `(iss, sub)` pair --
the same identity `StartSession`'s `subject` already carries for a human
operator -- never a separate whagent-net-only account.

**One-time per-domain consent (FR2/FR3, issue #2428).** `api` verifies
real Keycloak-signed JWTs only, and `mcp` never forwards this opaque
credential to it as-is -- but `mcp` no longer mints a working JWT itself
either. The first time you (or your MCP client) reach a given domain's
agent, `ui` walks you through a one-time browser consent naming that
domain (`GET`/`POST /mcp/consent?domain=<d>`, requesting `offline_access`)
before anything is minted. Completing consent for one domain grants
standing access to that domain only -- reaching a *different* domain's
agent later triggers a fresh consent for it, and there is no shortcut
around this for an already-signed-in `ui` session. From then on, each
call `mcp` makes on your behalf resolves the call's target domain and
acquires a working, real Keycloak-signed JWT from that domain's grant at
dispatch time (never cached beyond the single call), so a session you
start this way is indistinguishable downstream from one started with a
manually-pasted token. See `ARCHITECTURE.md` "Identity and auth
chaining" for the full design, including what a compromised secret can
and cannot do under this design (NFR1/NFR2).

If Keycloak ever rejects your stored grant for a domain mid-session
(rare -- e.g. a refresh token Keycloak stopped honoring), the affected
call fails naming that domain rather than failing opaquely; redoing
consent for that one domain (above) restores access the next time you
access it (FR18).

**Revoking access.** `GET /grants` lists your own per-domain grants and
lets you revoke any one individually -- revoking takes effect
immediately, on the very next call. An operator holding the designated
admin realm role can additionally reach `GET /admin/grants` to view and
revoke *any* operator's grants (e.g. for offboarding or a compromised
session) -- see `ARCHITECTURE.md` "Identity and auth chaining" for both
pages' authorization rules.

### Cutover: pre-existing auth credentials invalidated (FR11)

The plan #2421 rolled out (per-domain delegated-grant consent replacing
Keycloak-token impersonation for the browser-OAuth2 path above) ends with a
one-time, single-deploy cutover migration (`009_mcpauth_cutover`, issue
#2434). On that deploy:

- **Every opaque `auth` credential minted before cutover stops working,
  immediately and permanently.** The migration deletes every row from
  `mcp_credential` and `mcp_auth_code` outright — not a revoke, not a
  time-boxed grace period, no feature flag gating it (NFR8). There is
  nothing to re-enable and nothing to wait out.
- **Every operator who used the browser-OAuth2 sign-in path before cutover
  must redo consent, once per domain they use**, through the `/mcp/consent`
  flow (issue #2428) — reconnecting the MCP client re-triggers `/authorize`,
  which now routes to that consent screen rather than minting a credential
  outright. There is no session-based or grace-period shortcut around this.
- **RFC 7591 client registrations (`mcp_oauth_client`) are left alone** —
  a registration identifies the MCP client software itself, not an
  operator's authority, so it carries nothing FR11 needs to invalidate; the
  client does not need to re-register, only the operator needs to
  re-consent.
- **Unaffected:** the manual-token path (pasting a Keycloak access token
  directly) and the `client_credentials` service-account path — neither
  ever depended on `mcp_credential`.
- The migration's `.down.sql` is structural only — it cannot restore
  deleted credentials. Rolling back does not undo this cutover for any
  operator who already lost access; the only way back is re-consent.

## Agent definition config

`whagent_net/config/agents.yaml` declares the `agent_definition` (and
`model_definition`) rows; see that file's own doc comment for the field
meanings. The `migrate` job registers it on every deploy, right after the
schema migrations apply: an agent that never existed is created, one that
exists or was retired is left untouched (the yaml never replaces, updates or
revives a row). To change an existing agent, use `UpdateAgent` or the Agents page,
not the yaml. `agent_definition` is an SCD2 table (`valid_from`/`valid_to`);
a `version:` key in the yaml is rejected. `agents.yaml` is embedded in the
binary, so the migrate image needs no extra file or env var. Registration is
skipped for `-down` and the other non-up commands.

**`scope` is optional (migration 009/010).** When set, it names the one
grant-scope (often, but not required to be, an `AGENTS.md` Domains-table
domain, e.g. `audience_score_system`) this agent definition's whole
`tool_set` belongs to — every entry under one definition is understood to
belong to that same scope, by construction; there is no per-`tool_set`-
entry scope field and no "spans more than one scope" case to validate
against. It is the only input `whagent_net/grantkey.ForScope` is ever
allowed to derive a delegated-grant key from (FR4) — parsing `agent_id`,
`required_role`, or a `tool_set` entry's `server_url` to infer a scope is
forbidden. Left unset, the agent definition carries no delegated-grant
scoping at all — it still runs with whatever `tool_set` is configured.

`tool_loading_mode` defaults to `'bulk'`; set it to `'search'` to opt a
definition into the search-based tool-discovery mode.

`web_search` (migration 022) is an optional boolean, off by default, that lets
a definition's answers draw on the web; `web_search_max_searches` bounds the
searches (1 to 5, default 1). Neither needs a `tool_set`, so they combine with
`tools: none`. Like every key here, they only take effect when a new
`agent_id` is registered.

`private_sessions` (migration 031) is an optional boolean, off by default.
When true, sessions started from the definition are readable only by their
`on_behalf_of` subject or by the subject that started them from an allowlisted
client (`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`); everyone else gets
`NOT_FOUND`, and sessions are omitted from lists, the dashboard and usage
reports. The flag is copied onto the `sessions` row at start so later
definition updates cannot widen its visibility. When updating an agent through
`UpdateAgent`, omitting `private_sessions` keeps the current value.

`system_prompt` (migration 015) is an optional `TEXT` column for a
system-role instruction, `NULL` by default. When set, `worker/activities.go`'s
`CallModel` prepends it to the request as a `RoleSystem` message on every
model call this agent definition makes.

The `manmanv2-ops` definition has `scope: null` on purpose: identity comes
from the "Link manmanv2 identity" link (below), not a whagent-net delegated
grant, so no "Grant manmanv2" button should exist on `/grants`.

`allowed_tools` (C22) narrows an agent to a subset of a server's tools;
leave it `null` for "whatever the server exposes". A name the server does
not expose is harmless and is not validated against its live catalog.

An agent with no tools at all (e.g. `shitposter-reflector`) declares
`tools: none` and an empty `tool_set`; without that declaration an empty
`tool_set` is a config error. To route through a `model_definitions` entry
instead of naming `model`, set `model_definition` to its `name`; exactly
one of `model` / `model_definition` is set per agent.

### Deploying manmanv2-ops to dev and prod (operator runbook)

Applied by hand per environment; nothing here is run by CI. Do dev first.

1. Pick `<MCP_URL>` = that env's manmanv2 MCP `MCP_PUBLIC_URL`, verbatim
   (trailing slash included). whagent-net mints `aud` equal to the
   `tool_set` `server_url` (`worker/tools/keys.go`), so it must match
   exactly. The manmanv2 MCP also needs `MCP_WHAGENT_JWKS_URL` /
   `MCP_WHAGENT_ISSUER` set (see `manmanv2/ENV.md`).
   Also set `WHAGENT_UI_MANMANV2_LINK_URL` on whagent-net `ui` (manmanv2
   UI's public URL) and `WHAGENT_UI_JWKS_URL` / `WHAGENT_UI_ISSUER` on the
   manmanv2 UI (this env's whagent-net `ui` JWKS URL and
   `WHAGENT_UI_PUBLIC_URL`); manmanv2 migration 049 must be applied.
   If a `manmanv2-ops` row already exists with `scope = 'manmanv2'`, insert
   the next version with `scope` NULL (never UPDATE).
2. In the whagent-net Postgres, find the next version:
   `SELECT COALESCE(MAX(version),0)+1 FROM agent_definition WHERE agent_id='manmanv2-ops';`
3. Run the `manmanv2-ops` INSERT above with that version and `<MCP_URL>`
   as `server_url`. Never UPDATE an existing row.
4. In that env's Keycloak realm: create realm role
   `whagent-manmanv2-ops` (a realm role, not a client role), add it to a
   group, and add the intended operators to the group.
   If a delegating client (e.g. fcm's Slack bot) starts sessions
   `on_behalf_of` users, also grant the role to that client's **service
   account** — the role is checked on the caller, not the asserted user.
5. Verify: `SELECT agent_id, version, tool_set, required_role FROM agent_definition WHERE agent_id='manmanv2-ops';`
   shows the row, a user with the role can start a `manmanv2-ops`
   session, and a user without it is refused.
6. Each operator signs in to whagent-net, opens `/grants`, clicks **Link
   manmanv2 identity**, completes the manmanv2 login (and the one-time
   Keycloak consent if asked), then starts a `manmanv2-ops` session. Until
   linked, tool calls fail with `unauthenticated: whagent identity could not
   be resolved: ... Link manmanv2 identity`.
7. Record env, version and `server_url` in the krill task summary.

Definitions are SCD2 rows. `SessionService.ListAgents` (current rows) and
`GetAgent` (current row; `include_history` adds every row by `valid_from`)
read them; history needs the API admin role (see "Keycloak role").
Try it: `grpcurl -plaintext localhost:50051 whagent.v1.SessionService/ListAgents`
(adjust the service name to `session.proto`'s package).

## Keycloak role

The role is checked on the **caller**, never on an `on_behalf_of` user;
see [`docs/INTEGRATING.md`](docs/INTEGRATING.md) for the full model.

FR9's authorization check (`api`'s `StartSession` handler) requires the
acting subject to hold the agent definition's `required_role` — a
**realm role** (`libs/go/grpcauth/KEYCLOAK.md`'s "Gotcha 1": `grpcauth`
reads `realm_access.roles` only, never a client role) checked against
`grpcauth.Claims.Roles`. The `audience-score-system-research`
definition (`config/agents.yaml`) requires:

```
whagent-audience-score-system-research
```

The `manmanv2-ops` definition requires the realm role
`whagent-manmanv2-ops`; create and grant it the same way.

**To create and grant it** (see `libs/go/grpcauth/KEYCLOAK.md` §§ 2, 5
for the full mental model — realm roles are global to the realm, so this
name is already prefixed `whagent-` to avoid colliding with another
domain's roles):

1. Admin console → your realm → **Realm roles** → **Create role** → name
   it exactly `whagent-audience-score-system-research` → Save.
2. Grant it to a human operator via a **group** (KEYCLOAK.md § 5: "Humans
   get roles via groups, never individually") — create or reuse a group,
   add the role to the group's **Role mapping**, add the operator to the
   group.
3. The realm role must also land in the acting subject's token's
   `realm_access.roles` claim, which it does automatically once granted
   (no separate mapper needed for realm roles, unlike the audience
   mapper client roles require — KEYCLOAK.md § 4).

**To verify it appears in `grpcauth.Claims.Roles`:** obtain a token for
an operator who holds the role (interactively, or
`grant_type=password`/`client_credentials` per KEYCLOAK.md § 7's curl
recipe) and decode it — `realm_access.roles` in the JWT payload must list
`whagent-audience-score-system-research`. `api`'s
`RequireClaimsUnaryInterceptor` (`GRPC_AUTH_MODE=oidc`) puts the decoded
token's roles on `grpcauth.Claims.Roles` for every RPC; `StartSession`'s
`hasRole` check (`api/handlers/start.go`) is what actually gates the
call — a `start_session` for this agent as an operator without the role
must fail with `PermissionDenied` and no session row created (M1
Validation criterion 1).

**API admin role.** Reading agent definition history needs a second realm
role, whose name you choose (e.g. `whagent-api-admin`): create it under
**Realm roles**, add it to an operator group's **Role mapping**, and set
`WHAGENT_API_ADMIN_ROLE` on `api` to the same name. With the variable unset
no one can read history. It is unrelated to the ui's
`WHAGENT_GRANT_ADMIN_ROLE`.

The ui's `WHAGENT_AGENT_ADMIN_ROLE` gates the agent edit/history pages and
the unsaved response-contract format/check endpoints; it must match the
api's `WHAGENT_API_ADMIN_ROLE`. The local Tiltfile defaults it to
`whagent-agents-admin` (the argok8s dev/prod value), so with `AUTH_MODE=none`
the editor works at `http://localhost:8081` without extra setup.

Realm configuration itself (creating the role, the group, and granting
it) is **manual** in this repo today — there is no in-repo Keycloak
realm-config-as-code for whagent-net, so this section is the deliverable
per the milestone's own scope (`AGENTS.md` § Documentation Conventions).

**A service-account caller (FR6/#2243) needs the same role, granted the
same way, just to a different Keycloak principal:** the client's own
**service account user**, not a human group. `grpcauth` reads
`realm_access.roles` regardless of who the token was issued to
(`libs/go/grpcauth/KEYCLOAK.md` § "Service accounts"), so `StartSession`'s
`hasRole` check is identical for a human operator and a service account —
grant `whagent-audience-score-system-research` on the caller client's
**Service accounts roles** tab (KEYCLOAK.md § 4c) instead of via a group,
and everything else in this section applies unchanged.

## Client credentials (service accounts)

A Keycloak client-credentials caller (a scheduler, another service — no
human present) drives `SessionService` exactly as a human operator does:
`StartSession` writes `subject`/`on_behalf_of` with `kind = service`
(`on_behalf_of = subject`, since a service account acting on its own
credential acts for itself), the same `required_role` check gates it (see
above), and only that same service account — or whoever matches its
`on_behalf_of` — may later `SendTurn`/`StopSession` on the resulting
session (`canControl`, `ARCHITECTURE.md` "Identity and auth chaining").

Obtain a token the non-interactive way (`libs/go/grpcauth/KEYCLOAK.md` §
7's `curl` recipe, `grant_type=client_credentials`) and call `api` or `mcp`
with it exactly as the cross-domain smoke check below does with a bearer
token — there is no separate service-account API surface. Note that FR9's
OAuth2 browser flow (`ui`/`mcp`'s interactive sign-in, once built) does
**not** apply here: a service account has no browser to redirect, and never
authenticates through it — `grant_type=client_credentials` is the only
grant a service-account caller ever uses.

```bash
TOKEN=$(curl -s -X POST "$KEYCLOAK_TOKEN_URL" \
  -d grant_type=client_credentials \
  -d client_id="$WHAGENT_TEST_CLIENT_ID" \
  -d client_secret="$WHAGENT_TEST_CLIENT_SECRET" | jq -r .access_token)

grpcurl -plaintext -H "authorization: Bearer $TOKEN" \
  -d '{"agent_id": "audience-score-system-research"}' \
  localhost:50054 whagent.v1.SessionService/StartSession
```

This requires a real Keycloak realm (`GRPC_AUTH_MODE=oidc`) — the checked-in
Tiltfile runs `api` with `GRPC_AUTH_MODE=none`, which always injects a fixed
human-looking dev caller (`grpcauth.Claims.IsServiceAccount` defaults
`false`) and so cannot locally exercise this path end to end (see
`libs/go/grpcauth/KEYCLOAK.md` § "Service accounts"). M2 proves this path
against a **test** service-account client (`WHAGENT_TEST_CLIENT_ID`/
`WHAGENT_TEST_CLIENT_SECRET` above are placeholders for whatever that test
credential is named once a shared dev Keycloak realm exists) — no real
scheduler integrates with whagent-net yet.

## Operations: pre-deploy idle sweep

After deploying a worker that includes the idle-expiry change, sessions
already parked in `awaiting_input` get an idle clock automatically: the
worker runs the sweep at every startup (see
[ARCHITECTURE.md "Session workflow"](ARCHITECTURE.md#session-workflow)).
Nothing else to run. To confirm, check the worker logs for
`idle sweep finished` (INFO, with `signaled` and `failed` counts) and any
`idle sweep: could not arm idle timer` WARNINGs for individual sessions.
Restart the worker to re-run it; re-runs do not extend armed clocks.

## StartSession overrides

`StartSession` takes `agent_id` plus three optional per-session overrides.
Each applies to that session only; the agent definition is never mutated.

- `max_turns_override` (int32, `>= 1`) replaces the definition's turn cap.
- `max_cost_usd_override` (double, in `(0, 10]`) replaces its cost cap.
- `idle_timeout_override` (Go duration string such as `"1h"`, positive whole
  seconds) replaces its idle timeout.

An out-of-range value is rejected with `INVALID_ARGUMENT` naming the field
and value. Unset overrides fall through to the agent definition, then the
platform default.

```bash
grpcurl -plaintext -d '{"agent_id": "code-review", "max_turns_override": 20, "max_cost_usd_override": 0.25, "idle_timeout_override": "1h"}' \
  localhost:50054 whagent.v1.SessionService/StartSession
```

MCP `start_session` exposes the same three overrides.

## Local development

Requires Postgres (`PG_DATABASE_URL`, also backs `ui`'s own DB-backed
session store), Temporal (`TEMPORAL_HOST`), RabbitMQ (`RABBITMQ_URL`,
`worker` only today), an OpenRouter API key (`OPENROUTER_API_KEY`), and a
whagent-net signing key (`WHAGENT_SIGNING_KEY`/`WHAGENT_SIGNING_KEY_ID`,
`api` and `worker` both fail startup loudly without one) — see
[`ENV.md`](ENV.md) for the complete variable set across every binary.

**Tilt** (`cd whagent_net && tilt up`) stands up `migrate`/`api`/`worker`/
`mcp`/`ui` plus Postgres/Temporal/RabbitMQ, with a checked-in dev-only
signing key — see `Tiltfile`. `worker`'s transcript archive schedule
stays inert by default (no local S3-compatible storage in this Tiltfile
yet; set `WHAGENT_S3_BUCKET`/`S3_ENDPOINT`/`S3_ACCESS_KEY`/`S3_SECRET_KEY`
in a local `.env`, pointed at a MinIO of your own, to exercise it).
`ui` defaults to `AUTH_MODE=none` locally (no Keycloak
realm required to click around), forwarded to
[http://localhost:8081](http://localhost:8081) — set `AUTH_MODE=oidc`
plus the `WHAGENT_OIDC_*` vars in a local `.env` to exercise a real
Keycloak sign-in. `agents.yaml`'s documented agent definition targets
`audience_score_system/mcp`, which has its own minimal Tiltfile
(`cd audience_score_system && tilt up`, run alongside this one) wired
with the matching whagent-net trust configuration
(`ASS_WHAGENT_JWKS_URL`/`ASS_WHAGENT_ISSUER`).

**Cross-domain smoke check** (issue #2155). After both Tiltfiles are up,
and after you've inserted the `audience-score-system-research`
`agent_definition` row per "Agent definition config" above, confirm the
FR8 cross-domain tool-dispatch path is wired correctly end to end without
needing a full Claude Code MCP client — `api`'s SessionService is a plain
gRPC service (reflection enabled), so `grpcurl` reaches it directly:

```bash
SESSION_ID=$(grpcurl -plaintext -d '{"agent_id": "audience-score-system-research"}' \
  localhost:50054 whagent.v1.SessionService/StartSession | jq -r '.session.sessionId')
grpcurl -plaintext -d "{\"session_id\": \"$SESSION_ID\", \"input\": \"list your tools\"}" \
  localhost:50054 whagent.v1.SessionService/SendTurn
grpcurl -plaintext -d "{\"session_id\": \"$SESSION_ID\"}" \
  localhost:50054 whagent.v1.SessionService/GetSession
```

`GetSession`'s `state` should be `SESSION_STATE_RUNNING`, or (absent an
`OPENROUTER_API_KEY` in a sandboxed environment) `SESSION_STATE_FAILED`
with `errorDetail` naming the model-call step — never a failure naming
claim minting ("Mint requires a non-empty SubjectIssuer", #2150) or tool
listing ("Unauthorized", #2151).

**`bazel run`**, in order (each blocks in the foreground; use separate
terminals):

```bash
bazel run //whagent_net/migrate:migrate       # applies migrations, then registers new agents from agents.yaml
bazel run //whagent_net/api:api               # SessionService gRPC + JWKS
bazel run //whagent_net/worker:worker         # SessionWorkflow
bazel run //whagent_net/mcp:mcp               # the Claude-Code-facing MCP surface
bazel run //whagent_net/ui:ui                 # the standalone agent web UI
```

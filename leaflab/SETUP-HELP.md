# LeafLab setup help — environment wiring and enablement

Setup help is the LeafLab UI page at `/help/setup` where a signed-in user asks
the `leaflab-setup-help` agent about flashing, connecting and troubleshooting
a board. This file lists every dependency, the numbered steps per environment
to satisfy it, how its absence shows up to the user and to an operator, and
the gate that must be confirmed before the feature is switched on outside
local Tilt.

## How the pieces connect

1. **leaflab-ui** → **whagent-net api** (`SessionService`, gRPC `:50051`):
   leaflab-ui authenticates as its own Keycloak service-account client
   (client-credentials grant) and sets `on_behalf_of` to the signed-in user
   (`OIDC_ISSUER`, `sub`). whagent-net requires that client id in
   `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`, requires the agent definition's
   `required_role` (`whagent-leaflab-setup-help`) on the calling service
   account, and starts a private session for the user.
2. **whagent-net worker** → **leaflab-mcp** (HTTP, `:8082`, path `/`): the
   worker mints a whagent-net claim for the user and calls the agent's
   `tool_set.server_url` (`http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/`
   locally). `server_url` must equal leaflab-mcp's
   `LEAFLAB_MCP_WHAGENT_AUDIENCE` verbatim, trailing slash included.
3. **leaflab-mcp** → **leaflab-api**: verifies the claim against whagent-net's
   JWKS/issuer/audience, then forwards the same claim as the credential and
   limits the caller to the setup-help read-only tool allowlist.
4. **leaflab-api**: verifies the claim again against the same JWKS/issuer/
   audience plus `GRPC_OIDC_ISSUER`, maps `(sub_iss, sub)` to the user's
   `leaflab_user` row, and refuses every write.

Two issuer strings must not be confused:

- **whagent-net issuer** (`WHAGENT_ISSUER`, default `whagent-net`) is the
  `iss` of whagent-net's minted claims. It must be byte-identical to
  `LEAFLAB_MCP_WHAGENT_ISSUER` on leaflab-mcp and
  `LEAFLAB_API_WHAGENT_ISSUER` on leaflab-api.
- **Keycloak/OIDC issuer** (a realm URL) is asserted as `on_behalf_of.iss` by
  leaflab-ui and as `sub_iss` in whagent-net's claims. It must be
  byte-identical across leaflab-ui `OIDC_ISSUER`, whagent-net `api`
  `WHAGENT_OIDC_ISSUER`, and leaflab-api `GRPC_OIDC_ISSUER`.

Where the steps below need Keycloak, cluster or deploy-repo access, they are
written for a human operator. **None of those environment steps were performed
by the worker that wrote this file, and no production changes were made.** The
deployed environment variables for LeafLab and whagent-net live in the
deploy-repo (argok8s) overlays, not in this repository; this repository carries
no committed non-local environment configuration for them.

## Environment identifiers

| Environment | Setup-help client id | Keycloak realm issuer | whagent-net issuer |
|---|---|---|---|
| Local Tilt | `leaflab-ui-local` (`LEAFLAB_SETUP_HELP_CLIENT_ID` default) | `dev-issuer` default, override with `WHAGENT_OIDC_ISSUER` in both Tiltfiles | `whagent-net` default (`WHAGENT_ISSUER`) |
| dev / prod | that environment's leaflab-ui service-account client id (e.g. `leaflab-ui-dev`, `leaflab-ui-prod`) | that environment's Keycloak realm issuer URL | that environment's `WHAGENT_ISSUER` (default `whagent-net`) |

Local Tilt values fixed in `leaflab/Tiltfile` and `whagent_net/Tiltfile`:

- whagent-net api: `whagent-net-api.whagent-net-local-dev.svc.cluster.local:50051`
- whagent-net JWKS: `http://whagent-net-api.whagent-net-local-dev.svc.cluster.local:8090/.well-known/jwks.json`
- leaflab-mcp claim URL / audience: `http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/`
- leaflab-mcp gRPC auth mode: `GRPC_AUTH_MODE=oidc`, forwarding the verified claim credential to `leaflab-api`
- leaflab-ui setup-help client id: `leaflab-ui-local`
- `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` default: `leaflab-ui-local`

The deploy repo must use the same relationships for dev and prod with that
environment's hostnames and client ids; all three copies of each issuer and
audience string must match byte-for-byte.

## 1. Keycloak client and role

### Local Tilt

1. In a Keycloak realm of your own, create (or reuse) a confidential client
   `leaflab-ui-local` with **Service accounts enabled** and **Client
   credentials** enabled. Add an audience mapper so its service-account token
   carries the audience you will give `WHAGENT_OIDC_AUDIENCE`.
2. Create realm role `whagent-leaflab-setup-help` and assign it to the
   `service-account-leaflab-ui-local` user only. Grant it to no other client's
   service account and to no human.
3. Put the client secret and token endpoint in `leaflab/.env`:
   `LEAFLAB_SETUP_HELP_CLIENT_ID=leaflab-ui-local`,
   `LEAFLAB_SETUP_HELP_CLIENT_SECRET=<secret>`,
   `LEAFLAB_SETUP_HELP_TOKEN_URL=https://<keycloak>/realms/<realm>/protocol/openid-connect/token`.
4. Set `WHAGENT_OIDC_ISSUER=https://<keycloak>/realms/<realm>` in both
   `whagent_net/.env` and `leaflab/.env` (both Tiltfiles read it), and set
   `WHAGENT_OIDC_AUDIENCE=<audience>` and `WHAGENT_GRPC_AUTH_MODE=oidc` in
   `whagent_net/.env` (default `whagent-net` api auth mode is `none`, whose
   dev claims carry no `client_id` and cannot start a delegated session).

### dev / prod (not performed by the worker)

1. Create or reuse that environment's leaflab-ui service-account client and
   note its `client_id` (`leaflab-ui-<env>` unless your deployment already
   uses another name).
2. Create realm role `whagent-leaflab-setup-help` and assign it to that
   client's service account only. It must be held by no other client or human.
3. Set `LEAFLAB_SETUP_HELP_CLIENT_ID`, `LEAFLAB_SETUP_HELP_CLIENT_SECRET` and
   `LEAFLAB_SETUP_HELP_TOKEN_URL` on that environment's leaflab-ui.
4. Set the environment's Keycloak realm issuer URL identically in leaflab-ui
   `OIDC_ISSUER`, whagent-net `api` `WHAGENT_OIDC_ISSUER` and leaflab-api
   `GRPC_OIDC_ISSUER`. Run whagent-net `api`, leaflab-ui and leaflab-api with
   OIDC auth in that environment.

### How its absence shows up

- **Role missing on the service account:** whagent-net `StartSession` returns
  `PermissionDenied` naming `whagent-leaflab-setup-help`; leaflab-ui logs
  `setup help start failed` with `cause=missing_role`, `dependency=whagent-net`
  and `grpc_code=PermissionDenied`; `/help/setup` shows
  “Setup help is unavailable right now because the help service cannot be
  reached. You can try again in a moment.” after sending (the page initially
  looks available until the first send).
- **Client secret wrong or missing, or token endpoint unreachable:** the
  client-credentials grant fails; `/help/setup` shows the same unavailable
  notice and logs a `setup help … failed` line with the classified `cause`
  (`whagent_auth_failed` when whagent-net answers `Unauthenticated`, or
  `whagent_unreachable` when the gRPC call cannot connect). A missing
  `LEAFLAB_SETUP_HELP_TOKEN_URL` or `LEAFLAB_SETUP_HELP_CLIENT_ID` fails
  construction at startup instead: WARN `setup help whagent client unavailable`
  and each request logs `cause=whagent_misconfigured`.
- **Sign-in identity:** a signed-in user with no `leaflab_user` row or missing
  issuer/sub logs `cause=missing_identity` (WARN) and gets the unavailable
  notice; no whagent call is made.
- The page never prints the cause or any secret. Diagnosis is the structured
  `cause` field in leaflab-ui logs (and its OTel log record/span attributes).

## 2. Allowlist on whagent-net api

### Local Tilt

`whagent_net/Tiltfile` defaults `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` to
`LEAFLAB_SETUP_HELP_CLIENT_ID` (`leaflab-ui-local`). Leave the default or set
`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` in `whagent_net/.env` to the same
client id. An empty value fails closed.

### dev / prod (not performed by the worker)

1. Add that environment's leaflab-ui setup-help service-account `client_id`
   to whagent-net `api`'s comma-separated
   `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` in the current list; leave any
   other entry (fcm's `WHAGENT_CLIENT_ID` included) as found — never empty
   or overwrite the list. FCM's production entry is standing only after its
   own supervised run passes
   (`friendly_computing_machine/docs/oidc_link_e2e_verification.md`).
2. Do not add any human-facing client id or any other agent's client id.

### How its absence shows up

`StartSession` returns `PermissionDenied` (“caller is not permitted to start
a session on behalf of another subject”). leaflab-ui logs `setup help start
failed` with `cause=not_allowlisted`; `/help/setup` shows the unavailable
notice on the first send. The allowlist also governs reading/controlling the
private session, so removing the entry later makes the stored conversation
fail with the same cause.

## 3. Agent definition (`UpdateAgent`)

The migrate job only registers an agent id that has no current row in
`whagent_net/config/agents.yaml`; it never updates an existing one.

### Local Tilt

1. A fresh whagent-net database gets `leaflab-setup-help` from
   `agents.yaml` automatically (server_url
   `http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/`,
   `required_role: whagent-leaflab-setup-help`, `private_sessions: true`,
   the read-only tools plus `plan_mux_wiring`, `get_board_configuration`,
   `propose_board_change` and `get_board_change_status`).
2. If the agent already exists with a different definition, call
   `UpdateAgent` from whagent-net's Agents page or MCP, sending **every field**
   (the call replaces the whole definition, including `allowed_tools`). Keep
   `server_url` equal to leaflab-mcp's `LEAFLAB_MCP_WHAGENT_AUDIENCE` verbatim,
   including the trailing slash. Include the full allowed tool list:
   `list_board_types`, `get_board_description`, `get_wiring`,
   `troubleshoot_board`, `diagnose_board`, `list_boards`, `list_shares`,
   `get_board`, `plan_mux_wiring`, `get_board_configuration`,
   `propose_board_change`, `get_board_change_status`. The migrate job never
   updates an existing row, so an existing local database needs this
   `UpdateAgent` call to pick up mux planning, share listing and the change
   tools.
   The change tools are only offered when both
   `LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED` and
   `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED` are on (see section 6); mux
   guidance stays subject to the human hardware check in section 7.

### dev / prod (not performed by the worker)

1. Through whagent-net's Agents page or `UpdateAgent`, create/update
   `leaflab-setup-help` for that environment with:
   `server_url` = that environment's `LEAFLAB_MCP_WHAGENT_AUDIENCE` (verbatim),
   `required_role: whagent-leaflab-setup-help`, `private_sessions: true`,
   `web_search: false`, and the allowed tool list
   (`list_board_types`, `get_board_description`, `get_wiring`,
   `troubleshoot_board`, `diagnose_board`, `list_boards`, `list_shares`,
   `get_board`, `plan_mux_wiring`, `get_board_configuration`,
   `propose_board_change`, `get_board_change_status`).
2. Confirm the result with `GetAgent`/the Agents page.

### How its absence shows up

- **No agent definition:** whagent-net `StartSession` returns `NotFound`
  (“agent "leaflab-setup-help" not found”). leaflab-ui logs `setup help start
  failed` with `cause=session_not_found` (the classified `NotFound` cause);
  `/help/setup` shows the unavailable notice on the first send.
- **Wrong `server_url` (or leaflab-mcp unreachable):** the session starts and
  the first turn is accepted; the worker fails to connect/list tools on the
  turn (transcript gets a failure event), and `/help/setup` shows “Your last
  message did not get an answer. You can retry.” The worker's activity/trace
  contains the `tools: connect to <url>` failure. A `server_url` that omits the
  trailing slash, or differs from the audience, is refused by leaflab-mcp with
  `cause=claim_wrong_audience`.
- **Missing allowed tool or denied tool:** an unlisted tool is filtered from
  `tools/list` and refused at dispatch (`tools: call "<name>": no configured
  server exposes this tool`); leaflab-mcp logs `cause=claim_tool_not_allowed`.
- **`private_sessions` false (or absent):** the user's conversation is
  readable by other authenticated callers; this is a gate item (see below),
  not merely a runtime symptom.

## 4. Network reachability

### Local Tilt

Run both Tiltfiles together (`cd whagent_net && tilt up` and
`cd leaflab && tilt up`); the checked-in defaults use cluster DNS names across
the `leaflab-local-dev` and `whagent-net-local-dev` namespaces. The required
directions are:

1. `leaflab-ui` → `whagent-net-api.whagent-net-local-dev.svc.cluster.local:50051` (gRPC).
2. `whagent-net-worker` → `leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082` (HTTP `/`).
3. `leaflab-mcp` and `leaflab-api` → `whagent-net-api.whagent-net-local-dev.svc.cluster.local:8090` (`/.well-known/jwks.json`).
4. `leaflab-ui` → the Keycloak token endpoint for its service-account credential.

Local Tilt has no NetworkPolicy denying cross-namespace traffic, so these are
unblocked by the Tiltfiles' service names and env vars.

### dev / prod (not performed by the worker)

Open the same four directions in that environment (whagent worker to
leaflab-mcp, leaflab-ui to whagent api, leaflab-mcp and leaflab-api to the
whagent JWKS endpoint, leaflab-ui to Keycloak). No in-repo network policy or
deploy-repo change was made by this task.

### How its absence shows up

- **leaflab-ui → whagent api unreachable:** `/help/setup` shows the unavailable
  notice; logs `cause=whagent_unreachable` (`grpc_code=Unavailable` or
  `DeadlineExceeded`).
- **whagent worker → leaflab-mcp unreachable:** turn fails with “Your last
  message did not get an answer. You can retry.”; worker transcript failure
  event/trace carries `tools: connect to <url>`.
- **leaflab-mcp or leaflab-api → whagent JWKS unreachable:** their claim
  verification fails with `cause=claim_invalid_signature_or_jwks_unreachable`
  and a `whagent claim refused` WARN plus `whagent.claim.refused` trace event;
  the tool call fails and the turn ends failed.

## 5. JWKS, issuer and audience on leaflab-mcp and leaflab-api

### Local Tilt

`leaflab/Tiltfile` wires these defaults; local overrides are read from
`LEAFLAB_WHAGENT_JWKS_URL` (shared by leaflab-mcp and leaflab-api),
`WHAGENT_ISSUER`, `WHAGENT_OIDC_ISSUER` and `LEAFLAB_MCP_WHAGENT_AUDIENCE`
(shared audience):

1. leaflab-mcp: `LEAFLAB_MCP_WHAGENT_JWKS_URL` =
   `http://whagent-net-api.whagent-net-local-dev.svc.cluster.local:8090/.well-known/jwks.json`,
   `LEAFLAB_MCP_WHAGENT_ISSUER=whagent-net`,
   `LEAFLAB_MCP_WHAGENT_AUDIENCE=http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/`.
2. leaflab-api: `LEAFLAB_API_WHAGENT_JWKS_URL` = the same JWKS URL,
   `LEAFLAB_API_WHAGENT_ISSUER=whagent-net`,
   `LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE` = the same mcp claim URL,
   `GRPC_OIDC_ISSUER=dev-issuer` (matching leaflab-ui `OIDC_ISSUER` and
   whagent-net `WHAGENT_OIDC_ISSUER`).
3. whagent-net `api` publishes its JWKS at `WHAGENT_JWKS_ADDR` (`:8090`).

### dev / prod (not performed by the worker)

Set all seven variables per environment (three on leaflab-mcp, four on
leaflab-api) with that environment's JWKS URL, whagent-net issuer, claim
audience and Keycloak issuer; keep the two issuer strings and the audience
byte-identical everywhere.

### How its absence shows up

- **Any of the three leaflab-mcp variables unset:** every claim gets HTTP 401
  `this whagent claim is not accepted here`; leaflab-mcp logs `whagent claim
  refused` with `cause=whagent_auth_not_configured`; the worker's turn fails
  (page: turn failure notice).
- **Any leaflab-api variable or `GRPC_OIDC_ISSUER` unset:** startup WARN
  `LEAFLAB_API_WHAGENT_* or GRPC_OIDC_ISSUER unset: whagent-net claims are
  refused`; each claim gets `Unauthenticated` `this whagent claim is not
  accepted here` and WARN `cause=whagent_auth_not_configured`.
- **Issuer mismatch:** leaflab-mcp logs `cause=claim_unknown_issuer`; leaflab-api
  logs `cause=claim_unknown_issuer` for claim `iss` mismatch, and
  `cause=claim_subject_issuer_mismatch` when the claim's `sub_iss` differs from
  `GRPC_OIDC_ISSUER`.
- **Audience mismatch** (including a `server_url` without the trailing slash):
  `cause=claim_wrong_audience`.
- **Wrong/missing JWKS URL or unreachable JWKS:** `cause=claim_invalid_signature_or_jwks_unreachable`.
- **Subject has no `leaflab_user` row:** leaflab-api returns an explicit
  `PermissionDenied` naming the missing `leaflab_user` (it never returns empty
  results); the tool call fails.
- All these log `whagent claim refused` with `cause` and emit the
  `whagent.claim.refused` trace span (attribute `whagent.claim.refusal_cause`);
  no token, arguments or message text is logged.

## 6. Environment variables

### leaflab-ui (`leaflab/ui/ENV.md`)

1. `LEAFLAB_SETUP_HELP_ENABLED` — keep `false` in every non-local environment
   until the enable gate below is confirmed. Local Tilt defaults it to `true`.
2. `LEAFLAB_SETUP_HELP_WHAGENT_ADDRESS` — whagent-net api gRPC address.
3. `LEAFLAB_SETUP_HELP_AGENT_ID=leaflab-setup-help`.
4. `LEAFLAB_SETUP_HELP_CLIENT_ID`, `LEAFLAB_SETUP_HELP_CLIENT_SECRET`,
   `LEAFLAB_SETUP_HELP_TOKEN_URL` — the service-account client credentials
   above.
5. `LEAFLAB_SETUP_HELP_DAILY_MESSAGE_LIMIT` — optional (default 200).
6. `OIDC_ISSUER` — byte-identical Keycloak realm issuer URL.

### leaflab-mcp (`leaflab/mcp/ENV.md`)

`LEAFLAB_MCP_WHAGENT_JWKS_URL`, `LEAFLAB_MCP_WHAGENT_ISSUER`,
`LEAFLAB_MCP_WHAGENT_AUDIENCE` as in step 5.

`LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED` — keep `false` in every non-local
environment until the enable gate below is confirmed. Local Tilt defaults it to
`true`. While `false`, no setup-change tool is offered to a claim caller.

### leaflab-api (`leaflab/api/ENV.md`)

`LEAFLAB_API_WHAGENT_JWKS_URL`, `LEAFLAB_API_WHAGENT_ISSUER`,
`LEAFLAB_API_WHAGENT_CLAIM_AUDIENCE`, `GRPC_OIDC_ISSUER` as in step 5.

`LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED` — keep `false` in every non-local
environment until the enable gate below is confirmed. Local Tilt defaults it to
`true`. While `false`, `ProposeSetupChange` stays refused to claim callers.

### whagent-net (`whagent_net/ENV.md`)

`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` (step 2), `WHAGENT_OIDC_ISSUER`
(step 1), `WHAGENT_OIDC_AUDIENCE` and `GRPC_AUTH_MODE=oidc` for
delegated/private-session enforcement in deployed environments,
`WHAGENT_ISSUER` (byte-identical across leaflab-mcp and leaflab-api), and the
agent definition in step 3.

### How its absence shows up

- Switch `false` or unset: the `/help/setup` page says “Setup help is switched
  off.” and the menu/flash links are hidden; no whagent call is made.
- `LEAFLAB_SETUP_HELP_WHAGENT_ADDRESS` or `LEAFLAB_SETUP_HELP_AGENT_ID` empty:
  WARN `setup help whagent client unavailable` / per-request
  `cause=whagent_misconfigured`, page unavailable notice.
- Over daily limit: no turn starts; page says “You have reached today's setup
  help limit. You can try again at … (UTC)”; log INFO `setup help daily limit
  reached` `cause=over_limit`.
- Database error: page unavailable; log `cause=database_error`.
- `LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED` false or unset (and not overridden
  locally): `get_board_configuration`, `propose_board_change` and
  `get_board_change_status` are absent from a claim caller's tool list; a direct
  call is refused with “this tool is not offered to the setup agent; use
  LeafLab's pages instead” and leaflab-mcp logs
  `cause=claim_tool_not_allowed`. The agent prompt tells it to point the person
  to LeafLab's pages where change tools are absent.
- `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED` false or unset (and not overridden
  locally): `propose_board_change` fails with `PermissionDenied: the setup
  agent is read-only; use LeafLab's pages instead`; leaflab-api logs
  `cause=claim_write_refused`; reading the board configuration and change
  status still works, and approvals and declines are never allowed from a
  claim anyway.
- The user's own setup-agent change setting is off (both flags on): LeafLab
  refuses the proposal with `PermissionDenied` naming “Allow the setup agent to
  change my configuration” in LeafLab's Settings page (`/settings`), and
  `get_board_change_status` reports `refused` with that reason. The agent says
  where to allow it.

## 7. Enabling the switch (gate)

**Do not set `LEAFLAB_SETUP_HELP_ENABLED=true` in any dev or prod environment
until all three are confirmed first, by a person, in that environment:**

1. [ ] The whagent-net private-session restriction (147a868c) is deployed in
   that environment and verified there with a second account and an admin via
   the API, MCP and web UI.
2. [ ] The whagent-net brief amendment recording that restriction is recorded
   through krill (never a hand edit of `whagent_net/PRODUCT.md` or
   `whagent_net/product/*`).
3. [ ] A person has checked the board content against real hardware.

**Status of this task: none of the three was confirmed or marked done.** The
worker did not mark any of them and changed no non-local configuration.
`leaflab/Tiltfile` (local) is the only committed configuration defaulting
`LEAFLAB_SETUP_HELP_ENABLED`, `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED` and
`LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED` to `true`; the application defaults
and all non-local documentation keep them `false`. Mux guidance stays subject
to the third item (a person checking the board content against real hardware)
before it is offered to users.

After all three are confirmed, set `LEAFLAB_SETUP_HELP_ENABLED=true`, and
then `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED=true` on leaflab-api and
`LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED=true` on leaflab-mcp, in that
environment's deploy-repo configuration, roll the deployments, and verify the
page loads with the user signed in and that a proposal needs the owner's
LeafLab page approval before anything changes.

## Local Tilt walkthrough (turn with a tool call)

This is the intended local procedure. **It was not run by this task:** the
worker had no Keycloak operator credentials and no `OPENROUTER_API_KEY`, so no
live turn, and therefore no live missing-dependency symptom, was exercised.

1. Fill `whagent_net/.env` with a real `OPENROUTER_API_KEY`, the Keycloak
   realm issuer (`WHAGENT_OIDC_ISSUER`), `WHAGENT_OIDC_AUDIENCE`,
   `WHAGENT_GRPC_AUTH_MODE=oidc`, and the client id used for the service
   account (`LEAFLAB_SETUP_HELP_CLIENT_ID`, default `leaflab-ui-local`).
2. Fill `leaflab/.env` with the same `WHAGENT_OIDC_ISSUER`, the same
   `LEAFLAB_SETUP_HELP_CLIENT_ID`, the client secret and token endpoint; keep
   `LEAFLAB_SETUP_HELP_ENABLED=true` (the local default) and the other local
   defaults.
3. Start both Tiltfiles (`cd whagent_net && tilt up`; in another terminal
   `cd leaflab && tilt up`). Confirm the migrate job registered
   `leaflab-setup-help` (or call `UpdateAgent` with the full definition if it
   already existed).
4. Open `http://localhost:8080/help/setup`, send a message that asks which
   boards are supported (for example “What board types do you support?”), and
   confirm a reply appears after the working indicator. Confirm the transcript
   in whagent-net's UI/MCP shows a `tool_call`/`tool_result` for
   `list_board_types` or `get_board_description`, and that the tool call went
   through leaflab-mcp to leaflab-api (traces/logs under `leaflab-mcp` and
   `leaflab-api`).
5. Ask the agent to show a board's current configuration. Confirm it calls
   `get_board_configuration` and shows the board's name, location and each
   sensor's chip, address, mux position and location, the changes it can offer
   and the settings that can only be changed on the board itself.
6. Ask the agent for one chosen change (for example renaming the board) and
   confirm it calls `propose_board_change` for that change only, names any
   sensor that would be retired, gives the LeafLab approval page link, and does
   not say the change is done. Before approving, confirm LeafLab has applied
   nothing and `get_board_change_status` reports awaiting approval.
7. Open the approval page, confirm it shows the exact change (and any retired
   sensors), approve it there, then ask the agent for the change status and
   confirm it reports applied, waiting on the board, or refused with LeafLab's
   reason — never done while pending. Repeat with the setup-agent change
   setting off on `/settings`: confirm the proposal is refused and the agent
   says where to allow it. Also confirm that anything said in chat is not
   treated as approval.

### Verification status of missing-dependency symptoms

| Dependency | Symptom verified in a live local Tilt walkthrough? |
|---|---|
| Keycloak client/role | **Unverified** — not run (no Keycloak realm/credentials; did not deploy local Tilt with `WHAGENT_GRPC_AUTH_MODE=oidc`). |
| Allowlist | **Unverified** — not run (same). Unit tests cover `cause=not_allowlisted` classification in `leaflab/ui/setuphelp`. |
| `UpdateAgent` / agent definition | **Unverified** — not run (no OpenRouter key for a live turn). |
| Network reachability | **Unverified** — not run; cross-namespace names match the checked-in Tiltfiles and `agents.yaml`. |
| JWKS / issuer / audience | **Unverified** — not run. Unit tests cover claim refusal causes in `leaflab/mcp` and `leaflab/api`. |
| Env vars / switch off / limit | **Unverified** — not run; page text and log causes are taken from `leaflab/ui/handlers_setup_help.go` and `leaflab/ui/setuphelp/service.go`. |
| Setup change flags (`LEAFLAB_MCP_SETUP_AGENT_CHANGES_ENABLED`, `LEAFLAB_API_SETUP_AGENT_CHANGES_ENABLED`) | **Unverified** — not run. Unit tests cover flag-off refusal causes in `leaflab/mcp` and `leaflab/api`; the propose/approve/status walkthrough above and both missing-flag symptoms await a live local run. |

A human with Keycloak and OpenRouter access should run the walkthrough above
and replace each “Unverified” with the observed result; do not enable any
shared environment until they do.

# Queue agent setup and operation

This runbook sets up the queue agent, `fcm-queue-helper`, so a friend can sign in to
whagent-net's web page, start it and ask which open game queues they could join. It covers
FCM's Go queue tool server (`queue-mcp`), the queue API on FCM's `web` app, and the agent
definition in whagent-net.

The agent can only list queues today; joining and declining use the buttons on the queue's
Slack message. The tool server exposes only the queue tools in the agent's definition, and no
tool accepts a person, Slack id, Keycloak id, email, channel or message text other than the
person's own arrival note. The acting person comes only from the verified whagent-net token.

Work through the steps in order and do each step's check before moving on. Keep real Slack,
Keycloak and host identifiers out of this file and out of notes you publish; the repository is
public.

Checked against the merged code: setting names are in [ENV.md](../ENV.md) and
[whagent_net/ENV.md](../../whagent_net/ENV.md), the agent definition is in
[whagent_net/config/agents.yaml](../../whagent_net/config/agents.yaml), and the auth and
agent-model rules are in [whagent_net/docs/INTEGRATING.md](../../whagent_net/docs/INTEGRATING.md)
and [whagent_net/README.md](../../whagent_net/README.md).

## 1. Checks before anything else

**Can friends sign in to whagent-net's web page?**

- Confirm `WHAGENT_UI_PUBLIC_URL` is reachable and whagent-net is running with Keycloak
  sign-in (`AUTH_MODE=oidc` on `ui`; `GRPC_AUTH_MODE=oidc` on `api` — see
  [whagent_net/ENV.md](../../whagent_net/ENV.md)).
- From the design: any account in the realm can sign in and see the agent list (the list is not
  filtered by role; starting an agent checks the role), and the sign-in page offers Google and a
  username and has no self-registration link.
- Whether a first Google sign-in creates an account is not known from the code — **check
  first** with a test friend account.

**Is the Keycloak issuer text identical everywhere?**

Compare these values character by character (case, spaces and any trailing slash all count):

- FCM's `FCM_OIDC_ISSUER_URL` on `web`.
- The distinct `keycloak_iss` stored for existing links in `fcm.slackkeycloakidentity`:

  ```sql
  SELECT DISTINCT keycloak_iss
  FROM fcm.slackkeycloakidentity
  ORDER BY keycloak_iss;
  ```

  This shows no person. Zero rows means nobody has linked yet, which is expected before step 3.
  Each stored value is the `iss` from the verified Keycloak login that created that link.
- `WHAGENT_OIDC_ISSUER` on whagent-net's `api`, `ui`, `mcp` and `worker`. (`api`, `ui` and
  `mcp` read it directly; keep it identical wherever it is set, including `worker`.)
- The realm's real issuer: the `issuer` field returned by
  `GET <issuer>/.well-known/openid-configuration`.

If any differ, **every friend looks unlinked**: the queue API looks up
`fcm.slackkeycloakidentity` by an exact `(iss, sub)` match, and a mismatch returns "Your Slack
account is not linked." Fix the mismatched setting first. If an issuer changes, friends whose
old rows carry the old issuer must link again (re-linking overwrites their row).

**Check:** read each value from that environment's deployment configuration (for example the
ArgoCD/Helm values or the running pod's environment — the exact names are environment-specific,
check first), run the SQL above, and have a test friend sign in to `WHAGENT_UI_PUBLIC_URL` and
confirm they reach the agent list.

## 2. Grant the role (provisioned in code; add friends by hand)

1. The realm role `whagent-fcm-queue-helper` and the group `whagent-fcm-queue-friends` (which
   carries that role) are provisioned in code by argok8s (`whagent-net/opentofu/keycloak/shared/main.tf`,
   argok8s#391/#392). **Do not create them by hand.**
2. The only manual step is membership: Keycloak console → `whalenet` realm → Groups →
   `whagent-fcm-queue-friends` → Members → Add member. Add each friend there.
3. The role also limits who can spend money on the agent: only a caller whose token carries
   `whagent-fcm-queue-helper` may start a session, so nobody else can spend model cost on it.
4. A friend who cannot start the agent should ask whoever administers the Keycloak realm (or
   the FCM operator) to add them to the group.
5. Using the agent from Slack later also needs the role on **FCM's service account**, because
   there the caller is FCM: Keycloak → Clients → FCM's client (`WHAGENT_CLIENT_ID`) → Service
   accounts roles. Slack use also needs FCM's client id in whagent-net `api`'s
   `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` list; follow the M13 delegated-permission runbook
   [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) for that permission and its
   production conditions. The web page does not need that permission: the signed-in person
   starts the agent directly. For a Slack channel, also link the channel to an agent per
   [whagent_integration.md](whagent_integration.md) ("Channel setup").

**Check:** Keycloak → Users → the test friend → Role mapping shows `whagent-fcm-queue-helper`
as an effective role. On the web page, a friend in the group can start `fcm-queue-helper`, and
a signed-in person without the role gets
`caller lacks required role "whagent-fcm-queue-helper" for agent "fcm-queue-helper"` with no
session created. A role just granted appears in a new token; have the friend sign out and in
again if it is not seen yet.

## 3. Linking

Each friend links their Slack account to their Keycloak identity once, from Slack, before
using the page. The web page cannot start a link. FCM's bot posts a one-time link
`<FCM_WEB_PUBLIC_URL>/link/<token>` (single use, expires in 10 minutes) when an unlinked
person either:

- `@mention`s the FCM bot in a Slack channel linked to an agent (link a channel per
  [whagent_integration.md](whagent_integration.md), "Channel setup"), or
- runs `/shitpost <topic>` in a channel where Shitposter is enabled (workspace kill switch on
  and the channel opted in — see [shitposter.md](shitposter.md)).

The link is completed through FCM's identity-link web app and its browser sign-in; if that
flow is not working yet, follow
[identity_link_round_trip_runbook.md](identity_link_round_trip_runbook.md). `bot` must have
`FCM_WEB_PUBLIC_URL` set, or an unlinked mention is blocked with an ERROR log and no link is
posted.

Choose the way that works in this workspace and put it in **`FCM_MCP_LINK_HELP`** as one
sentence, on **both** `queue-mcp` and `web`. It is appended to the "Your Slack account is not
linked." answer. The local Tiltfile default sentence refers to the FCM web page, which cannot
start a link; do not copy it unchanged.

**Check:** after a friend links, this returns 1:

```sql
SELECT 1
FROM fcm.slackkeycloakidentity
WHERE slack_team_id = '<team>'
  AND slack_user_id = '<user>';
```

Then ask a queue question on an already-open session page; it works without starting a new
session, because the link is looked up on every call and never cached. If it still says not
linked, compare the row's `keycloak_iss` with step 1.

## 4. Slack permissions

1. The Slack app's bot token scopes must include `channels:read` and `groups:read` (Slack app
   configuration → OAuth & Permissions or the app manifest).
2. If those scopes were added or changed, reinstall the app to every workspace; Slack does not
   apply new scopes until reinstall.
3. The bot must be in a private channel to check its members. Invite the bot to each private
   channel where queues are posted; otherwise Slack refuses its member list.

**Check:** from a test account that is in a private channel with a posted queue, ask the
agent. The answer must not say "Slack could not be checked, so this list may be incomplete."
In the `web` app logs, there should be no warning `ping queue <id>: slack membership check
failed (<reason>)` for that queue. The parenthesised reason is the exception class,
`timeout`, or `no slack client`; the check gives up 4 seconds into a tool call by design.

## 5. Deploy FCM with the queue tool server

FCM gains a new release app, `queue-mcp` (Go, internal-api, port 8000, health at `/health`).
FCM's `web` app now mounts a queue API under `/internal/queue/v1/` when enabled, behind a
service credential; the shared chart's public ingress keeps `/internal/` off. `queue-mcp` is
stateless, so any replica can answer any request; it has no database or Slack access, reads
queue data only through `web`'s queue API, and refuses to start naming any missing required
setting. Its health check never depends on Slack or whagent-net's signing keys.

Set these on **`web`** (in addition to its existing settings in [ENV.md](../ENV.md)):

| Setting | Value |
|---|---|
| `FCM_QUEUE_API_ENABLED` | `true` — mount the queue API. If left off, the tool server's calls get 404. |
| `FCM_QUEUE_API_TOKEN` | A shared secret, the same value as on `queue-mcp`. Empty while enabled: `web` refuses to start and names it. |
| `FCM_MCP_LINK_HELP` | The one-sentence linking help chosen in step 3 (read by `web` for the `not_linked` answer). |

Set these on **`queue-mcp`**:

| Setting | Value |
|---|---|
| `FCM_MCP_AUDIENCE` | This server's address exactly as callers use it, trailing slash included: `http://friendly-computing-machine-queue-mcp-<env>-service.<namespace>.svc.cluster.local:8000/`. The chart names the Service `<repo_name>-<env>-service`; in dev that is `friendly-computing-machine-queue-mcp-dev-service`. Tokens must carry this as `aud`. |
| `FCM_MCP_WHAGENT_JWKS_URL` | whagent-net `api`'s `/.well-known/jwks.json`. The JWKS listener is `WHAGENT_JWKS_ADDR`, default `:8090`; use this environment's exact Service address (check first the workload/Service name, e.g. `http://<whagent-net-api-service>:8090/.well-known/jwks.json`). Keys are cached and refetched once on an unknown `kid`. |
| `FCM_MCP_WHAGENT_ISSUER` | The `iss` every whagent-net token carries: whagent-net's `WHAGENT_ISSUER` (default `whagent-net`). This is **not** the Keycloak realm issuer. |
| `FCM_MCP_LINK_HELP` | The same one-sentence linking help as on `web`. |
| `FCM_QUEUE_API_URL` | In-cluster base URL of FCM's `web` Service, no path: `http://friendly-computing-machine-web-<env>-service.<namespace>.svc.cluster.local:8000`. |
| `FCM_QUEUE_API_TOKEN` | The same shared secret as on `web`. |
| `FCM_MCP_PORT` | Optional; listen port, default `8000`. |

Deploy the FCM release with the new app and these settings (the release itself goes through
the repository's normal release path — see [RELEASE.md](../../docs/RELEASE.md) and
[microservices-architecture.md](microservices-architecture.md); environment deployment names
are environment-specific, check first). In local Tilt, `queue-mcp` is in the FCM Tiltfile app
list and starts by default (`FCM_ENABLE_MCP`), with local defaults for the audience, JWKS URL,
issuer, link help, queue API URL and token. Note: the checked-in Tiltfile shares one
environment map across FCM apps and does not set `FCM_QUEUE_API_ENABLED`, so the local `web`
does not mount the queue API until that is set for it — check first if proving under Tilt.

**Check:**

- Startup: `queue-mcp` logs `fcm queue mcp listening addr=:8000`. If a required setting is
  missing, it exits and the log names every missing setting.
- Health: port-forward the `queue-mcp` Deployment
  (`friendly-computing-machine-queue-mcp-<env>`) and run:

  ```bash
  curl -i http://localhost:8000/health
  ```

  It returns `200 OK` with an empty body, with no token, even while Slack and whagent-net's
  JWKS are unreachable.
- A request without a token is refused:

  ```bash
  curl -i -X POST http://localhost:8000/ \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
  ```

  It returns `401 Unauthorized` with the body `unauthenticated`. The `queue-mcp` log has a
  WARNING `request refused` with `reason=no_bearer_token`.
- The `web` queue API is mounted and gated: a request to `/internal/queue/v1/queues` without
  the service credential gets `401` and body `unauthenticated`; the `web` log warns
  `queue api refused: service credential missing` (or `wrong`). Keep `/internal/` off the
  public ingress.
- Replicas: the MCP endpoint is stateless, so more than one replica is safe; repeat a query
  against a scaled deployment and expect the same answer from any replica.

## 6. Register the agent in whagent-net

whagent-net's migrate job registers entries in `whagent_net/config/agents.yaml` only when that
`agent_id` has never existed. The merged file defines `fcm-queue-helper` with the local
development `server_url`
(`http://friendly-computing-machine-queue-mcp-dev-service.fcm-local-dev.svc.cluster.local:8000/`),
`allowed_tools: [list_queues]`, `required_role: whagent-fcm-queue-helper`,
`private_sessions: true`, `web_search: false`, `max_turns: 40`, `max_cost_usd: 0.5`,
`max_tool_iterations: 6`, the default model and its system prompt. Later edits to
`agents.yaml` change nothing for an agent that already exists (and a retired agent is never
revived).

After whagent-net's deploy/migrate has registered it, read the definition and replace it with
this environment's server address:

1. Updating (and retiring) an agent requires the agent admin role: `WHAGENT_API_ADMIN_ROLE` on
   `api` and a matching `WHAGENT_AGENT_ADMIN_ROLE` on `ui` (they must be equal; unset fails
   closed). The admin's token must carry that realm role. Reading is open to any signed-in
   user: `GetAgent` returns the current definition without the admin role, and the Agents
   detail page (`/agents/<agent_id>`) is sign-in only. Only `include_history` reads and
   reading a retired agent require the admin role (a non-admin gets not found for a retired
   agent).
2. Read it with `GetAgent` (`get_agent` on whagent-net's MCP server, or the Agents page at
   `WHAGENT_UI_PUBLIC_URL/agents/fcm-queue-helper`; the Agents page is the read-only detail
   page, and its Edit form is the admin-only `/agents/fcm-queue-helper/edit`).
3. Send the **whole** definition back with `UpdateAgent` (`update_agent` on the MCP server),
   changing only the `server_url` inside the `tool_set` value to this environment's
   `FCM_MCP_AUDIENCE` character for character, trailing slash included. Update replaces the
   whole definition: a field left out is cleared or reset (for example `web_search` to off and
   `web_search_max_searches` to 1, and `response_settings` cleared; `private_sessions`,
   `code_execution` and `tool_result_offload_mode` are kept if omitted, but send every settable
   field from the read anyway: `agent_id`, model, `tool_set`, `max_turns`, `max_cost_usd`,
   `max_tool_iterations`, `tool_loading_mode`, `required_role`, `system_prompt`, `idle_timeout`
   if set, `web_search`, `web_search_max_searches`, `code_execution`,
   `tool_result_offload_mode`, `response_settings` if set, `private_sessions`). Do not send the
   read-only fields `id`, `valid_from`, `valid_to` or `retired`.
4. Or use the Agents page's edit form (`/agents/fcm-queue-helper/edit`), which shows and saves
   the same fields, and change `tool_set`'s `server_url` there.

Existing sessions keep the definition they were started with; new sessions use the new one.

**Check:** `get_agent` or the Agents page for `fcm-queue-helper` shows `tool_set`'s
`server_url` exactly equal to this environment's `FCM_MCP_AUDIENCE` (including the trailing
slash), `allowed_tools` containing only `list_queues`, `required_role` equal to
`whagent-fcm-queue-helper`, `private_sessions` true, `max_turns` 40, `max_cost_usd` 0.5,
`max_tool_iterations` 6, `web_search` false and no `scope`. A tool call from step 7 then
reaches `queue-mcp` (see step 8 for finding it in Grafana).

## 7. Prove it (web-page checklist)

Prepare: a Slack queue that is posted, open and visible to a test friend; Friend A (not an
admin) who holds `whagent-fcm-queue-helper` and has a linked Slack account; Friend B who does
not hold the role; and another signed-in person or an admin for the privacy check. Record
results privately without real identifiers.

1. **A friend with the role gets the recorded queues.** Friend A signs in to
   `WHAGENT_UI_PUBLIC_URL`, opens New session, chooses `fcm-queue-helper` and asks a question
   such as "Which queues can I join?". Expected: the answer matches what FCM has recorded for
   their linked Slack identities — the open queues they may see, with title, channel name, who
   opened it, who is coming (display names, arrival times, notes), places left or "no limit",
   minutes until it closes, and their own answer. Compare the answer with the queues in Slack
   and the current signups. With no queues, the answer is the explicit empty result "There are
   no queues you can join right now." (not an error). If Slack could not check any queue's
   membership, the answer also says "Slack could not be checked, so this list may be
   incomplete."; otherwise that sentence is absent. The transcript shows a `list_queues` tool
   call.
2. **A signed-in person without the role cannot start it.** As Friend B, try to start
   `fcm-queue-helper`: the form shows `caller lacks required role "whagent-fcm-queue-helper"
   for agent "fcm-queue-helper"` and no session is created (no redirect to a session page; no
   session row or workflow).
3. **Sessions are private.** As Friend B or an admin, open
   `WHAGENT_UI_PUBLIC_URL/sessions/<Friend A's session id>`: the page is
   `404 page not found`. The
   session is absent from `/sessions`, the dashboard and `/cost` for them. Friend A can still
   read and control it.
4. **Turn and cost limits are set.** `get_agent` / the Agents page shows `max_turns: 40` and
   `max_cost_usd: 0.5` (and `max_tool_iterations: 6`); Friend A's session page usage panel
   shows turns used against 40 and cost used against `$0.50`.
5. **An unlinked person is told how to link.** A signed-in person with the role but no linked
   Slack row gets "Your Slack account is not linked." followed by `FCM_MCP_LINK_HELP` — never
   an empty list and never a write. After they link from Slack, the next call in the same
   session returns queues without starting a new session.

## 8. Running it

### Remove one friend's access

Take `whagent-fcm-queue-helper` away from the friend (remove them from the group, or remove
the role mapping). The required role is checked only when starting a session
(`api/handlers/start.go`); later turns and reads check ownership of the session's
`on_behalf_of` subject, not the role. So a session already running **keeps accepting the
friend's turns and keeps answering** until it ends, and they still own and can read it. They
cannot start a new session. The UI forwards the signed-in user's access token and refreshes
it only when it is about to expire, so a browser session may hold the old role until the
token refreshes or the friend signs out and in; the realm's access-token lifespan decides how
long that can take (check first).

Nobody else can read or stop a private session, including an admin (no admin override). To
end the running session now, the friend presses **Stop session** on its page; otherwise it
ends by itself at the idle timeout (platform `WHAGENT_DEFAULT_IDLE_TIMEOUT`, default 24h, as
`fcm-queue-helper` sets none) or at a cap.

**Check:** as the removed friend, starting a new session shows the role refusal; their
existing session page still loads for them and still returns `404` for other accounts. If a
new start still succeeds, their token still carries the role — sign out and in or wait for
the token to refresh.

### Stop all agent answers without a release

- **Retire the agent** (permanent): call `retire_agent` with `{"agent_id":"fcm-queue-helper"}`
  on whagent-net's MCP server, or the `RetireAgent` RPC (admin only). Retirement closes the
  current definition: no new session can start, and the `agent_id` can never be reused.
  Existing sessions keep their pinned definition and keep running and answering until they
  end. **Check:** a new start is refused (`agent "fcm-queue-helper" not found`),
  `list_agents` no longer lists it, and an admin's `get_agent` shows `retired: true`.
- **Or scale FCM's `queue-mcp` to zero replicas** (reversible; in Tilt set `FCM_ENABLE_MCP`
  false). Every tool call then fails, so a question about queues fails instead of being
  answered (the whagent-net turn ends failed once its retries are used up); sessions can
  still start. This also leaves Slack commands, buttons, threads, scheduled jobs and account
  linking working, because they use FCM's bot/web and database, not `queue-mcp`. **Check:**
  scale the `queue-mcp` Deployment to 0 and ask on the web page — the turn fails and no
  queue data is read; press a queue button in Slack — its message still updates.

### Find a call in Grafana

Each tool call is its own span, `mcp.tool/<name>` (today `mcp.tool/list_queues`), from
service `fcm-queue-mcp`, inside the trace of the whagent-net turn that made it (service
`whagent-net-worker`). The tool-call span carries the tool name (`mcp.tool`), the agent
(`agent.id`), the session (`whagent.session_id`), whether the call writes (`mcp.writes`;
false for listing) and the outcome (`fcm.outcome`: `ok`, `invalid_input`, `timeout` or
`error`). The current listing call covers every queue and has no single queue id. Tokens and
note text never appear in spans or logs.

FCM's `web` app also records a span `queue_api GET /internal/queue/v1/queues` (service
`friendly-computing-machine-web`), carrying `http.route`, `http.response.status_code` and
`fcm.outcome` (the outcome code from the response body, `ok` or `not_linked` today). Today
that span is a **separate root trace**, not a child of `mcp.tool/list_queues`: `queue-mcp`
sends its call to the queue API with a plain HTTP client that does not propagate the W3C
`traceparent` header (a known code gap, tracked in a scope note). Correlate the two traces by
time and the session's turn, not by trace id, until that gap is closed; when it is fixed, the
`web` span will appear as a child of the tool span.

In Grafana, open the Tempo view and search service `fcm-queue-mcp` for span name
`mcp.tool/list_queues`, or filter on `whagent.session_id` / `agent.id`; open the trace to see
the POST span and the tool span. Search service `friendly-computing-machine-web` for span
name `queue_api GET /internal/queue/v1/queues` in the same time window to find the `web`
span. The exact Grafana data source name is environment-specific — check first. Logs for the
service are searchable in Grafana Loki by the same service name and link to the trace.

A refused request is not a tool span: the `fcm/mcp/auth` logger writes a WARNING `request
refused` with `reason=<one of these>`, and the caller receives HTTP 401 with the body
`unauthenticated`:

| `reason` | Meaning |
|---|---|
| `no_bearer_token` | No `Authorization: Bearer <token>` header, or the header is malformed. |
| `invalid_signature` | The token's signature did not verify against any key at `FCM_MCP_WHAGENT_JWKS_URL`. Includes a token signed by another key (such as a Keycloak access token) and an unreachable or wrong JWKS endpoint. |
| `wrong_audience` | The token's `aud` does not contain `FCM_MCP_AUDIENCE` exactly. Usually the agent definition's `server_url` and `FCM_MCP_AUDIENCE` differ (including a trailing slash or the wrong environment's URL). |
| `expired` | The token's `exp` has passed. |
| `missing_claim` | The token verified but is missing a required claim (subject, subject issuer, actor, agent id, session id, issuer, token id, issue time, expiry or audience). |
| `unknown_issuer` | The token's `iss` is not `FCM_MCP_WHAGENT_ISSUER`. Check it against whagent-net's `WHAGENT_ISSUER`, not the Keycloak realm issuer. |
| `unverified` | Any other verification failure. Check the JWKS URL is reachable and serving JSON. |

On SIGTERM the server stops accepting new requests, lets in-flight calls finish, and flushes
its buffered spans and logs before exiting; allow time for a graceful stop when restarting or
scaling the Deployment.

### Turning signing keys needs no restart of `queue-mcp`

Rotate whagent-net's persona signing key (`WHAGENT_SIGNING_KEY` / `WHAGENT_SIGNING_KEY_ID` on
whagent-net `api` and `worker`; keep the previous key in `WHAGENT_SIGNING_KEYS_ADDITIONAL` on
`api` until every token it signed has expired — see
[whagent_net/ENV.md](../../whagent_net/ENV.md)). `queue-mcp` caches the keys from
`FCM_MCP_WHAGENT_JWKS_URL` and refetches them once when it sees an unknown `kid`, so it picks
up the new key without a restart. **Check:** after the rotation, a new web-page question
reaches `queue-mcp` and logs no `request refused` warning; calls signed with the old key keep
verifying while that key remains published.

## 9. Troubleshooting

| Symptom | Likely cause | How to check and fix |
|---|---|---|
| Everyone looks unlinked: every queue question says "Your Slack account is not linked." | The issuer text differs between FCM's login, stored link rows and whagent-net; or the person has not linked; or old link rows carry an old issuer | Compare `FCM_OIDC_ISSUER_URL`, the `DISTINCT keycloak_iss` query and `WHAGENT_OIDC_ISSUER` character by character (step 1). Fix the setting, then relink if old rows carry the old issuer. Confirm the person's row with the check in step 3 and set `FCM_MCP_LINK_HELP` to the way that works in this workspace. |
| Every request refused (HTTP 401 `unauthenticated`; WARN `request refused`) | Address or issuer mismatch, wrong JWKS, or a bad/missing token | Read `reason=` in the `queue-mcp` log and use the table in step 8. For `wrong_audience`, make the definition's `server_url` equal `FCM_MCP_AUDIENCE` exactly via `GetAgent` + `UpdateAgent` (step 6). For `unknown_issuer`, make `FCM_MCP_WHAGENT_ISSUER` equal whagent-net's `WHAGENT_ISSUER`. For `invalid_signature`, check `FCM_MCP_WHAGENT_JWKS_URL` points at whagent-net `api`'s `/.well-known/jwks.json`. |
| "may be incomplete" every time | Missing `channels:read` / `groups:read`, scopes added without reinstalling the Slack app, or the bot is not in a private channel | Follow step 4. In `web` logs, look for `ping queue <id>: slack membership check failed (<reason>)`; the reason names a timeout, `no slack client`, or the Slack error class. Reinstall the app after scope changes and invite the bot to each private channel. |
| The role is missing | The friend is not in the group, the role is a client role instead of a realm role, or a just-granted role is not in their token yet; or trying from Slack where FCM's service account is the caller | Add the friend to `whagent-fcm-queue-friends` (step 2). Without the role a web-page start shows `caller lacks required role "whagent-fcm-queue-helper" for agent "fcm-queue-helper"`. Check Keycloak's effective roles and decode the token's `realm_access.roles`; sign out and in. For Slack use, grant the role to FCM's service account (and see [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) for the delegation permission). |
| The Agents page has no Edit button, or an update is refused | Missing or mismatched agent admin roles | Set `WHAGENT_API_ADMIN_ROLE` on `api` and the same value in `WHAGENT_AGENT_ADMIN_ROLE` on `ui`, and grant that realm role to the operator (see [whagent_net/README.md](../../whagent_net/README.md), "Keycloak role"). |
| Answers say the queues could not be read | `queue-mcp` cannot reach `web`'s queue API, the queue API is not enabled, or the service credentials differ | Check `FCM_QUEUE_API_ENABLED=true` and `FCM_QUEUE_API_URL` on `queue-mcp`; compare `FCM_QUEUE_API_TOKEN` on `web` and `queue-mcp`; `web` logs warn `queue api refused: service credential missing` or `wrong` on a mismatch, and `queue-mcp` logs the tool failure. |
| Starting the agent says it was not found | whagent-net's migrate job has not run since this release, or the agent was retired | Check `get_agent` and `list_agents`; deploy whagent-net so the migrate job registers `fcm-queue-helper` (step 6). A retired agent cannot be revived; its id is never reused. |

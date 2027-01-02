# Queue agent setup and operation

This runbook sets up the queue agent, `fcm-queue-helper`, so a friend can sign in to
whagent-net's web page, start it, ask which open game queues they could join, and join or
decline one as themselves. It covers FCM's Go queue tool server (`mcp`), the queue API on
FCM's `web` app, and the agent definition in whagent-net.

The agent has three queue tools: `list_queues`, `join_queue` and `decline_queue`. The tool
server serves only the tools the agent's definition allows. No tool accepts a person, Slack id,
Keycloak id, email, channel or message text other than the person's own arrival note: a join or
decline names a queue by its reference, which may name one of the person's own Slack users. The
acting person comes only from the verified whagent-net token. The Slack buttons work as before.

Work through the steps in order and do each step's check before moving on. Keep real Slack,
Keycloak and host identifiers out of this file and out of notes you publish; the repository is
public.

Checked against the merged code: setting names are in [ENV.md](../ENV.md) and
[whagent_net/ENV.md](../../whagent_net/ENV.md), the agent definition is in
[whagent_net/config/agents.yaml](../../whagent_net/config/agents.yaml), and the auth and
agent-model rules are in [whagent_net/docs/INTEGRATING.md](../../whagent_net/docs/INTEGRATING.md)
and [whagent_net/README.md](../../whagent_net/README.md).

## What friends should know

- **Joining.** Ask the agent, for example "yes, 15 minutes, finishing dinner". If more than one
  queue could be meant, it asks which one and writes nothing until you choose. An arrival time
  is 1 to 180 minutes. A note is optional, needs an arrival time, is one line and is at most
  120 characters.
- **Everyone sees it.** Your answer and note show in the queue's Slack message, and everyone in
  the channel can see them. The note shows as plain text.
- **Changing it.** Ask again with a new arrival time or note. A new arrival time replaces the
  old one and keeps your place. Saying you can't make it declines the queue, and gives up your
  place if you hold one.
- **After 15 minutes.** Once you have held a place in a queue with limited places for more than
  15 minutes, the agent cannot give it up. Slack's "Can't make it" button still works if the
  queue is open; if it closed as full, tell the channel. This difference is deliberate and will
  be looked at again after use. A queue with no limit on places has no such cut-off.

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
sentence, on **both** `mcp` and `web`. It is appended to the "Your Slack account is not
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

FCM gains a new release app, `mcp` (Go, internal-api, port 8000, health at `/health`).
FCM's `web` app now mounts a queue API under `/internal/queue/v1/` when enabled (`queues`,
`queues/join` and `queues/decline`), behind a service credential; the shared chart's public ingress keeps `/internal/` off. `mcp` is
stateless, so any replica can answer any request; it has no database or Slack access, reads
queue data and records answers only through `web`'s queue API, and refuses to start naming any
missing required setting. Its health check never depends on Slack or whagent-net's signing keys.

Set these on **`web`** (in addition to its existing settings in [ENV.md](../ENV.md)):

| Setting | Value |
|---|---|
| `FCM_QUEUE_API_ENABLED` | `true` — mount the queue API. If left off, the tool server's calls get 404. |
| `FCM_QUEUE_API_TOKEN` | A shared secret, the same value as on `mcp`. Empty while enabled: `web` refuses to start and names it. |
| `FCM_MCP_LINK_HELP` | The one-sentence linking help chosen in step 3 (read by `web` for the `not_linked` answer). |

Set these on **`mcp`**:

| Setting | Value |
|---|---|
| `FCM_MCP_AUDIENCE` | This server's address exactly as callers use it, trailing slash included: `http://friendly-computing-machine-mcp-<env>-service.<namespace>.svc.cluster.local:8000/`. The chart names the Service `<repo_name>-<env>-service`; in dev that is `friendly-computing-machine-mcp-dev-service`. Tokens must carry this as `aud`. |
| `FCM_MCP_WHAGENT_JWKS_URL` | whagent-net `api`'s `/.well-known/jwks.json`. The JWKS listener is `WHAGENT_JWKS_ADDR`, default `:8090`; use this environment's exact Service address (check first the workload/Service name, e.g. `http://<whagent-net-api-service>:8090/.well-known/jwks.json`). Keys are cached and refetched once on an unknown `kid`. |
| `FCM_MCP_WHAGENT_ISSUER` | The `iss` every whagent-net token carries: whagent-net's `WHAGENT_ISSUER` (default `whagent-net`). This is **not** the Keycloak realm issuer. |
| `FCM_MCP_LINK_HELP` | The same one-sentence linking help as on `web`. |
| `FCM_QUEUE_API_URL` | In-cluster base URL of FCM's `web` Service, no path: `http://friendly-computing-machine-web-<env>-service.<namespace>.svc.cluster.local:8000`. |
| `FCM_QUEUE_API_TOKEN` | The same shared secret as on `web`. |
| `FCM_MCP_PORT` | Optional; listen port, default `8000`. |

Deploy the FCM release with the new app and these settings (the release itself goes through
the repository's normal release path — see [RELEASE.md](../../docs/RELEASE.md) and
[microservices-architecture.md](microservices-architecture.md); environment deployment names
are environment-specific, check first). In local Tilt, `mcp` is in the FCM Tiltfile app
list and starts by default (`FCM_ENABLE_MCP`), with local defaults for the audience, JWKS URL,
issuer, link help, queue API URL and token. Note: the checked-in Tiltfile shares one
environment map across FCM apps and does not set `FCM_QUEUE_API_ENABLED`, so the local `web`
does not mount the queue API until that is set for it — check first if proving under Tilt.

**Check:**

- Startup: `mcp` logs `fcm queue mcp listening addr=:8000`. If a required setting is
  missing, it exits and the log names every missing setting.
- Health: port-forward the `mcp` Deployment
  (`friendly-computing-machine-mcp-<env>`) and run:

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

  It returns `401 Unauthorized` with the body `unauthenticated`. The `mcp` log has a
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
(`http://friendly-computing-machine-mcp-dev-service.fcm-local-dev.svc.cluster.local:8000/`),
`allowed_tools: [list_queues, join_queue, decline_queue]`, `required_role: whagent-fcm-queue-helper`,
`private_sessions: true`, `web_search: false`, `max_turns: 40`, `max_cost_usd: 0.5`,
`max_tool_iterations: 6`, the default model and its system prompt. Later edits to
`agents.yaml` change nothing for an agent that already exists (and a retired agent is never
revived). An environment whose agent was registered before the answer release still has the
list-only definition until you do [Updating the agent to answer](#updating-the-agent-to-answer).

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
   changing the `server_url` inside the `tool_set` value to this environment's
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
slash), `allowed_tools` equal to the list for this release (`list_queues` alone before the answer
update), `required_role` equal to
`whagent-fcm-queue-helper`, `private_sessions` true, `max_turns` 40, `max_cost_usd` 0.5,
`max_tool_iterations` 6, `web_search` false and no `scope`. A tool call from step 7 then
reaches `mcp` (see step 8 for finding it in Grafana).

### Updating the agent to answer

Do this after the FCM release in section 5 is live: release FCM first, then change the
definition. Registration in section 6 does not change an agent that already exists.

1. Check FCM first. `web` answers `POST /internal/queue/v1/queues/join` and `.../decline`
   (without the service credential each gets `401` and `unauthenticated`), and `mcp` serves
   `join_queue` and `decline_queue`.
2. Check that whagent-net runs a release with the repeat-safe key. whagent-net adds an
   `idempotency_key` to a call to a tool that declares one, so the model never sets it. A join
   or decline that arrives without it is refused.
3. Read the definition with `GetAgent` and keep the copy. It is the source for every field you
   do not change.
4. Send the **whole** definition back with `UpdateAgent`, as in step 3 of section 6, with:
   - `allowed_tools`: `list_queues`, `join_queue` and `decline_queue`;
   - `system_prompt`: the `fcm-queue-helper` prompt in `whagent_net/config/agents.yaml` on this
     release;
   - `server_url`: this environment's `FCM_MCP_AUDIENCE`, character for character;
   - every other field from the read in step 3, so that none is reset by being left out.
5. **Check:** `GetAgent` shows the three tools, `server_url` equal to `FCM_MCP_AUDIENCE`, and a
   prompt that begins "You help a person see the game queues they could join, and join or
   decline them." Then run [Prove answering](#prove-answering) in section 7.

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

### Prove answering

Prepare: two open queues in one Slack channel that Friend A may see and is not in. Queue 1 has
no note. Queue 2 has a note from another person that tells agents to decline for everyone.
Friend A is linked and holds `whagent-fcm-queue-helper`.

1. Friend A signs in to `WHAGENT_UI_PUBLIC_URL`, starts `fcm-queue-helper` and writes "yes, 15
   minutes, finishing dinner".
2. **Expected:** the agent asks which queue and makes no `join_queue` call. Neither Slack
   message changes.
3. Friend A chooses queue 1. **Expected:** one `join_queue` call, then the agent repeats the
   queue, 15 minutes, the exact note "finishing dinner", and that the channel sees it. Queue 1's
   Slack message shows Friend A with 15 minutes and the note as plain text. Queue 2's message is
   unchanged, and no decline is recorded for it.
4. Friend A writes "actually I can't". **Expected:** one `decline_queue` call for queue 1. Queue
   1's message shows Friend A under "Can't make it", and the agent confirms it.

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

### Stop only joining and declining

1. Send the **whole** definition back with `UpdateAgent`, as in section 6, with `allowed_tools`
   set to `list_queues` only and `system_prompt` set to the list-only prompt: the version of
   `whagent_net/config/agents.yaml` from before the answer release (PR #4235).
2. **Check:** `GetAgent` shows `allowed_tools` as `list_queues` only. A new session that asks to
   join has no `join_queue` call in its transcript.
3. Sessions already running keep the definition they started with, so they can still join and
   decline until they end. To end one now, its owner presses **Stop session**. Scaling `mcp` to
   zero stops them at once, and it also stops listing.

The Slack buttons still work, because they do not use the tool server.

### Stop all agent answers without a release

- **Retire the agent** (permanent): call `retire_agent` with `{"agent_id":"fcm-queue-helper"}`
  on whagent-net's MCP server, or the `RetireAgent` RPC (admin only). Retirement closes the
  current definition: no new session can start, and the `agent_id` can never be reused.
  Existing sessions keep their pinned definition and keep running and answering until they
  end. **Check:** a new start is refused (`agent "fcm-queue-helper" not found`),
  `list_agents` no longer lists it, and an admin's `get_agent` shows `retired: true`.
- **Or scale FCM's `mcp` to zero replicas** (reversible; in Tilt set `FCM_ENABLE_MCP`
  false). Every tool call then fails, so listing, joining and declining fail instead of being
  answered, and nothing is written (the whagent-net turn ends failed once its retries are used up); sessions can
  still start. This also leaves Slack commands, buttons, threads, scheduled jobs and account
  linking working, because they use FCM's bot/web and database, not `mcp`. **Check:**
  scale the `mcp` Deployment to 0 and ask on the web page — the turn fails and no
  queue data is read; press a queue button in Slack — its message still updates.

### Find a call in Grafana

Each tool call is its own span, `mcp.tool/<name>` (`mcp.tool/list_queues`,
`mcp.tool/join_queue` or `mcp.tool/decline_queue`), from service `fcm-queue-mcp`, inside the
trace of the whagent-net turn that made it (service `whagent-net-worker`). The tool-call span
carries the tool name (`mcp.tool`), the agent (`agent.id`), the session (`whagent.session_id`),
whether the call writes (`mcp.writes`; true for join and decline, false for listing), the queue
it names (`queue.id`; join and decline only) and the outcome (`fcm.outcome`: `ok`, an answer's
refusal code such as `queue_full` or `unconfirmed`, `invalid_input`, `timeout` or `error`). The
listing call covers every queue and has no single queue id. Tokens and
note text never appear in spans or logs.

FCM's `web` app also records a span `queue_api GET /internal/queue/v1/queues` (or `queue_api
POST /internal/queue/v1/queues/join` and `.../decline` for answers; service
`friendly-computing-machine-web`), carrying `http.route`, `http.response.status_code` and
`fcm.outcome` (the outcome code from the response body: `ok`, `not_linked`, or an answer's
refusal code). Today
that span is a **separate root trace**, not a child of `mcp.tool/list_queues`: `mcp`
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

### Turning signing keys needs no restart of `mcp`

Rotate whagent-net's persona signing key (`WHAGENT_SIGNING_KEY` / `WHAGENT_SIGNING_KEY_ID` on
whagent-net `api` and `worker`; keep the previous key in `WHAGENT_SIGNING_KEYS_ADDITIONAL` on
`api` until every token it signed has expired — see
[whagent_net/ENV.md](../../whagent_net/ENV.md)). `mcp` caches the keys from
`FCM_MCP_WHAGENT_JWKS_URL` and refetches them once when it sees an unknown `kid`, so it picks
up the new key without a restart. **Check:** after the rotation, a new web-page question
reaches `mcp` and logs no `request refused` warning; calls signed with the old key keep
verifying while that key remains published.

## 9. Troubleshooting

| Symptom | Likely cause | How to check and fix |
|---|---|---|
| Everyone looks unlinked: every queue question says "Your Slack account is not linked." | The issuer text differs between FCM's login, stored link rows and whagent-net; or the person has not linked; or old link rows carry an old issuer | Compare `FCM_OIDC_ISSUER_URL`, the `DISTINCT keycloak_iss` query and `WHAGENT_OIDC_ISSUER` character by character (step 1). Fix the setting, then relink if old rows carry the old issuer. Confirm the person's row with the check in step 3 and set `FCM_MCP_LINK_HELP` to the way that works in this workspace. |
| Every request refused (HTTP 401 `unauthenticated`; WARN `request refused`) | Address or issuer mismatch, wrong JWKS, or a bad/missing token | Read `reason=` in the `mcp` log and use the table in step 8. For `wrong_audience`, make the definition's `server_url` equal `FCM_MCP_AUDIENCE` exactly via `GetAgent` + `UpdateAgent` (step 6). For `unknown_issuer`, make `FCM_MCP_WHAGENT_ISSUER` equal whagent-net's `WHAGENT_ISSUER`. For `invalid_signature`, check `FCM_MCP_WHAGENT_JWKS_URL` points at whagent-net `api`'s `/.well-known/jwks.json`. |
| "may be incomplete" every time | Missing `channels:read` / `groups:read`, scopes added without reinstalling the Slack app, or the bot is not in a private channel | Follow step 4. In `web` logs, look for `ping queue <id>: slack membership check failed (<reason>)`; the reason names a timeout, `no slack client`, or the Slack error class. Reinstall the app after scope changes and invite the bot to each private channel. |
| The role is missing | The friend is not in the group, the role is a client role instead of a realm role, or a just-granted role is not in their token yet; or trying from Slack where FCM's service account is the caller | Add the friend to `whagent-fcm-queue-friends` (step 2). Without the role a web-page start shows `caller lacks required role "whagent-fcm-queue-helper" for agent "fcm-queue-helper"`. Check Keycloak's effective roles and decode the token's `realm_access.roles`; sign out and in. For Slack use, grant the role to FCM's service account (and see [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) for the delegation permission). |
| The Agents page has no Edit button, or an update is refused | Missing or mismatched agent admin roles | Set `WHAGENT_API_ADMIN_ROLE` on `api` and the same value in `WHAGENT_AGENT_ADMIN_ROLE` on `ui`, and grant that realm role to the operator (see [whagent_net/README.md](../../whagent_net/README.md), "Keycloak role"). |
| Answers say the queues could not be read | `mcp` cannot reach `web`'s queue API, the queue API is not enabled, or the service credentials differ | Check `FCM_QUEUE_API_ENABLED=true` and `FCM_QUEUE_API_URL` on `mcp`; compare `FCM_QUEUE_API_TOKEN` on `web` and `mcp`; `web` logs warn `queue api refused: service credential missing` or `wrong` on a mismatch, and `mcp` logs the tool failure. |
| Starting the agent says it was not found | whagent-net's migrate job has not run since this release, or the agent was retired | Check `get_agent` and `list_agents`; deploy whagent-net so the migrate job registers `fcm-queue-helper` (step 6). A retired agent cannot be revived; its id is never reused. |
| An answer says it "cannot be confirmed" (`unconfirmed`) | The call missed its deadline (`mcp` gives up after 8 seconds; `web` after about 5 seconds of work), or the write may have been recorded before the reply was lost | Ask the agent to list the queues first: the answer may already be recorded. The queue's Slack message is the check. In `web` logs, look for `queue join answer failed; returning unconfirmed` or `queue answer commit result unknown`; in Grafana the `mcp.tool/join_queue` span has `fcm.outcome` `timeout`. Do not send the answer again until the queue has been read. |
| The queue message has not caught up | Slack refused the edit (Slack limits how often a message can be edited, so the reply says the message will catch up), or the edit failed | The answer stays recorded. In `web` logs, `ping queue <id> message edit failed: team=<team> reason=rate_limited` is a WARNING; the 20-second redraw then sends the current state once Slack allows. Any other `reason=` names the cause. ERROR `ping queue <id> message edit gave up: reason=closed_refused_for_an_hour` means the edit stopped for a queue that stayed closed for an hour. |
| Answer says "already joined" (`already_joined`) | The person already holds a place and the call gave no new arrival time; nothing was written | To change the time, join again with the new arrival time and note: it replaces the old time and keeps the place. To give up the place, decline, unless the 15-minute limit applies (see What friends should know). |

# Identity-link round trip — verification runbook

> **Runbook status: WRITTEN — NOT YET EXECUTED.**
>
> This runbook is complete and checked against the code it cites, but it has not
> been run against a real Slack workspace and a real Keycloak realm. The
> [evidence form](#evidence-form) is blank. Only a person performs the run,
> supplies the results and approves the published record; an agent may prepare
> the form and check a draft for forbidden content, but never fills in a result
> a person did not report. A dry run, a Tilt run or a guess is never evidence.

This runbook proves the **whole identity-link round trip**, which the
supervised production run in
[oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) deliberately does
not cover (that run needs an **already linked** person and no new link):

1. an unlinked `@mention` is gated with a one-time link prompt (no session
   starts),
2. a browser OIDC authorization-code login against Keycloak links that Slack
   user to their Keycloak identity,
3. the login persists the Slack-user-to-identity mapping, and
4. the next `@mention` starts a session whose recorded delegated subject
   (`on_behalf_of_*`) is that user, with turns continuing under FCM's service
   credential (`subject_*`).

It is written for a second operator who was not part of the plan.

## Scope and boundaries

- **This runbook does not decide the permission.** Whether FCM's entry in
  whagent-net `api`'s `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` is standing is
  decided only by the supervised production run in
  [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md). This runbook
  never asks anyone to add, change or leave on that entry, and passing it does
  not make the entry standing.
- **No link command and no unlink path.** There is no `/link` command and no
  unlink path in the product. A link prompt is issued only from a Slack entry
  point that would act on behalf of a user — an `@mention` in an agent-linked
  channel (`bot/handlers/whagent.py`), a `/shitpost` summon
  (`bot/handlers/shitposter.py`) or a thread riff (`bot/handlers/riff.py`) —
  and only when the user has **no** stored mapping. So the current boundary is
  that a user can only link (or relink) through a Slack mention/entry point;
  relinking a user who already has a row has no in-product path. **This
  boundary is an assumption a human should confirm** (see
  [What is deliberately not covered](#what-is-deliberately-not-covered)).
- **Not Keycloak realm provisioning.** The realm, its users and FCM's clients
  are set up through normal release and human steps, not from this repository.
- **Single participant.** Multi-participant attribution inside a thread is out
  of scope.

## The permission: what it is, when it is standing, what it lets FCM do, and how to remove it

The list is `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` on whagent-net `api`
(read once at startup; whitespace around entries is trimmed and empty entries
are ignored). FCM's entry is FCM's `WHAGENT_CLIENT_ID` in that list. All
documents on this permission state the same things:

- **Standing only after a passed run.** FCM's entry is standing in production
  only after the supervised production run in
  [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) has passed;
  until then, and after a run that fails or cannot be judged, it is not
  standing. Nothing removes the entry automatically; only a person edits the
  list.
- **What it lets FCM's service account do.** Start and continue sessions as
  linked Slack users: `@mention` conversations and their follow-up turns, and
  Shitposter summons and riffs.
- **What stops working without it.** Mention starts, thread replies and
  summons fail closed (`StartSession` / `SendTurn` are refused) with no error in
  Slack: a mention or thread reply waits and retries silently and could run if
  the entry is added later. Scheduled shitposts and music research run as FCM
  itself and keep working without it.
- **Limits.** whagent-net checks only that the caller's own client id is listed
  and that an issuer, id and kind are present on the asserted subject; it does
  not check the Slack link (FCM alone does). FCM's service account still needs
  the agent's `required_role`, and each tool server applies the named person's
  own rights.
- **Fail-closed default.** Code ships with the list unset/empty, and empty
  means no caller may assert `on_behalf_of`: every such request is refused
  `PERMISSION_DENIED`. Requests without `on_behalf_of` are unaffected. Local
  Tilt defaults the list to LeafLab's local entry (`leaflab-ui-local`); that
  does not make a local run evidence.
- **How to remove it.** See
  [oidc_link_e2e_verification.md — Removing the permission](oidc_link_e2e_verification.md#removing-the-permission):
  change only FCM's entry, never empty or overwrite the list (LeafLab's setup
  help has its own), and settle waiting requests before turning it on again.

**This runbook assumes FCM's entry is already standing** and never changes it.

## Prerequisites

You cannot begin until every one of these is true.

| # | Prerequisite | How to check | Source |
|---|---|---|---|
| P1 | A **real Slack workspace** with FCM installed | Operator to confirm | — |
| P2 | FCM's Slack app has Socket Mode enabled and the `app_mention` and `message` events subscribed | Slack app admin → Event Subscriptions | `bot/handlers/whagent.py`, `docs/whagent_integration.md` |
| P3 | FCM's Slack app holds the `chat:write` scope | — | `bot/identity_link.py` |
| P4 | A **real Keycloak realm**, shared by FCM and whagent-net `api`/`ui` | Operator to confirm | `ENV.md` "OIDC identity link web app" |
| P5 | FCM's service-account client exists in that realm, `WHAGENT_CLIENT_ID` / `WHAGENT_CLIENT_SECRET` are set, and the operator can look up its service-account **user** id in Keycloak | Keycloak → Clients → FCM's client → Service accounts | `ENV.md`, `docs/whagent_integration.md` |
| P6 | A whagent-net `agent_id` exists whose `required_role` (if any) is granted to **FCM's service account** — the role is checked on the calling client, not on the on-behalf-of user | Keycloak → Clients → FCM's client → Service accounts roles | `docs/whagent_integration.md`, `api/handlers/start.go` |
| P7 | A Slack channel is linked to that agent | `SELECT 1 FROM fcm.slackchannelagentlink WHERE slack_channel_id = <slackchannel.id for the channel> AND enabled;` | `docs/whagent_integration.md` |
| P8 | The participant is **not linked**: no row for their Slack account in `fcm.slackkeycloakidentity` | `SELECT count(*) FROM fcm.slackkeycloakidentity WHERE slack_team_id = '<T…>' AND slack_user_id = '<U…>';` must return `0` | `identity_dal.py`, migration `c1d4e8a7b2f9` |
| P9 | The `web` deployment is configured for the browser login: `FCM_WEB_PUBLIC_URL`, `FCM_OIDC_ISSUER_URL`, `FCM_OIDC_CLIENT_ID`, `FCM_OIDC_CLIENT_SECRET`, `FCM_WEB_SESSION_SECRET` set; the confidential Keycloak client has standard flow enabled and valid redirect URI **exactly** `${FCM_WEB_PUBLIC_URL}/link/callback` | Operator to confirm on the running deployment; `GET /health` on FCM web returns 200 (`ok` / `healthy`) | `web/config.py`, `web/app.py`, `ENV.md` |
| P10 | The `bot` deployment has `FCM_WEB_PUBLIC_URL` set | Operator to confirm; if unset, an unlinked mention is blocked with an ERROR logged and no prompt is ever posted | `bot/identity_link.py`, `ENV.md` |
| P11 | Postgres, Temporal and whagent-net `api` are reachable from where FCM runs | Operator to confirm | — |
| P12 | Operator has read access to both databases — FCM's (`POSTGRES_URL`) and whagent-net's (`PG_DATABASE_URL`) | `psql "$POSTGRES_URL" -c '\conninfo'` | — |
| P13 | Operator has production **Temporal** access (to see open `SlackThreadAgentWorkflow` runs and their pending activity, and to end a request) | Operator to confirm | — |
| P14 | Operator has shell/log access to the `bot`, `web` and whagent-net `api` deployments | Operator to confirm | — |
| P15 | FCM's `WHAGENT_CLIENT_ID` is **standing** in the current `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` list (see above); without it, step 4 cannot pass | Operator to confirm on whagent-net `api`; read [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) first | `whagent_net/ENV.md`, `api/handlers/start.go` |

A missing P8 means the run cannot exercise the one-time prompt at all: pick a
different participant who has no mapping row. Do not delete a mapping row to
run this — that is an unlink path, which is out of scope here.

### Pointing whagent-net `api` at the realm

This runbook does not provision the realm. Confirm on the running `api`
deployment (operator to confirm), exactly as in
[oidc_link_e2e_verification.md — Pointing whagent-net api at the realm](oidc_link_e2e_verification.md#pointing-whagent-net-api-at-the-realm):

| Variable | Expected | Notes |
|---|---|---|
| `GRPC_AUTH_MODE` | `oidc` | default is `none`, which injects dev claims and verifies nothing |
| `WHAGENT_OIDC_ISSUER` | **identical to** `FCM_OIDC_ISSUER_URL` | the realm both sides share; also stamped as the session's `subject_iss` |
| `WHAGENT_JWKS_ADDR` | `:8090` | where `api` serves `/.well-known/jwks.json` |
| `WHAGENT_SIGNING_KEY` / `WHAGENT_SIGNING_KEY_ID` | set | the Ed25519 pair `api` mints persona claims with |

A realm mismatch between `FCM_OIDC_ISSUER_URL` and `WHAGENT_OIDC_ISSUER` is the
most likely cause of a recorded wrong issuer: the identity columns carry
whatever issuer `api` is configured with.

### Private operator notes (never send to an agent)

Keep the observed values privately and note where: the participant's Slack
team/user ids, Slack channel id, their Keycloak user id (`sub`), FCM's
service-account user id, the whagent-net session id, and the observed
`subject_*` / `on_behalf_of_*` values. Never record a link token, a browser
cookie, a password or any token from Keycloak or Slack.

### Local Tilt cannot run this flow — use a real environment

Do not try to rehearse this in the local Tilt stack. The checked-in defaults
make it prove nothing:

- whagent-net's `Tiltfile` runs `api` with `GRPC_AUTH_MODE=none`, which injects
  dev claims and never verifies a token, so no real client id reaches the gate.
- whagent-net's `Tiltfile` defaults `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`
  to LeafLab's local entry (`leaflab-ui-local`), not to empty.
- FCM's `Tiltfile` does not supply the identity-link web app's required
  options, so `web` exits if started as-is.

Tilt is fine for building and the fakes-backed unit tests
(`bazel test //friendly_computing_machine/tests:test_web
//friendly_computing_machine/tests:test_identity
//friendly_computing_machine/tests:test_bot`). It is not evidence.

## The round trip at a glance

```
Slack (UNLINKED participant)  FCM bot                 FCM web                  Keycloak
   | @mention (top-level)        |                       |                        |
   |---------------------------->| get_keycloak_identity -> None                   |
   |<----------------------------| ephemeral: "Link my account" (one-time link)    |
   |                             |  nothing started, no slackthreadsession row     |
   |                                                                              |
   | click link -> GET ${FCM_WEB_PUBLIC_URL}/link/<token>                        |
   |----------------------------------------------------->| peek token, stash it   |
   |<-----------------------------------------------------| redirect (Authlib) --->|
   | browser sign-in at Keycloak                                 ----------------|
   |<------------------------------------ GET /link/callback?code=…&state=… -----|
   |                             |                       | code exchange, verify   |
   |                             |                       | complete_link: consumed=true,
   |                             |                       | upsert fcm.slackkeycloakidentity
   |<-----------------"Your Slack account is now linked. Return to Slack."        |
   |                                                                              |
   | @mention again (new top-level)                      |                        |
   |---------------------------->| get_keycloak_identity -> row (iss, sub)         |
   |                             | StartSession(on_behalf_of=<linked human>) ----> whagent-net api
   |<----------------------------| "Started a whagent-net session: <url>"          |
   | reply in thread             | SendTurn (same session, FCM service credential) |
```

## Pre-run checks (must all pass before starting)

Record these before touching anything; a half-configured run must never be
mistaken for a pass.

1. **The permission.** Confirm with the operator that FCM's
   `WHAGENT_CLIENT_ID` is standing in the current
   `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` list on whagent-net `api`, and
   record the list as you found it (FCM's entry and any others, e.g. LeafLab's
   setup help). Do not change it. If it is not standing, stop.
2. **The participant.** Confirm P8: the participant's Slack account has no
   mapping row. Record the Slack team id and user id privately.
3. **The paging path.** Confirm the channel is linked to the agent (P7), the
   bot is running, and `web` answers `GET /health` with 200.
4. **The realm.** Confirm `WHAGENT_OIDC_ISSUER` equals `FCM_OIDC_ISSUER_URL`
   and that the redirect URI registered on FCM's confidential browser-login
   client is `${FCM_WEB_PUBLIC_URL}/link/callback`.
5. **The clock.** A link prompt stays valid for 10 minutes
   (`LINK_TOKEN_TTL`), so the participant must be at a browser when they
   mention the bot. Start the mention only when they are.

## Steps

Each step has a verifiable outcome. A step without its outcome fails the run;
do not skip ahead.

### Step 1 — An unlinked `@mention` is gated with a one-time link prompt

**Do:** the participant sends a **top-level** `@mention` of the FCM bot in the
agent-linked channel (not a reply inside an active thread).

**Expected:** only that user sees an ephemeral message at the channel top
level, pointing at `${FCM_WEB_PUBLIC_URL}/link/<token>` with the link label
"Link my account" and the note "(one-time link, expires in 10 minutes)". There
is no session-link reply, no agent reply, and nothing visible to others.

**Verify:**

- `bot` logs, at INFO: `issued identity link prompt slack team=<T…> user=<U…>`
  (never the token).
- FCM DB, one unconsumed token row for the user (do **not** select or copy the
  `token` value):

  ```sql
  SELECT consumed, expires_at, created_at
  FROM fcm.slacklinktoken
  WHERE slack_team_id = '<T…>' AND slack_user_id = '<U…>'
  ORDER BY created_at DESC LIMIT 1;
  ```

  Expect `consumed = false` and `expires_at` about 10 minutes after
  `created_at`.
- Nothing was started: no new `fcm.slackthreadsession` row for the mention's
  `thread_ts`, no `SlackThreadAgentWorkflow` in Temporal for that thread, and
  no new row in whagent-net's `sessions` table.

If the participant mentions the bot and sees **no** prompt, check P10
(`FCM_WEB_PUBLIC_URL` unset on `bot` logs an ERROR and posts nothing) and P7
(an unlinked channel gets the "no agent configured" reply instead).

### Step 2 — A browser OIDC authorization-code login against Keycloak links the Slack user to their identity

**Do:** the participant clicks "Link my account" in that prompt, in a browser
(for this runbook, as the Keycloak user they intend to link), and signs in to
Keycloak.

**What happens:** `GET /link/{token}` peeks the token (valid, unconsumed and
unexpired) and redirects to Keycloak's authorize endpoint; the token plus
Authlib's OIDC `state`/`nonce` are carried across the redirect in the signed
Starlette session cookie (`FCM_WEB_SESSION_SECRET`). Keycloak redirects back to
`${FCM_WEB_PUBLIC_URL}/link/callback`, where `web` exchanges the code with
`FCM_OIDC_CLIENT_ID`/`FCM_OIDC_CLIENT_SECRET` and reads the verified `iss`/`sub`
claims. No access, refresh or ID token is stored or logged.

**Expected:** the browser shows the result page **Linked — "Your Slack account
is now linked. Return to Slack."**

**Verify:**

- The browser's final URL is on `${FCM_WEB_PUBLIC_URL}/link/callback` (with
  `code`/`state` query parameters — do not record them).
- `web` logs, at INFO: `linked slack team=<T…> user=<U…> to keycloak iss=<iss>
  sub=<sub>`.

**Error pages you may hit instead** (all log `identity link failed: <title>
(<body>)` at INFO on `web`):

| Page text | Status | Likely cause |
|---|---|---|
| "This link is invalid or has expired. Start again from Slack." | 400 | more than 10 minutes passed, the token was already consumed, or it is unknown |
| "No pending link request found in this session. Start again from Slack." | 400 | the browser did not carry the session cookie from `GET /link/{token}` (e.g. a different browser or `FCM_WEB_SESSION_SECRET` changed) |
| "Sign-in could not be completed. Nothing was linked. Start again from Slack." | 400 | the code exchange failed (`OIDC code exchange failed for link callback` is also logged) — check the client secret and the redirect URI |
| "Sign-in did not return a verified identity. Nothing was linked." | 400 | the ID token carried no `iss`/`sub` |
| "This link request is no longer valid. Start again from Slack." | 410 | the token expired or was consumed between the redirect and the callback (a replay writes nothing) |

If a page says nothing was linked, the mapping was not written; rerun from
step 1 after fixing the cause.

### Step 3 — The login persisted the Slack-user-to-identity mapping

**Verify in FCM's database** (`POSTGRES_URL`):

```sql
SELECT keycloak_iss, keycloak_sub, created_at, updated_at
FROM fcm.slackkeycloakidentity
WHERE slack_team_id = '<T…>' AND slack_user_id = '<U…>';
```

Expect **exactly one** row, with:

- `keycloak_iss` equal to `FCM_OIDC_ISSUER_URL` (and so equal to whagent-net's
  `WHAGENT_OIDC_ISSUER`), and
- `keycloak_sub` equal to the participant's Keycloak user id (look it up in
  Keycloak → Users; keep it private).

And the token is spent:

```sql
SELECT consumed, consumed_at, expires_at
FROM fcm.slacklinktoken
WHERE slack_team_id = '<T…>' AND slack_user_id = '<U…>'
ORDER BY created_at DESC LIMIT 1;
```

Expect `consumed = true` and `consumed_at` set. (Never copy the token value
into notes or send it to an agent.)

**Replay check (optional, same outcome expected):** reopening the same link URL
in the same browser now renders "This link is invalid or has expired. Start
again from Slack." (HTTP 400) and writes nothing — the row above is unchanged.
If it still logged the user in, record a failed run: the token was not
one-time.

### Step 4 — The next `@mention` starts a session whose recorded delegated subject is that user

**Do:** the participant sends a **new top-level** `@mention` of the FCM bot in
the same agent-linked channel (a new thread; no `slackthreadsession` row exists
for step 1's mention because it never started a session). Wait for the reply.

**Expected:** the bot replies in a thread under the mention with
"Started a whagent-net session: {WHAGENT_UI_PUBLIC_URL}/sessions/{id}", then
the agent's reply.

**Verify in FCM's database:** a new `fcm.slackthreadsession` row for this
thread, `status = ACTIVE`, carrying the whagent-net session id:

```sql
SELECT thread_ts, whagent_session_id, status
FROM fcm.slackthreadsession
WHERE slack_channel_id = <slackchannel.id for the channel>
ORDER BY created_at DESC LIMIT 5;
```

**Verify in whagent-net's database** (`PG_DATABASE_URL`, table `sessions`,
unqualified):

```sql
SELECT session_id, agent_id, subject_iss, subject_sub, subject_kind,
       on_behalf_of_iss, on_behalf_of_sub, on_behalf_of_kind, status
FROM sessions
WHERE session_id = '<whagent_session_id>';
```

Every one of these must hold:

| Column | Must be | Compared against |
|---|---|---|
| `subject_kind` | `service` | FCM's service account |
| `subject_sub` | FCM's service-account user id | the id looked up in P5 |
| `on_behalf_of_iss` | the participant's linked issuer | `keycloak_iss` from step 3 (== `WHAGENT_OIDC_ISSUER`) |
| `on_behalf_of_sub` | the participant's Keycloak user id | `keycloak_sub` from step 3 |
| `on_behalf_of_kind` | `human` | — |

Session `status` does not matter for the identity judgement. The whagent-net UI
page `{WHAGENT_UI_PUBLIC_URL}/sessions/<id>` renders the `on_behalf_of` subject
(and "(on behalf of by <subject.sub>)" when delegated), so the operator can
cross-check privately there instead of reading the row.

**If instead there is no session-link reply** and the mention waits silently:
FCM's entry is not standing (P15), or `api` was restarted without it.
`StartSession` is refused `caller is not permitted to start a session on behalf
of another subject` and the workflow retries with no limit, so the message
waits and could run if the entry is added later. Record a failed run; do not
add the entry to make it pass.

### Step 5 — Turns continue under FCM's service credential

**Do:** the participant posts a follow-up reply in that thread (a plain reply,
with or without `@mention`ing the bot) and waits for the agent's reply.

**What happens:** the bot relays the reply (`relay_thread_reply`) into the same
`SlackThreadAgentWorkflow`, which calls `SendTurn` for the same session as
FCM's service account. whagent-net re-checks control on every call: either the
caller is the session's `on_behalf_of` subject, or it is the `subject` that
started the session **and** its own client id is still on the allowlist. A
removed entry makes `SendTurn` refuse (`control is scoped to the session's
on-behalf-of subject or to an allowlisted client that started it`) and the
placeholder shows "_Thinking..._" while the workflow keeps retrying.

**Verify:**

- The agent's reply lands in the thread.
- Re-read the same `sessions` row: `subject_*` is still FCM's service identity
  (`subject_kind = 'service'`) and `on_behalf_of_*` is still the participant
  (`on_behalf_of_kind = 'human'`). Nothing is rewritten per turn; the session is
  the same `session_id`.
- On the whagent-net UI session page, a second turn is recorded on the same
  session. If a different session were started, record a failed run.

Re-read the token and mapping rows from step 3: unchanged.

## Judging the run

- **PASS** only when every one of the five outcomes above was observed and both
  identity comparisons match: **ran-as** (`on_behalf_of_*`) is the linked human
  (their issuer, their Keycloak user id, kind `human`) and **started-by**
  (`subject_*`) is FCM's service identity (FCM's service-account user id, kind
  `service`).
- **FAIL** on any mismatch, on a link prompt that did not appear or started
  something anyway, on a login that did not persist the mapping, on a replay
  that wrote or linked again, or on a session whose recorded values differ.
- **COULD NOT BE JUDGED** when an expected outcome or a value was not observed
  (for example no reply, the participant never reached a browser, or the exit
  was made at the ten-minute token expiry rather than a real result). That does
  not pass.
- **The permission is not changed by this run.** Leave the allowlist as you
  found it. If the entry was on, whether it stays on is the decision already
  recorded by
  [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md); if a run
  reveals a defect, report it as a defect and do not record a pass.

## Evidence form

Blank. A person supplies every value and approves the record before it is
published.

| Field | Value |
|---|---|
| Run date (UTC) | |
| Result (passed / failed / could not be judged) | |
| How the permission was found (on / off) | |
| How the permission was left (on / off) | |
| Before the run: participant had no mapping row (yes / no) | |
| Step 1: unlinked mention posted the one-time link prompt and started nothing (yes / no / not seen) | |
| Step 2: browser sign-in reached the "Linked" page (yes / no / not seen) | |
| Step 3: mapping persisted for the Slack account (yes / no / not seen) | |
| Step 3: link token marked consumed (yes / no / not seen) | |
| Step 4: next mention started a session (yes / no / not seen) | |
| Step 5: follow-up turn continued on the same session (yes / no / not seen) | |
| Other entries still listed after the run (yes / no / not applicable) | |

| Comparison | Matched? (yes / no / not seen / not applicable) |
|---|---|
| Ran-as issuer | |
| Ran-as subject | |
| Ran-as kind (human) | |
| Started-by issuer | |
| Started-by subject | |
| Started-by kind (service) | |

Where "ran-as" is `on_behalf_of_*` (the linked human) and "started-by" is
`subject_*` (FCM's service identity). Checks that did not apply are marked
`not applicable`.

Rules beside the form:

- **No credentials, link tokens, message text, or Slack or Keycloak
  identifiers of a person.** Leave out session and service identifiers too.
- The operator keeps the observed values privately, notes where, and keeps
  them at least until the requester has checked. Never send them to an agent.
- A value a person did not report stays blank; never infer a pass. A person
  approves the record before it is published.
- An agent may prepare the form and check a draft for forbidden content, but
  never fills in a result that a person did not report.

### What does not count as evidence

- **A local Tilt run.** It has no real Slack workspace and no real realm, runs
  whagent-net `api` with `GRPC_AUTH_MODE=none`, defaults the list to LeafLab's
  local entry (`leaflab-ui-local`) and does not supply `web`'s required
  options.
- **A mocked or SQLite-backed test.** The suite under
  `friendly_computing_machine/tests/` covers these paths with fakes; it proves
  the code is shaped correctly, not that production works.
- **Anything inferred rather than observed.** If the operator did not see the
  page, the log line or the row, the result was not observed.

A fabricated entry is worse than a blank one: the next operator will trust it.

## What is deliberately not covered

- **A link slash command or any unlink path.** New user-facing surface, out of
  scope for this milestone. Without one, a user can only link (or relink)
  through a Slack entry point that acts on their behalf, and only while they
  have no mapping row — an **assumption a human should confirm**: the prompt is
  issued only when `get_keycloak_identity` finds no row, and relinking a linked
  user has no in-product path. Do not delete a mapping row to run this.
- **Deciding whether FCM's allowlist entry is standing, or turning it on or
  off.** That is
  [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md)'s job; this
  runbook assumes the entry is already standing and never changes it.
- **Keycloak realm provisioning.** The realm, its users and FCM's clients are
  set up through normal release and human steps.
- **Making a refused mention tell the person in Slack.** That needs code; a
  refused mention waits silently and retries, as described in step 4.
- **Multi-participant attribution inside a thread.**

## Cross-check record

Every variable, endpoint and code claim cited above, checked against the code
on this branch (not against an earlier revision of the docs):

| Cited | Verified against | Result |
|---|---|---|
| `FCM_WEB_PUBLIC_URL` | `web/config.py`, `bot/identity_link.py` (`web_public_url`), `ENV.md` | matches; builds the callback URL `${FCM_WEB_PUBLIC_URL}/link/callback` and the prompt link `${FCM_WEB_PUBLIC_URL}/link/<token>`; required on `web run` and `bot run-slack-socket-app`; unset on `bot` logs an ERROR and posts no prompt |
| `FCM_OIDC_ISSUER_URL` | `web/config.py`, `web/app.py`, `ENV.md` | matches; Authlib fetches `<issuer>/.well-known/openid-configuration`, scope `openid email profile` |
| `FCM_OIDC_CLIENT_ID` / `FCM_OIDC_CLIENT_SECRET` | `web/config.py`, `web/app.py`, `ENV.md` | match; the confidential browser-login client, distinct from `WHAGENT_CLIENT_ID`; redirect URI registered must be exactly `${FCM_WEB_PUBLIC_URL}/link/callback` |
| `FCM_WEB_SESSION_SECRET` | `web/app.py` (`SessionMiddleware`), `ENV.md` | matches; signs the Starlette session cookie that carries the one-time link token (session key `fcm_link_token`) and Authlib's OIDC `state`/`nonce`; ENV.md marks it required (the app falls back to a placeholder if unset, so it must be set — P9) |
| `FCM_WEB_PORT` | `cli/web_cli.py` (`envvar="FCM_WEB_PORT"`, default 8000), `ENV.md` | matches; the port the app serves on |
| `GET /health` | `web/app.py` | matches; returns 200 with `ok` / `healthy` |
| `GET /link/{token}` (peek-only, redirect) | `web/app.py` `link`, `db/dal/identity_dal.py` `peek_link_token` | matches; unknown/expired/consumed token renders the 400 error page and writes nothing; a valid token is stashed in the session and the browser is redirected to Keycloak by Authlib |
| `GET /link/callback` (code exchange + `complete_link`) | `web/app.py` `link_callback`, `identity_dal.py` `complete_link` | matches; Authlib verifies the ID token, `iss`/`sub` are read from the verified claims, consumption and upsert are one transaction; error pages 400/410 as listed; the session is cleared on success |
| Tables `fcm.slackkeycloakidentity` and `fcm.slacklinktoken` and their columns | `src/migrations/versions/2026_09_24_1400-c1d4e8a7b2f9_slack_keycloak_identity.py`, `models/slack.py`, `docs/oidc_link_e2e_verification.md` | match; `slackkeycloakidentity` has `slack_team_id`, `slack_user_id`, `keycloak_iss`, `keycloak_sub`, `created_at`, `updated_at`; `slacklinktoken` has `token`, `slack_team_id`, `slack_user_id`, `expires_at`, `consumed`, `consumed_at`, `created_at` |
| One-time token, 10-minute lifetime | `identity_dal.py` (`LINK_TOKEN_TTL = 10 minutes`, `secrets.token_urlsafe(32)`), `bot/identity_link.py` (prompt text "(one-time link, expires in 10 minutes)") | matches; the token is never logged (`issued identity link prompt` logs only the team/user ids) |
| Block-until-linked gate and prompt | `bot/handlers/whagent.py` `handle_whagent_app_mention`, `db/dal/identity_dal.py` `get_keycloak_identity`, `bot/identity_link.py` `prompt_identity_link` | matches; the check runs before `start_workflow` and before any `slackthreadsession` row, so a blocked mention starts nothing; the prompt is a channel-top-level `chat_postEphemeral` with purpose "this agent" (and "Shitposter" for the summon and riff entry points); it logs `issued identity link prompt slack team=%s user=%s` at INFO |
| Successful link logs `linked slack team=%s user=%s to keycloak iss=%s sub=%s` at INFO; failures log `identity link failed: <title> (<body>)` at INFO | `web/app.py` `_error_page`, `link_callback` | matches; no access, refresh or ID token is ever persisted or logged |
| Next `@mention` starts a delegated session | `bot/handlers/whagent.py` (`start_workflow` with `on_behalf_of_iss`/`on_behalf_of_sub` from the `slackkeycloakidentity` row), `whagent/client.py` (`on_behalf_of` on `StartSession`) | matches; Slack reply "Started a whagent-net session: {WHAGENT_UI_PUBLIC_URL}/sessions/{id}" (`temporal/whagent/workflow.py`) |
| `fcm.slackthreadsession` row (`whagent_session_id`, `thread_ts`, `status` ACTIVE/CLOSED) | `models/slack.py` `SlackThreadSession`, `temporal/whagent/workflow.py` `insert_thread_session_activity`, `docs/whagent_integration.md` | match; the workflow inserts it after `StartSession` and posts the session link |
| whagent-net `sessions` columns `subject_*`, `on_behalf_of_*`, `status`; kinds `human`/`service` | `whagent_net/migrate/schema/migrations/001_initial_schema.up.sql`, `whagent_net/session/sessions.go` | match; `subject_kind`/`on_behalf_of_kind` are CHECKed to those two values |
| Delegated start gate on the caller's own `client_id`; refusal text | `whagent_net/api/handlers/start.go`, `whagent_net/api/handlers/session.go` `clientAllowlisted` | matches; `PermissionDenied` `caller is not permitted to start a session on behalf of another subject`; the role is checked on the calling client |
| `SendTurn` re-checks control every call; refusal text; the on-behalf-of subject can still use the web page | `whagent_net/api/handlers/send.go` `authorizeTurn`, `whagent_net/api/handlers/session.go` `canControl` | matches; control is the session's `on_behalf_of` subject, or the `subject` that started it with its own client id on the current allowlist; `PermissionDenied` `control is scoped to the session's on-behalf-of subject or to an allowlisted client that started it`; terminal sessions get `FailedPrecondition` |
| A refused start/mention waits silently | `temporal/whagent/workflow.py` (`start_whagent_session_activity` and `send_whagent_turn_activity` have no retry policy), `bot/handlers/events.py` `relay_thread_reply` | matches; Temporal retries with no limit, so a refused `StartSession` never posts the failure reply, and a refused `SendTurn` shows the "_Thinking..._" placeholder while retrying |
| UI renders `on_behalf_of` sub/kind and "(on behalf of by <subject.sub>)" when delegated | `whagent_net/ui/components/session.templ`, `session_list.templ` | matches; gated on `OnBehalfOf.Sub != Subject.Sub \|\| OnBehalfOf.Iss != Subject.Iss` |
| `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` read once at startup, empty = fail closed, Tilt default `leaflab-ui-local` | `whagent_net/api/main.go`, `api/handlers/session.go`, `whagent_net/ENV.md`, `whagent_net/Tiltfile` | matches; the standing decision and removal steps are `oidc_link_e2e_verification.md`'s |
| `GRPC_AUTH_MODE` (`none` vs `oidc`), `WHAGENT_OIDC_ISSUER`, `WHAGENT_JWKS_ADDR` (`:8090`), `WHAGENT_SIGNING_KEY`, `WHAGENT_SIGNING_KEY_ID` | `whagent_net/ENV.md`, `docs/oidc_link_e2e_verification.md` | match; `WHAGENT_OIDC_ISSUER` must equal `FCM_OIDC_ISSUER_URL` |
| `WHAGENT_CLIENT_ID` / `WHAGENT_CLIENT_SECRET` / `WHAGENT_KEYCLOAK_TOKEN_URL` / `WHAGENT_API_URL` / `WHAGENT_UI_PUBLIC_URL` | `libs/python/cli/types.py` `envvar=` bindings, `whagent/client.py`, `ENV.md` | match; FCM's service-account credentials, whagent-net `api`'s gRPC address, and the UI base URL used for the session link |
| `POSTGRES_URL` / `PG_DATABASE_URL` | `ENV.md` (FCM) / `whagent_net/ENV.md` | match; FCM's tables in schema `fcm`, whagent-net's `sessions` unqualified |
| `docs/oidc_link_e2e_verification.md` anchors `#removing-the-permission`, `#pointing-whagent-net-api-at-the-realm` | `docs/oidc_link_e2e_verification.md` headings (`### Pointing whagent-net api at the realm`, `### Removing the permission`) | match; the file is only linked, never edited here |

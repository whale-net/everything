# OIDC identity link — production verification runbook

> **Runbook status: EXECUTED — supervised production run on 2027-01-02, passed.**
>
> These instructions are complete and checked against the code they cite, but
> finishing them is **not permission to start**. The supervised production run
> is a separate, person-only task; its result is recorded in
> [the evidence form](#k-evidence-form), which a person approved before
> publishing. A dry run, a Tilt run or a guess is never evidence and must never
> be recorded; see [What does not count as evidence](#what-does-not-count-as-evidence).

This runbook proves, in one supervised production run, that an AI session
started from a Slack mention by a Slack user who is **already** linked to a
Keycloak identity runs as that linked person, and that FCM's service identity
started it:

- **PASS** only when the stored session record shows `on_behalf_of_*` as the
  linked human and `subject_*` as FCM's own service identity.
- **FAIL** on any mismatch.
- **COULD NOT BE JUDGED** when there is no reply, or a value is missing, at the
  judging cutoff. That does not pass.

FCM's permission — FCM's entry in `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` on
whagent-net `api` — stays on only if the run passes. It is written for a second
operator who was not part of the plan.

## The permission: what it is, when it is standing, and how to remove it

"The list" is `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` on whagent-net `api`
(read once at startup; whitespace around entries is trimmed and empty entries
are ignored). "FCM's entry" is FCM's `WHAGENT_CLIENT_ID` in that list. All
documents on this permission state the same things:

- **Standing only after a passed run.** The requester approved FCM's entry as
  standing in production, but only once the supervised run in this runbook has
  passed. Until then it is not standing, and it is not a setup step. A run that
  fails or cannot be judged removes it, even if the entry was already on.
  Nothing removes the entry automatically; only a person edits the list.
- **What it lets FCM's service account do.** Start and continue sessions as
  linked Slack users: @mention conversations and their follow-up turns, and
  Shitposter summons and riffs. Without it those fail for linked users.
  Scheduled posts and music research run as FCM itself and keep working.
- **What it allows, and its limits.** whagent-net checks only that the caller's
  own client id is listed and that an issuer, id and kind are present on the
  asserted subject. It does not check the Slack link; only FCM does. So whoever
  holds FCM's service-account credentials could name any person, linked or not,
  and could read and continue sessions that account started. Limits: FCM's
  account still needs the agent's role where the agent requires one, and each
  tool server applies the named person's own rights.
- **LeafLab's setup help has its own separate entry.** Production is expected to
  list LeafLab's entry as well (operator to confirm). Change only FCM's entry;
  never empty or overwrite the list.
- **How to remove it.** See
  [J. Later: removing the permission, or turning it on again](#j-later-removing-the-permission-or-turning-it-on-again).

### Fail-closed default

Code ships with the list unset/empty, and empty means *no caller may assert
`on_behalf_of`*: every such request is refused `PERMISSION_DENIED`. Requests
that carry no `on_behalf_of` are unaffected. Changing the list is a change to a
security control and is done only as described below, by a person.

The local Tilt stack does **not** ship an empty list: whagent-net's `Tiltfile`
defaults it to LeafLab's local entry (`leaflab-ui-local`). Tilt still proves
nothing for this run (see [What does not count as evidence](#what-does-not-count-as-evidence)).

In commands below, `<whagent-net-api-deployment>` is a placeholder: the Helm
charts name a deployment `<domain>-<app>-<environment>`, so it is likely
`whagent-net-api-<environment>`, **operator to confirm** in the cluster. Likewise
`<namespace>` is the namespace the operator confirms.

## Prerequisites

You cannot begin until every one of these is true. A half-configured run must
never be mistaken for a pass, so check them explicitly rather than assuming.

| # | Prerequisite | How to check | Source |
|---|---|---|---|
| P1 | A **real Slack workspace** with FCM installed | Operator to confirm | — |
| P2 | FCM's Slack app has Socket Mode enabled and the `app_mention` and `message` events subscribed | Slack app admin → Event Subscriptions | `bot/handlers/whagent.py` |
| P3 | FCM's Slack app holds the `chat:write` scope | — | `bot/handlers/whagent.py` |
| P4 | A **real Keycloak realm**, shared by FCM and whagent-net `api`/`ui` | Operator to confirm | `ENV.md` "OIDC identity link web app" |
| P5 | FCM's service-account client exists in that realm, `WHAGENT_CLIENT_ID` / `WHAGENT_CLIENT_SECRET` are set, and the operator can look up its service-account **user** id in Keycloak | Keycloak → Clients → FCM's client → Service accounts | `ENV.md`, `docs/whagent_integration.md` |
| P6 | A whagent-net `agent_id` exists whose `required_role` (if any) is granted to **FCM's service account** — whagent-net checks the role on the calling client, not on the on-behalf-of user | Keycloak → Clients → FCM's client → Service accounts roles | `docs/whagent_integration.md`, `api/handlers/start.go` |
| P7 | A Slack channel is linked to that agent | `SELECT 1 FROM fcm.slackchannelagentlink WHERE slack_channel_id = '<C…>' AND enabled;` | `docs/whagent_integration.md` |
| P8 | The participant is **already linked**: a row for their Slack account exists in `fcm.slackkeycloakidentity` | `SELECT 1 FROM fcm.slackkeycloakidentity WHERE slack_team_id = '<T…>' AND slack_user_id = '<U…>';` | `identity_dal.py`, migration `c1d4e8a7b2f9` |
| P9 | Postgres, Temporal, and whagent-net `api` are reachable from where FCM runs | Operator to confirm; `GET /health` on FCM web returns 200 | — |
| P10 | Operator has read access to both databases — FCM's (`POSTGRES_URL`) and whagent-net's (`PG_DATABASE_URL`) | `psql "$POSTGRES_URL" -c '\conninfo'` | — |
| P11 | Operator has production **Temporal** access (to see open `SlackThreadAgentWorkflow` runs and their pending activity, and to end a request) | Operator to confirm | — |
| P12 | Operator has shell/log access to the `bot` and whagent-net `api` deployments | Operator to confirm | — |

### Pointing whagent-net `api` at the realm

This runbook does not provision the realm. It assumes `api` already talks to
the same realm FCM does, because otherwise FCM's service-account token cannot
be verified and the session cannot start at all. Confirm on the running `api`
deployment (operator to confirm):

| Variable | Expected | Notes |
|---|---|---|
| `GRPC_AUTH_MODE` | `oidc` | default is `none`, which injects dev claims and verifies nothing |
| `WHAGENT_OIDC_ISSUER` | **identical to** `FCM_OIDC_ISSUER_URL` | the realm both sides share; also stamped as the session's `subject_iss` |
| `WHAGENT_JWKS_ADDR` | `:8090` | where `api` serves `/.well-known/jwks.json` |
| `WHAGENT_SIGNING_KEY` / `WHAGENT_SIGNING_KEY_ID` | set | the Ed25519 pair `api` mints persona claims with |

A realm mismatch between `FCM_OIDC_ISSUER_URL` and `WHAGENT_OIDC_ISSUER` is the
single most likely cause of "the token is accepted but the session runs as the
wrong issuer": the identity columns carry whatever issuer `api` is configured
with.

### Private operator notes (never send to an agent)

Fill these in privately before starting. Observed values belong here and in
the private notes K describes — never in the published record and never to an
agent.

```
RUN_DATE=                     # UTC date of the run
FCM_WEB_PUBLIC_URL=           # externally-reachable base URL of FCM's web app, no trailing slash
FCM_OIDC_ISSUER_URL=          # Keycloak realm issuer (same as WHAGENT_OIDC_ISSUER)
WHAGENT_CLIENT_ID=            # FCM's service-account client id; FCM's entry in the list
WHAGENT_KEYCLOAK_TOKEN_URL=   # .../realms/<realm>/protocol/openid-connect/token
WHAGENT_UI_PUBLIC_URL=        # base URL FCM posts <url>/sessions/<id> with
SLACK_TEAM_ID=                # the Slack workspace id
SLACK_USER_ID=                # the linked participant's Slack user id
CHANNEL_SLACK_ID=             # the low-traffic channel's Slack id
AGENT_ID=                     # from P6
PARTICIPANT_LINK_ISS=         # from fcm.slackkeycloakidentity.keycloak_iss
PARTICIPANT_LINK_SUB=         # from fcm.slackkeycloakidentity.keycloak_sub
FCM_SERVICE_ACCOUNT_USER_ID=  # Keycloak service-account USER id for FCM's client (P5)
SESSION_ID=                   # read in G
JUDGING_CUTOFF=               # set in G, before starting
```

`WHAGENT_CLIENT_ID` (FCM's client id) is used **only** for the list/gate check.
It is not the value expected in `subject_sub`: that is the Keycloak
service-account **user** id, looked up by a person before the run.

### Local Tilt cannot run this flow — use a real environment

Do not try to rehearse this in the local Tilt stack. The checked-in defaults
make it prove nothing:

- whagent-net's `Tiltfile` runs `api` with `GRPC_AUTH_MODE=none`, which injects
  dev claims and never verifies a token, so no real client id reaches the gate.
- whagent-net's `Tiltfile` defaults `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`
  to LeafLab's local entry (`leaflab-ui-local`), not to empty. That does not
  make a local run evidence.
- FCM's `Tiltfile` does not supply the identity-link web app's required
  options, so `web` exits if started as-is.

Tilt is fine for building and the fakes-backed unit tests
(`bazel test //friendly_computing_machine/tests:test_web
//friendly_computing_machine/tests:test_identity
//friendly_computing_machine/tests:test_bot`). It is not evidence.

## The run at a glance

```
Slack (linked participant)  FCM bot              whagent-net api        Temporal
   | @mention (new top-level)  |                       |                    |
   |-------------------------->| StartSession(on_behalf_of=linked human)    |
   |                           |---------------------->| allowlist gate     |
   |                           |                       | row: subject_*=FCM service,
   |                           |                       |      on_behalf_of_*=human
   |                           |<----------------------|                    |
   |                           | SendTurn (first message; gate checked again)
   |                           |---------------------->|                    |
   |<--------------------------| "Started a whagent-net session: <url>"    |
   |  reply in thread          |                       |                    |
   |                           |                       |                    |
```

After a removal, a new mention by a linked person starts the same workflow, but
the `StartSession` call is refused (`caller is not permitted to start a session
on behalf of another subject`). There is no Slack reply: the workflow's
`StartSession` activity retries with no limit, so the mention waits silently.
A plain Slack reply in an already-active thread shows "Thinking..." and keeps
retrying, because `SendTurn` checks the list on every call including the first
turn; the linked person can continue on whagent-net's web page instead.

## A. Roles

- **The operator is a person.** Only the operator reads or changes production,
  edits the list, or ends requests. An agent may prepare steps and wording; it
  sends, ends and fills in nothing.
- **The linked participant may be the operator.**
- **The operator stays** until the run is judged and, if it did not pass,
  until removal is confirmed.
- **Nothing removes the entry automatically.**

## B. Prepare with people

- **Confirm the requester understands the reach.** Make sure the requester has
  heard the wider reach in
  [the agreed statement](#the-permission-what-it-is-when-it-is-standing-and-how-to-remove-it),
  and that a run which does not pass removes an entry that was already on,
  which stops existing Slack use. They approved on a narrower description. If
  they object, do not start.
- **Pick a low-traffic channel.** Tell people there about the run, the possible
  short whagent-net interruptions, and a possible deliberate refusal, and ask
  them to stay out of the run's thread.
- **Get the participant's agreement beforehand:** the operator reads the
  session record and may end requests made for the run; if the permission is
  removed, a further mention is refused on purpose and they must not reply in
  the run's thread; nothing private goes in the message.
- **Freeze other changes for the hour.** No whagent-net release or list edit by
  others happens during the hour, or the operator is told. The permission
  change must not also release a different whagent-net version.

## C. Checks that must all pass before starting

Every one of these is **operator to confirm**:

1. **Which entries are in the RUNNING service's list?** Read it from the
   running deployment and record the answer privately before any change. Is
   FCM's entry already there?

   ```bash
   kubectl exec deploy/<whagent-net-api-deployment> -n <namespace> -- \
     printenv WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS
   ```

   LeafLab's entry is expected in production (operator to confirm). Do not
   assume the list is empty.
2. **Where is the setting kept** so that later releases keep it, and will
   automatic deployment undo a change made elsewhere? The repository's charts
   take it from deployment configuration; operator to confirm where production
   values are kept and whether a change made directly on the cluster survives
   a release.
3. **Are requests from linked people waiting?** Check
   [D. Waiting requests](#d-waiting-requests).
4. **Are the running FCM and whagent-net versions recent enough** to match this
   runbook, with `GRPC_AUTH_MODE=oidc` and the same Keycloak realm on both
   sides?
5. **Is the participant linked, the channel connected to an agent, and does
   FCM's service account hold that agent's role if it needs one?** (P6–P8)
6. **What is the id of FCM's service-account user in Keycloak?** A person looks
   it up before the run; it is the expected `subject_sub`.
7. **Can the operator read whagent-net's session record?** If the agent's
   sessions are private, the web page shows them only to the linked person, and
   whagent-net refuses other readers with `session not found`. The operator's
   database access (P10) still reads the row.
8. **Does the operator have production Temporal access?** (P11)
9. **Are the removal route, a fallback that keeps the other entries, and
   roughly how long a restart takes known?** See [I](#i-if-it-failed-or-could-not-be-judged)
   and [J](#j-later-removing-the-permission-or-turning-it-on-again). Measure a
   restart's rough duration from history or a staged test, not during the run.

**If FCM's entry is already on and a check fails, the run has not started:
leave the entry as found and tell the requester.**

## D. Waiting requests

Check these **when FCM's entry is off**, immediately before **every** turn-on,
including a repeat run or a later one, because each could start a session as
that person. In production Temporal:

- **They are open `SlackThreadAgentWorkflow` runs with a retrying step.** No
  pending step means an idle thread. A workflow with no `fcm.slackthreadsession`
  row and a retrying `start_whagent_session_activity` is a waiting mention; an
  active thread-session row with a retrying `send_whagent_turn_activity` is a
  waiting reply.
- **What they show.** A waiting mention shows `caller is not permitted to start
  a session on behalf of another subject`. A waiting reply shows `control is
  scoped to the session's on-behalf-of subject or to an allowlisted client that
  started it`, or `session not found` if the agent's sessions are private. A
  missing agent role gives a different text, and only once the permission is
  on.
- **Who is in a waiting request.** A mention's workflow input names its sender
  (`slack_user_id`). A waiting reply's does not: open the Slack thread. It can
  combine several people's messages, and each must agree.
- **Ask before ending one.** Tell the person which message it is, that ending
  it means no answer, that leaving it could run it as them later, and that
  after an ended thread reply they need a new thread (FCM still has the old one
  marked active and ignores later mentions there). End it by terminating the
  open workflow run in Temporal.
- **Without agreement the run does not start.** After a wait stated up front,
  the operator may take the delay to the requester; silence is not agreement.
- A request arriving between this check and the permission going live is
  accepted, as are other linked people's requests while the entry is on.

## E. If FCM's entry is already on

Tell the requester, skip [D](#d-waiting-requests) and turning on, and continue at
[G](#g-prove-and-judge). The hour starts at the run's mention. The same result
rule applies: it stays on only if the run passes.

## F. Turn on

Do this only when FCM's entry is off.

- **Edit the current list**, adding only FCM's entry. Never paste a saved copy
  or undo a whole release, which could drop someone else's change. LeafLab's
  entry and any others stay as they are.
- **The list is read only at startup**, so each change restarts whagent-net's
  single `api` instance (replicas = 1). Warn people of a short interruption for
  LeafLab setup help and every session user. The number of interruptions:
  - none: the entry was already on and the run passes;
  - one: the entry was off and the run passes, or the entry was already on and
    is removed;
  - two: the entry was on after your turn-on and is then removed.
- **Read the running list** after the restart. FCM's entry must be present, and
  every other entry listed before must still be there, LeafLab's included,
  allowing for other people's intentional changes. A missing one is restored
  first.
- **The hour starts when the RUNNING service lists FCM's entry.** Record that
  moment privately.

## G. Prove and judge

- **Set the judging cutoff BEFORE starting**, well inside the hour: the result
  **and** any removal, restart included, must be finished within one hour.
  Suggest 40 minutes, earlier if restarts are slow. Removal that begins when
  the hour ends is already an overrun.
- **The participant sends a NEW top-level mention** in the low-traffic channel
  and gets the agent's reply. (A mention in a normally closed thread starts a
  session and then sticks for an unrelated reason; a new top-level message
  gives a fresh thread.)
- **Read the session record** in whagent-net's database. Take `<session_id>`
  from the session link FCM posts:

  ```sql
  SELECT session_id, subject_iss, subject_sub, subject_kind,
         on_behalf_of_iss, on_behalf_of_sub, on_behalf_of_kind, agent_id, status
  FROM sessions
  WHERE session_id = :'SESSION_ID';
  ```

  Compare it with the linked identity and the identity the operator looked up:

  | Column | PASS expects | Why |
  |---|---|---|
  | `on_behalf_of_iss` | the realm issuer of the human linked to that Slack account | the linked user's realm |
  | `on_behalf_of_sub` | `fcm.slackkeycloakidentity.keycloak_sub` | the linked human |
  | `on_behalf_of_kind` | `human` | asserted subject kind |
  | `subject_iss` | the shared realm issuer | the authenticated caller |
  | `subject_sub` | the Keycloak **service-account user** id of FCM's client (looked up in C6) | FCM's service identity — **not** `WHAGENT_CLIENT_ID`, and not the human |
  | `subject_kind` | `service` | the Slack user never holds a credential |

  **Session status must not decide the result.** `awaiting_input` is usual
  after a reply; `running`, `done`, `stopped`, `capped` or `expired` are also
  possible. Judge only the identity columns.

  `subject_*` and `on_behalf_of_*` are separate NOT NULL column sets. A run
  where `on_behalf_of_sub` equals `subject_sub` is a **non-delegated** session
  and proves nothing: the assertion is that the two differ, and that the
  `on_behalf_of_*` half matches the row linked to the Slack account.

  The whagent-net `ui` renders both identities (the detail page's "Started by"
  line shows `{sess.OnBehalfOf.Sub}` and `{sess.OnBehalfOf.Kind}`, and adds
  `(on behalf of by {sess.Subject.Sub})` exactly when the two differ) as a
  human cross-check, but the `sessions` row is the authoritative record. Keep
  the observed values privately in the operator notes, never in the published
  form.

- **PASS:** every column matches the PASS column above.
- **FAIL:** any mismatch.
- **COULD NOT BE JUDGED:** no reply, or a value missing, at the judging
  cutoff. This does not pass.

An optional follow-up turn may be tried here (a plain reply in the same thread;
`SendTurn` checks the permission again, and the session is still under the
allowlisted FCM identity at this point), but it does not decide the result. If a
first mention fails to start, or starts badly, end that request first: a second
mention leads to two sessions. To end the first, terminate its open
`SlackThreadAgentWorkflow` run in Temporal and check no `sessions` row was
created for it.

## H. If it passed

- Leave FCM's entry on.
- Confirm it is saved where later releases keep it (C2); otherwise the next
  release could silently remove it.
- Repeat the other-entries check: FCM's entry present and every other entry
  listed before still there, LeafLab's included, allowing for other people's
  intentional changes.
- Skip [I](#i-if-it-failed-or-could-not-be-judged).
- Tell the requester it is now standing.
- Fill in the publisher's copy of `K. Evidence form` only from
  results a person reports; a person approves the record before it is
  published.

## I. If it failed or could not be judged

- **Remove FCM's entry within the hour**, even if it was already on, and tell
  the requester — including that existing Slack use stops until a run passes.
- **If anything looks odd, remove first** and repeat another day.
- **Edit the current list**, removing only FCM's entry, and make sure a later
  release will not put it back. Never empty the list. Repeat the other-entries
  check: every other entry listed before, LeafLab's included, still there,
  allowing for other people's intentional changes. Restore a missing one first.
- **If the hour passes:** keep trying until FCM's entry is off, tell the
  requester, and record the overrun in the form.
- **Confirm the entry is gone from the running list.** The participant sends
  another NEW top-level mention; Slack stays silent (a refused mention waits
  silently; there is no reply). Confirm whagent-net's own refusal in its logs:
  `caller is not permitted to start a session on behalf of another subject`.
  Slack silence or FCM's own error line is not enough, because the FCM line
  also appears when the agent role is missing.
- **Then end that request** (terminate its open `SlackThreadAgentWorkflow` run
  in Temporal) and everything else the run's participants left waiting. Another
  person's is ended only if they agree; otherwise it stays, the requester is
  told, and it could run at the next turn-on.
- **Do not reply in the run's thread**; with nothing waiting it closes after 30
  idle minutes. Tell anyone whose conversation ran during the hour that Slack
  replies have stopped and the web page still works.
- **The milestone stays open.** Fix the cause as separate work, then repeat
  the whole run from [C](#c-checks-that-must-all-pass-before-starting).

## J. Later: removing the permission, or turning it on again

A section usable on its own after a pass.

### Removing the permission

1. Tell affected users first what will stop working: @mention conversations
   and their follow-up turns, and Shitposter summons and riffs fail for linked
   users; scheduled posts and music research keep working. A plain Slack reply
   in an already-active thread shows "Thinking..." and keeps retrying. The web
   page still works for the linked person for sessions they own.
2. Edit the current list where later releases keep it, removing only FCM's
   entry. Leave LeafLab's and every other entry untouched; make sure a later
   release will not put it back.
3. Restart whagent-net `api`: the list is read at startup. Warn users of a
   short interruption.
4. Read the running list: FCM's entry gone, and every other entry listed before
   still there, LeafLab's included, allowing for other people's intentional
   changes. Restore a missing one first.
5. The refusal check: a linked participant sends a NEW top-level mention;
   Slack stays silent, and whagent-net logs `caller is not permitted to start a
   session on behalf of another subject`. End that request (terminate the open
   `SlackThreadAgentWorkflow` run), then end any other waiting requests the
   same way, asking their people first as in [D](#d-waiting-requests).
6. Tell affected people what stopped and that the web page still works.

### Turning it on again

1. Settle waiting requests first, exactly as in [D](#d-waiting-requests).
2. Then [F](#f-turn-on) (turn on), [G](#g-prove-and-judge) (prove and judge),
   and [H](#h-if-it-passed) or [I](#i-if-it-failed-or-could-not-be-judged)
   according to the result.

## K. Evidence form

This form records the supervised production run of 2027-01-02 (passed). A
person approved the record before publishing. Allowed fields only; checks that
did not apply are marked `not applicable`.

| Field | Value |
|---|---|
| Run date (UTC) | 2027-01-02 |
| Result (passed / failed / could not be judged) | passed |
| How the permission was found (on / off) | on |
| How it was left (on / off) | on |
| After a pass: saved where releases keep it (yes / no / not applicable) | not checked |
| Other entries still listed after each change (yes / no / not applicable) | not applicable |
| whagent-net's refusal confirmed after removal (yes / no / not applicable) | not applicable |
| Participants' waiting requests ended (yes / no / not applicable) | not applicable |
| Overrun (yes / no) | |

| Comparison | Matched? (yes / no / not seen / not applicable) |
|---|---|
| Ran-as issuer | yes |
| Ran-as subject | yes |
| Ran-as kind | yes |
| Started-by issuer | yes |
| Started-by subject | yes |
| Started-by kind | yes |

Where "ran-as" is `on_behalf_of_*` (the linked human) and "started-by" is
`subject_*` (FCM's service identity).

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

- **A local Tilt run.** It has no real Slack workspace and no real realm. It
  runs whagent-net `api` with `GRPC_AUTH_MODE=none` and defaults the list to
  LeafLab's local entry (`leaflab-ui-local`), so local sign-in checks are off
  and nothing reaches the gate.
- **A mocked or SQLite-backed test.** The suite under
  `friendly_computing_machine/tests/` covers these paths with fakes; it proves
  the code is shaped correctly, not that production works.
- **Anything inferred rather than observed.** If the operator did not read the
  row, the result was not observed.

A fabricated entry is worse than a blank one: the next operator will trust it.

## What is deliberately not covered

- **Relinking or unlinking accounts.** The run needs an already-linked person
  and no new link; how a person is linked or relinked is separate work and does
  not hold up this run. There is no `/link` command or unlink path in M1.
- **Keycloak realm provisioning.** The realm, its users and FCM's client are
  set up through normal release and human steps, not from this repository.
- **Making a refused mention tell the person in Slack.** That needs code; a
  refused mention waits silently and retries, as described above.

## Cross-check record

Every variable, endpoint and code claim cited above, checked against the code
on this branch (not against an earlier revision of the docs):

| Cited | Verified against | Result |
|---|---|---|
| `FCM_WEB_PUBLIC_URL` | `web/config.py`, `bot/handlers/whagent.py`, `ENV.md` | matches; read by both `web run` and `bot run-slack-socket-app` |
| `FCM_OIDC_ISSUER_URL` | `web/config.py`, `ENV.md` | matches; Authlib fetches `<issuer>/.well-known/openid-configuration` |
| `WHAGENT_CLIENT_ID` / `WHAGENT_CLIENT_SECRET` | `libs/python/cli/types.py` `envvar=` bindings, `whagent/client.py` as consumer, `ENV.md` | match; FCM's service account. The client id is used only for the permission check, not as `subject_sub` |
| `WHAGENT_KEYCLOAK_TOKEN_URL` | `libs/python/cli/types.py` `envvar=`, `whagent/client.py` `_fetch_token`, `ENV.md` | matches; `client_credentials` grant |
| `WHAGENT_API_URL` | `libs/python/cli/types.py` `envvar=`, `whagent/client.py` `grpc.insecure_channel` | matches; gRPC `host:port` |
| `WHAGENT_UI_PUBLIC_URL` | `libs/python/cli/types.py` `envvar=`, `temporal/whagent/workflow.py` as consumer | matches; FCM posts `<url>/sessions/<id>` |
| `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` | `whagent_net/api/main.go` (read once at startup), `api/handlers/start.go` + `session.go`, `whagent_net/ENV.md` | matches; empty = fail closed, `PermissionDenied` `caller is not permitted to start a session on behalf of another subject`; production is expected to also list LeafLab's entry |
| `GRPC_AUTH_MODE` | `whagent_net/api/main.go`, `whagent_net/ENV.md` | matches; `none` (dev claims, never verifies a token) vs `oidc` |
| `WHAGENT_OIDC_ISSUER` | `whagent_net/ENV.md` | matches; read by `api`, `ui`, `mcp`; must equal `FCM_OIDC_ISSUER_URL` |
| `WHAGENT_JWKS_ADDR` (`:8090`), `WHAGENT_SIGNING_KEY`, `WHAGENT_SIGNING_KEY_ID` | `whagent_net/ENV.md` | match; `api` serving the JWKS and signing persona claims |
| Tilt defaults `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` to LeafLab's local entry (`leaflab-ui-local`) and runs `api` with `GRPC_AUTH_MODE=none` | `whagent_net/Tiltfile:215-240`, `whagent_net/ENV.md` | confirmed; Tilt proves nothing for this run |
| Deployment names carry an environment suffix | `tools/helm/templates/deployment.yaml.tmpl` (`<domain>-<app>-<environment>` from `tools/helm/composer.go`), `whagent_net/api/BUILD.bazel` `replicas = 1` | matches; placeholder used, operator to confirm the live name; `api` is a single replica |
| `subject_sub` is the token's `sub` claim; `subject_kind` from service-account classification; client id comes from claims | `api/handlers/session.go` `callerIdentity`, `callerSubject`, `grpcauth.Claims` (`Subject`, `ClientID`, `IsServiceAccount`) | matches; the client id is never persisted on the row and is read fresh on each call |
| StartSession gate order and refusal/role text | `api/handlers/start.go` | matches; allowlist check before the role check; a missing role gives `caller lacks required role …` only once the allowlist passes |
| `SendTurn` checks control on every call, including the first turn | `api/handlers/send.go` `authorizeTurn`, `canControl`; `client.py` `start_session` (`first_turn` is a second `SendTurn` call) | matches; `control is scoped to the session's on-behalf-of subject or to an allowlisted client that started it`; an unreadable private session is `session not found`. `canControl` grants the on-behalf-of subject itself, so the linked human can still use the web page after removal |
| Refused mention waits silently | `temporal/whagent/workflow.py` (`start_whagent_session_activity` has no retry policy, so Temporal retries with no limit), `activity.py` ERROR log text | matches; the exception reply branch is unreachable without a retry limit; a second mention starts a second workflow/session |
| A failed follow-up in Slack shows "_Thinking..._" and keeps retrying | `temporal/whagent/workflow.py` `send_whagent_turn_activity` (no retry policy), placeholder `THINKING_TEXT` | matches; a plain reply is relayed via `queue_message` and the workflow retries the denied `SendTurn` |
| Thread closes after 30 idle minutes; old thread marked active ignores later mentions | `temporal/whagent/workflow.py` `IDLE_TIMEOUT = 30 min`; `bot/handlers/whagent.py` `relay_thread_reply`, `handle_whagent_app_mention` | matches; an active `slackthreadsession` row returns early on a later mention, and the status only becomes CLOSED on the idle path |
| Turn input can combine several people's messages and does not name the sender | `temporal/whagent/workflow.py` `TurnQueue.drain` (`"\n".join`), `bot/handlers/whagent.py` `relay_thread_reply` | matches; any non-bot user's threaded message in an active thread is relayed |
| Sessions columns `subject_*`, `on_behalf_of_*`, statuses | `whagent_net/migrate/schema/migrations/001_initial_schema.up.sql`, `whagent_net/session/sessions.go` | match; `running`, `awaiting_input`, `done`, `stopped`, `capped`, `failed`, `expired` |
| Private sessions are readable only by the on-behalf-of subject (or allowlisted starter) | `whagent_net/session/sessions.go` `SessionVisibility.Allows`, `api/handlers/session.go` `canRead` | matches; others get `session not found` |
| UI renders `on_behalf_of` sub/kind, and `(on behalf of by <subject.sub>)` under the delegated condition | `whagent_net/ui/components/session.templ`, `session_list.templ` | matches; gated on `OnBehalfOf.Sub != Subject.Sub \|\| OnBehalfOf.Iss != Subject.Iss` |
| Tables `fcm.slackkeycloakidentity`, `fcm.slackthreadsession`, `fcm.slackchannelagentlink` | migration `c1d4e8a7b2f9`, migration `88e9ad9c1a2b`, `docs/whagent_integration.md` | match |
| `POSTGRES_URL` / `PG_DATABASE_URL` | `ENV.md` (FCM) / `whagent_net/ENV.md` | match; FCM tables in schema `fcm`, whagent-net `sessions` unqualified |
| `GET /health` | `web/app.py` | matches |

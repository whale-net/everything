# Shitposter — operator guide

The Shitposter is a fixed-persona bot that posts in channels an admin has opted in. It is
already deployed; this doc is the runbook of record for operating, silencing, rolling back,
and re-deploying it. Persona memory grown after launch (brain jobs, lore, suggestions) is
documented separately in [shitposter_brain.md](shitposter_brain.md) and
[shitposter_brain_jobs.md](shitposter_brain_jobs.md).

## What it does

Three triggers, one generation pipeline (`ShitpostWorkflow`: gate → generate → guardrails →
re-gate → post → record):

| Trigger | How | Principal recorded (`shitposterpost.trigger` / `principal_kind`) |
|---|---|---|
| `scheduled` | Per-channel Temporal schedule workflow, one uniform-random gap of 4–12h between posts | FCM service subject (`service`); no `on_behalf_of` is sent, so `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` is not consulted and scheduled posts keep working without FCM's allowlist entry |
| `summon` | `/shitpost [topic]` from a linked member | The summoning member (`human`), run `on_behalf_of` their linked Keycloak identity; needs FCM's allowlist entry and is tried once |
| `riff` | Thread reply under a bot post | Thread owner, on their own behalf (see below); needs FCM's allowlist entry |

Summon and riff starts need FCM's `WHAGENT_CLIENT_ID` in the current
`WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` list on whagent-net `api`. In production that
entry is standing only after the supervised production run in
[oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) passes; until then, and
after a run that fails or cannot be judged, it is not standing. Being listed lets FCM's
service account start and continue sessions as any named person — whagent-net checks
only that the caller is listed and that an issuer, id and kind are present, not the
Slack link — so whoever holds FCM's service-account credentials could name any person,
linked or not. Without the entry, summons fail and riffs do not start while scheduled
posts keep working as FCM itself. Remove only FCM's entry from the current list and
follow the runbook's later-removal section; the list is read at startup, so each change
restarts whagent-net's API.

Generation runs on whagent-net agent `FCM_SHITPOSTER_AGENT_ID` (default `shitposter-writer`,
tools: none). The agent definition holds only the generic writer base prompt; the persona
text from FCM's persona record is sent as the session's first turn. Guardrails run before
anything posts: no @mentions, no member names, and the content filter (plus
`FCM_SHITPOSTER_DENYLIST` terms) reject the draft.

Thread riffs: the thread owner riffs with the bot on their own behalf. For a scheduled post
the owner is unset until the first linked replier claims the thread (the database decides
the race); later repliers who are not the owner get an ephemeral pointer (or an identity-link
prompt if unlinked), and never a post of their own in that thread.

## The gate: kill switch + channel opt-in

Every capture, posting, summon, and riff path checks one gate
(`shitposter_gate` in `db/dal/shitposter_dal.py`): the workspace kill switch must be enabled
**and** the channel must be currently opted in. Both are single uncached database reads — a
silence or opt-out takes effect on the very next attempt. The gate deliberately does **not**
go through `SlackBotConfig`, which is cached for up to a minute.

Two SCD2 tables back it (schema `fcm`, current row is the one with `valid_to IS NULL`):

- `shitposterkillswitch` — one `workspace`-scoped row, `enabled`, `set_by`, optional `reason`.
  No row at all means enabled.
- `shitposterchanneloptin` — one current row per channel, `opted_in`, `set_by_slack_user_id`.

## Commands

- `/shitpost [topic]` — summon a post (optional topic). Anyone in an opted-in channel may
  summon; unlinked users get the identity-link prompt instead of a post, and a silenced or
  opted-out channel just answers "Shitposter is not available here."
- `/shitpost admin optin|optout` — admins only. Opts this channel in or out and posts a
  visible notice in the channel stating the new state. Opt-out also stops capture and parks
  the channel's schedule workflow.
- `/shitpost admin silence [reason]` / `/shitpost admin resume` — admins only. Flips the
  workspace kill switch everywhere. Silence takes effect on the next gate check; resume
  restarts pending schedule gaps from that moment — there is no catch-up burst, by design.
- `/shitpost admin status` — admins only. Reports workspace and this channel's state.

Admins are the Slack user ids in `FCM_ADMIN_SLACK_USER_IDS` (comma-separated, read at
startup by the `bot` app — see [ENV.md](../ENV.md)). Empty or unset means no admins, so every
admin command is refused; that is the safe failure mode, not a silent allow-all.

`/shitpost admin history|runs|lore|ideas|weights|retire|snapshot` (persona-memory operator
surface) and `/shitpost suggest …` are documented in
[shitposter_brain.md](shitposter_brain.md).

## Capture

While a channel is opted in, its messages and reactions are captured live by the bot's event
handlers (`reaction_added` / `reaction_removed` included, with removal time recorded). The
daily taskpool backfill (`MusicPollArchiveMessages`, a pre-existing task identity kept for
that reason) also archives opted-in channels and reconciles their reactions idempotently, so
a bot outage loses at most a day of capture, not the record. Nothing is captured in a
channel that is opted out, and capture stops at opt-out.

## Scheduled posts

Each opted-in channel gets a durable per-channel schedule workflow with a uniform-random
4–12h gap (`FCM_SHITPOSTER_GAP_MIN_SECONDS` / `FCM_SHITPOSTER_GAP_MAX_SECONDS` override both
bounds, together, for test/local). The workflow is restart-safe and re-reads the gate at
every slot, so a worker restart neither skips nor doubles a post. Opt-out parks the run
rather than ending it; opt-in/opt-out/resume from Slack signal the workflow to start, stop,
or restart its pending gap. While silenced, the workflow re-polls the gate every 15 minutes,
so even an out-of-band resume lands without a restart — and never as a burst.

## Out-of-band kill path (no Slack, no admin set needed)

The gate reads current database state, so a direct SCD2 close-and-open on
`fcm.shitposterkillswitch` silences the Shitposter everywhere on the next gate check, and
the write still lands in the switch history with its `set_by`:

```sql
BEGIN;
UPDATE fcm.shitposterkillswitch
   SET valid_to = NOW()
 WHERE scope = 'workspace' AND valid_to IS NULL;

INSERT INTO fcm.shitposterkillswitch (scope, enabled, set_by, reason)
VALUES ('workspace', false, 'operator:db', 'manual silence via out-of-band kill path');
COMMIT;
```

Resume the same way with `enabled = true` (the partial unique index
`uq_shitposterkillswitch_current` guarantees at most one current row per scope). A DB-only
resume does not signal schedule workflows — they notice within their 15-minute silence
poll and start a fresh gap; there is no catch-up either way. Prefer
`/shitpost admin resume` when Slack is available, since it also restarts the pending gap
immediately. Never use the Temporal UI to force a post while silenced: the generation
workflow re-checks the gate before posting and will skip.

## Slack app manifest delta

There is no manifest file in this repo; the Slack app is configured in Slack's app config.
M6 needed, and a fresh install still needs:

- Slash command: `/shitpost` (the bot registers the handler; usage is free-form text).
- Event subscriptions: `reaction_added` and `reaction_removed` (message capture rides the
  existing message events).
- Bot scopes: `reactions:read` (in addition to the existing message/channel scopes).

After adding any of these, reinstall the app in the workspace so the new scopes and events
take effect.

## Data (schema `fcm`)

| Table | Purpose |
|---|---|
| `shitposterkillswitch` | Workspace kill switch (SCD2; `scope = 'workspace'`) |
| `shitposterchanneloptin` | Per-channel opt-in (SCD2) |
| `shitposterpersona` / `shitposterpersonarevision` | The seeded fixed persona and its revisions |
| `shitposterpost` | Every post attempt's record: trigger, principal kind, persona revision, thread owner |
| `slackreaction` | Captured reactions in opted-in channels, with removal time |

## Rollback

M6's migrations are additive — new tables only (`shitposterchanneloptin`,
`shitposterkillswitch`, `shitposterpersona`, `shitposterpersonarevision`,
`shitposterpost` in migrations `d4a9c1e7b3f2` / `d4a9b2c7e1f3`, plus `slackreaction` in
`e5b8d3f1a6c4`; downgrades drop those tables). A Helm rollback to a pre-M6 release therefore leaves an unused schema behind and
nothing in the older release reads it: it is safe and needs no data recovery. Rolling
*forward* again just reuses the tables. Note this is M6-only reasoning — the M1
`manmanstatusupdate` drop in [deploy_recovery.md](deploy_recovery.md) is a separate,
one-way door.

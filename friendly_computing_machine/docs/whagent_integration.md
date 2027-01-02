# `@mention` — whagent-net AI sessions

Talk to a whagent-net AI agent by `@mention`ing the bot in a linked channel.

## Usage

- Link a channel to a whagent-net agent definition first (see "Channel setup" below) — one agent per channel today.
- `@mention` the bot anywhere in a linked channel: `@fcm <your message>`. The bot starts a new whagent-net session and replies in a thread under your message.
- The first reply is a standalone link to the session's whagent-net web page; it stays put for the life of the thread. Each turn then gets its own "Thinking…" placeholder message, edited in place once the turn resolves. The agent's reply is sent as a Slack `markdown` block so its standard Markdown (headings, lists, `**bold**`, code fences) renders; replies over Slack's 12,000-character markdown block limit fall back to plain text.
- Send more messages in that same thread to continue the session (with or without `@mention`ing the bot). A message sent while the bot is still working on a turn is queued and combined with any other queued messages into the next turn — it does not start a second, overlapping turn.
- By default only the person who started the thread is heard in it (starter-only): anyone else's reply or `@mention` in that thread is not passed to the agent and gets a message only they can see, saying the agent is acting for someone else and to mention the bot outside the thread to start their own. In a thread whose starter was not recorded (including threads started before starter-only), nobody's message is passed on and they get the "no longer follows this thread" notice instead. Where the channel's agent link has `starter_only` switched off, everyone's replies are passed on. Messages in music round-up threads never reach an agent.
- If the channel isn't linked to an agent, mentioning the bot replies with a short "no agent configured for this channel" message and nothing else happens.

## How it works

One Temporal workflow (`SlackThreadAgentWorkflow`, `temporal/whagent/workflow.py`) per Slack thread, started on `app_mention` (`bot/handlers/whagent.py`) and identified by `fcm-<app_env>-whagent-thread-<channel>-<thread_ts>`:

1. Calls whagent-net's `StartSession` (service-account auth) with the mention text as the first turn, posts a standalone session-link message, then a placeholder message whose `ts` is captured.
2. Polls `GetSession` until the turn's state leaves `RUNNING`, then confirms with `ReadTranscript` that a genuinely new assistant reply has landed past a per-turn seq watermark before treating the turn as resolved — a `GetSession` read can still report the *previous* turn's terminal state for a moment right after `SendTurn` returns, so the state flag alone isn't proof this turn is done. Edits the placeholder message (`chat.update`) with the response once resolved. A failed turn gets a distinct failure message instead. A capped turn (hit its agent definition's turn/cost cap) still shows its real reply when the capping turn produced one — only appended with a cap notice, since the turn that trips a cap still runs to completion and commits its own transcript event first (`whagent_net/worker/caps.go`); a cap that trips mid-tool-loop, before any final reply is committed, falls back to the notice alone.
3. Thread replies reach the workflow via `relay_thread_reply` (`bot/handlers/whagent.py`), called from the single `message` listener in `bot/handlers/events.py` — Bolt runs only the first matching listener per event, so a second `@app.event("message")` would never fire. `decide_thread_message` applies the starter-only rules before any signal is sent; a kept-back reply still continues through `handle_message` and is stored as usual. A reply that is passed on while a turn is in flight is buffered (a `queue_message` signal) rather than triggering a new turn immediately; once the current turn resolves, everything queued is joined into one combined `SendTurn` call, posted as a new placeholder message, and the loop repeats.
4. An idle thread (no reply and no in-flight turn) times out after 30 minutes and the workflow ends, marking `SlackThreadSession.status = CLOSED`.

Auth is two layers (see [`whagent_net/docs/INTEGRATING.md`](../../whagent_net/docs/INTEGRATING.md)):

- **fcm calls whagent-net as its own service account** (client-credentials grant, `WHAGENT_CLIENT_ID`/`WHAGENT_CLIENT_SECRET` against `WHAGENT_KEYCLOAK_TOKEN_URL`). An agent's `required_role` is checked on this service account, so it doubles as the allowlist of agents fcm may launch.
- **Every session runs `on_behalf_of` the mentioning user's linked Keycloak identity**, so domain MCP servers authorize tool calls as that user. A mention from an unlinked user gets a one-time "Link my account" prompt and no session; a mention with no Slack user never starts one — fcm never runs an agent as itself.
- **Delegation needs FCM's `WHAGENT_CLIENT_ID` in whagent-net `api`'s `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS`.** In production that entry is standing only after the supervised production run in [oidc_link_e2e_verification.md](oidc_link_e2e_verification.md) passes; until then, and after a run that fails or cannot be judged, it is not standing. Being listed lets FCM's service account start and continue sessions as any named person — whagent-net checks only that the caller is listed and that an issuer, id and kind are present; FCM alone checks the Slack link. FCM's account still needs the agent's `required_role`, and each tool server applies the named person's own rights. Without the entry, a mention or thread reply gets no error in Slack: it waits, retries silently, and could run if the entry is added later. Remove only FCM's entry from the current list (never empty or overwrite it; LeafLab's setup help has its own) and follow the runbook's later-removal section; the list is read at startup, so each change restarts whagent-net's API.

## Not `@mention` sessions: `/shitpost`

Shitposter's summon and riff paths also start whagent-net sessions, but they are not
`@mention` sessions and do not go through `slackchannelagentlink`: a `/shitpost` summon runs
on behalf of the summoning member's linked identity, a thread riff runs on behalf of the
thread owner, and a scheduled shitpost runs as the FCM service subject with no `on_behalf_of`
at all (so `WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS` is not consulted for scheduled posts,
which keep working without it). Summons and riffs need FCM's allowlist entry; summons are
tried once.
An `@mention` summons Shitposter only in a channel with no agent link, since mentions route
through `slackchannelagentlink`. See [shitposter.md](shitposter.md).

## Channel setup

There's no admin command yet — link a channel by hand-inserting a row:

```sql
INSERT INTO fcm.slackchannelagentlink (slack_channel_id, whagent_agent_id, enabled)
VALUES (<slackchannel.id for the target channel>, '<whagent-net agent_id>', true);
```

`slack_channel_id` is the `slackchannel` table's own row id (not Slack's string channel id) — look it up by Slack channel id first. The linked `whagent_agent_id` must already exist as an `agent_definition` row in whagent-net (see `whagent_net/README.md` "Agent definition config"). If it has a `required_role`, grant that realm role to fcm's client **service account** (Keycloak → Clients → fcm's client → Service accounts roles) — whagent-net checks it on the caller, not the mentioning user, and fcm holds no agent roles by default.

## Data (schema `fcm`)

| Table | Purpose |
|---|---|
| `slackchannelagentlink` | Which whagent-net `agent_id` a channel uses. Hand-inserted for now; `enabled` lets a link be disabled without deleting it. |
| `slackthreadsession` | Maps an active Slack thread (`slack_channel_id`, `thread_ts`) to its whagent-net `whagent_session_id` and status (`ACTIVE`/`CLOSED`), so a reply in a tracked thread is recognized as a continuation rather than a new mention. |

## Roadmap notes

- v1 is mention-only (no slash command trigger) and single-agent-per-channel.
- Only the starter's replies in an active thread become turns of that thread's session by default, which runs on behalf of the user who started it; other people's replies are kept back with an ephemeral notice unless the channel's agent link has `starter_only` switched off.
- Channel↔agent linking is hand-inserted SQL; an admin command/UI is a planned follow-up.

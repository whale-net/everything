# M14 release notes

## Part 1: starter-only Slack threads and ordered queue message edits

### Slack threads

A channel linked to an agent is starter-only by default. In an agent thread only the person who
started the thread is heard; anyone else who replies or mentions the bot in that thread gets a
notice only they can see and their message is not passed to the agent. Agents answer in the open
thread, so what the agent says about the starter is visible to everyone in the channel.

Channels linked to an agent with no tools also change behaviour until someone switches
starter-only off for that channel. Find linked channels:

```sql
SELECT l.id, c.slack_id AS slack_channel, c.name, l.whagent_agent_id, l.enabled, l.starter_only
FROM fcm.slackchannelagentlink l
JOIN fcm.slackchannel c ON c.id = l.slack_channel_id
WHERE l.enabled
ORDER BY l.id;
```

Switch starter-only off for one channel:

```sql
UPDATE fcm.slackchannelagentlink
SET starter_only = false
WHERE slack_channel_id = <slackchannel.id for the target channel>
  AND whagent_agent_id = '<whagent-net agent_id>';
```

Do not switch it off for an agent that has tools: another person's message would act as the
starter. Changing the channel's agent or re-enabling its link switches starter-only back on; see
[whagent_integration.md](whagent_integration.md).

**Every agent thread started by a mention and still active at release goes silent for everyone,
the starter included.** Those threads have no recorded starter, so all messages in them are kept
back with a notice that the agent no longer follows this thread. Switching the channel's
starter-only off does not bring them back. People mention the bot outside the thread to start a
new one. Old threads close after 30 idle minutes. Release at a quiet time.

**Bot and worker must both be on the new release.** The worker records who started a thread; the
bot checks it. A thread started by an old worker has no recorded starter and will be silent.

### Queue messages

Queues closed before the release are not redrawn; a queue whose message was never posted is not
retried. Pressing a button on an older queue still updates its message.

### Known fault, not fixed here

Mentioning the bot again in an agent thread that has gone idle looks likely to get no answer,
because a thread can be registered only once. This was read in the code, not reproduced.

Ready-to-paste text for an issue:

```markdown
Title: Mentioning the bot again in an agent thread that has gone idle gets no answer

After an agent thread has gone idle (the 30-minute limit ends its relay workflow), mentioning the
bot again in that same thread looks likely to get no answer.

This was read in the code, not reproduced.

What looks likely to happen: the thread's `slackthreadsession` row stays in the table with status
`CLOSED`, and a new mention starts the per-thread workflow id for that thread again and tries to
register another `slackthreadsession` row for the same `(slack_channel_id, thread_ts)`, which is
unique. A thread can be registered only once, so the start or the insert fails and no reply is
posted.

Expected: the bot either continues in the same thread or replies saying the thread has ended and
to mention the bot outside the thread to start a new one.
```

## Part 2: the queue agent on whagent-net's web page

### What changes

- FCM gains a `queue-mcp` release app: a Go tool server (internal-api, port 8000, health at
  `/health`) that verifies whagent-net tokens and reads queue data only through FCM's queue
  API, for the verified person. It has no database or Slack access. FCM's `web` app serves
  that queue API under `/internal/queue/v1/` when `FCM_QUEUE_API_ENABLED=true`, behind the
  shared `FCM_QUEUE_API_TOKEN`; the public ingress keeps `/internal/` out.
- whagent-net registers a new agent definition, `fcm-queue-helper`, from `config/agents.yaml`
  when that `agent_id` has never existed. It requires the realm role
  `whagent-fcm-queue-helper`, has private sessions, explicit limits (`max_turns: 40`,
  `max_cost_usd: 0.5`, `max_tool_iterations: 6`), no web search, and only `list_queues` from
  FCM's tool server. A signed-in person starts it directly from whagent-net's web page; a
  signed-in person without the role cannot start it. Anyone in the realm can see it in the
  agent list.
- The yaml entry carries the local development `server_url`. The migrate job never updates an
  existing agent, so every other environment sets its own `server_url` (equal to its
  `FCM_MCP_AUDIENCE`, trailing slash included) with `GetAgent` and `UpdateAgent`, or the
  Agents page.
- The Slack app needs `channels:read` and `groups:read`; reinstall the app when scopes change,
  and invite the bot to private channels so it can check their members.

### Release order

1. Deploy FCM with the new `queue-mcp` app and the `web` queue API settings
   (`FCM_QUEUE_API_ENABLED=true`, the shared `FCM_QUEUE_API_TOKEN`, `FCM_MCP_LINK_HELP`), plus
   the `queue-mcp` settings (`FCM_MCP_AUDIENCE`, `FCM_MCP_WHAGENT_JWKS_URL`,
   `FCM_MCP_WHAGENT_ISSUER`, `FCM_MCP_LINK_HELP`, `FCM_QUEUE_API_URL`,
   `FCM_QUEUE_API_TOKEN`). See [queue_agent.md](queue_agent.md) steps 1-5 and
   [ENV.md](../ENV.md).
2. Deploy whagent-net so its migrate job registers `fcm-queue-helper` with the local
   development address. Straight afterwards, read it with `GetAgent` and send it back whole
   with `UpdateAgent` (or edit it on the Agents page) so this environment's `server_url`
   equals `FCM_MCP_AUDIENCE` character for character, trailing slash included. Later
   `agents.yaml` edits change nothing for an existing agent.
3. Keycloak: create the realm role `whagent-fcm-queue-helper` and grant it to friends,
   preferably through a group. Using the agent from Slack later also needs the role on FCM's
   service account; see the delegation-permission runbook
   ([oidc_link_e2e_verification.md](oidc_link_e2e_verification.md)). The web page does not
   need that permission.
4. Slack: add the `channels:read` and `groups:read` scopes, reinstall the app, and invite the
   bot to private channels where queues are posted.
5. Friends link their Slack account once from Slack before using the page. Set
   `FCM_MCP_LINK_HELP` to the way that works in this workspace, and run the proof checklist in
   [queue_agent.md](queue_agent.md) step 7.

### Rollback

No database step is needed for this part. Scaling `queue-mcp` to zero or removing the app
leaves Slack commands, buttons, threads, scheduled jobs and account linking working. Removing
`whagent-fcm-queue-helper` from a friend stops them starting new sessions once their browser
token refreshes; a session already running keeps its pinned definition and can still be
answered by its owner until it ends.
Retiring the agent (`retire_agent`) stops new sessions permanently — the `agent_id` cannot be
reused — while existing sessions keep running. If rolling back past part 1, part 1's warning
about unlinking channels linked to agents with tools applies.

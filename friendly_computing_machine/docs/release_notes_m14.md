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

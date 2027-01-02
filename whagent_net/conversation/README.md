# whagent_net/conversation

Host-facing client for one private whagent-net conversation per signed-in
user. A host wires its own conversation table (`Store`) and usage limits
(`Hook`); this package sends the turns.

## Contract

- **Session boundary.** No exported method takes a session id. The session
  comes only from the `Store` record for the signed-in user. The host's
  user-to-session mapping is the security boundary, because the host's service
  account can read every session it started.
- **Identity.** `User.Issuer` and `User.Subject` are sent as `on_behalf_of`.
  An empty issuer or subject starts, reads and sends nothing.
- **Private sessions.** `Session.private_sessions` is checked before every
  turn. A non-private session gets no text or context; its record is cleared,
  so it is not kept as the user's conversation and the next send starts a new
  private one.
- **Hook.** `Reserve` runs before any send. A refusal sends nothing. `Release`
  runs exactly once when an allowed send is not accepted as a turn.
- **Locks.** `Store.Lock` must span replicas, so concurrent first messages
  start exactly one session.

## Outcomes

`Send` returns a `Result` with one `Outcome`:

| Outcome            | Meaning                                                     |
|--------------------|-------------------------------------------------------------|
| `accepted`         | whagent-net accepted the turn; `Turn` is set.               |
| `hook_refused`     | The host's hook refused; `RetryAt` may be set.              |
| `refused`          | whagent-net refused the turn. `CauseSpendCap` marks a spend cap. |
| `unavailable`      | whagent-net could not be reached.                           |
| `misconfigured`    | No linked identity, session not private, or client not set up. |
| `invalid_input`    | Host context over `MaxHostContextBytes` or not UTF-8.       |

`Replaced` is set when an ended or missing session was replaced by a fresh
one. A refused or unaccepted send keeps the same session. A session capped
for spend is kept too: a fresh one would reset the cap. A hook error refuses
the send and releases nothing. An empty `HostContext` sends no context.

## Follow

`Follow` waits for the user's latest turn to end and returns its state. With
no turn in flight it returns at once and opens no stream. Otherwise it follows
the session through `StreamEvents` from the end of the transcript and closes
that stream when the turn ends. When the stream is unavailable it polls `Read`
once a second, so the reply still arrives. It takes no session id.

**Browser transport (decision).** The requirement fixes only that the reply
appears without user action, not the wire format. The panel therefore uses a
held HTML request (`hx-get` on load, bounded at 25 s, re-armed while pending)
rather than SSE. It needs no SSE extension in the host page. Closing the panel
aborts the pending request (`htmx:abort` on the Close button), and a browser
that leaves cancels it; either ends the request and its `StreamEvents` stream.
The abort hook is not exercised in a real browser here; the Go tests check the
rendered hook and the server-side close.

## Read

`Read` returns the user's messages, the latest accepted turn's state and
`Replaced`. It reads only the session the user's record names, through
`GetSession` and `ReadTranscript` (paged by `next_from_seq`). `host_context`
events are never messages.

- **Turn state.** `pending` from the moment a send is accepted, even before the
  transcript shows it. `complete` once a non-empty assistant message has the
  turn, or when there is no turn. `failed` when the turn was capped or errored
  with no reply, or the session ended with no reply.
- **Replaced.** Set from the record until the next accepted turn clears it.
- **Unavailable.** A store, session or transcript read that fails returns
  `ErrUnavailable` and no conversation, never an empty one.
- **Identity.** A missing issuer or subject returns `ErrNotLinked`. A record
  for another identity reads as no conversation; no session RPC is made.
- **Private sessions are not checked on read.** Requirement 2b2fce67 covers the
  send side only. A record is stored only for a session started private, so
  `Read` reads no other session. If a session is later seen as non-private, the
  send path still refuses and clears it (see Private sessions above).

## Logs

Every not-accepted send writes one operational record in the worker's
vocabulary (`whagent_net/events`, `record=send_not_accepted`). It carries the
cause label, the session id and state when one was read, and the user's
`user_iss` and `user_sub`. A not-accepted send never has a turn number. It
never carries message, host context, reply or error text. Levels: hook
refusal, spend cap and invalid input are INFO; whagent refusal is WARNING;
unavailable and misconfigured are ERROR.

## Test helpers

- `NewMemoryStore` is an in-process `Store`. Its locks do not span replicas.
- `NewFakeWhagent` is a stateful in-memory `SessionServiceClient`. Pass it to
  `NewClientWithRPC`. It starts sessions private unless
  `SetPrivateSessions(false)`; `SetSessionPrivate`, `EndSession`, `CapSession`
  and `CapOnNextSend` shape a session, and `FailRPC` makes an RPC fail. `Calls`,
  `Sessions`, `StartRequests` and `SentTurns` read back what was sent, and
  `OpenStreams` counts the open `StreamEvents` streams.
- `CommitTranscript` adds a committed event to a session's transcript, which
  `ReadTranscript` returns. `SendTurn` commits nothing, so a test decides when a
  turn shows up. `SetTranscriptPageSize` pages `ReadTranscript`.

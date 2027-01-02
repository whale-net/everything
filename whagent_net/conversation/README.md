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
  turn. A non-private session gets no text or context and is not kept as the
  user's conversation.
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

`Replaced` is set when an ended session was replaced. A refused or
unaccepted send keeps the same session.

## Logs

Every not-accepted send writes one operational record in the worker's
vocabulary (`whagent_net/events`, `record=send_not_accepted`). It carries the
cause label, session id and turn when assigned, the user identifier and the
resulting state. It never carries message, host context, reply or error text.

## Test helpers

- `NewMemoryStore` is an in-process `Store`. Its locks do not span replicas.
- `NewFakeWhagent` is a stateful in-memory `SessionServiceClient`. Pass it to
  `NewClientWithRPC`.

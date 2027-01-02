// Package events owns the whagent-net event-bus contract (LB1/LB7): the
// exchange identity, routing-key scheme, and the record type every
// publisher and consumer agrees on. This is a dedicated, tiny package
// (modelled on tools/app_registry/events) rather than living inside a
// binary's implementation, because every process that touches the bus --
// worker (publish), ui, and any embed host (consume) -- must
// agree on the exact exchange name, routing-key shape, and declare
// arguments; centralizing them here prevents 406 PRECONDITION_FAILED from
// argument drift and keeps the routing-key format out of call sites.
package events

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

// ExchangeName is the RabbitMQ topic exchange every whagent-net process
// publishes committed transcript events to and consumes them from.
const ExchangeName = "whagent/events"

// DeclareArgs returns the AMQP ExchangeDeclare arguments for ExchangeName.
// Every publisher and consumer must use this when declaring the exchange:
// ExchangeDeclare is idempotent only for matching arguments, so drift
// between processes causes a 406 PRECONDITION_FAILED that closes the
// channel.
func DeclareArgs() (kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) {
	return "topic", true, false, false, false, nil
}

// RoutingKey builds the routing key for a session's event, in the fixed
// scheme "session.{session_id}.{event_type}". Callers must always go
// through this builder rather than formatting the string themselves, so
// the scheme has exactly one definition.
func RoutingKey(sessionID uuid.UUID, eventType string) string {
	return fmt.Sprintf("session.%s.%s", sessionID, eventType)
}

// Transcript event type constants (LB1): the `type` column value every
// producer/consumer of a `transcript_event` row agrees on -- centralized
// here for the same reason ExchangeName/RoutingKey are (a free-text
// column with no DB-level enum, so drift between the worker that writes it
// and any later reader, e.g. ui/mcp, must be prevented by sharing
// one Go definition rather than by convention alone). whagent_net/worker
// is the first writer (issue #2114): EventTypeUserMessage/
// EventTypeAssistantMessage carry a message-shaped payload (see
// whagent_net/worker/context.go's transcriptMessagePayload, the schema
// every producer/consumer of these two types agrees on). Tool-call/
// tool-result event types are added by the follow-up task that first
// writes them (tool dispatch -- ARCHITECTURE.md "Session workflow").
//
// EventTypeCapped/EventTypeFailure (issue #2119) are the two terminal
// transcript events FR6/FR7/FR2 describe: committed once, immediately
// before the session's status write goes terminal, so a consumer can
// react to "ran out"/"failed" differently from "finished" without
// inspecting the session row. Both go through the same
// TranscriptStore.AppendIfAbsent path every other event does (no new
// store method) -- retry-safe the same way a re-invoked CommitTurn
// activity is (session/turn_commit.go).
const (
	EventTypeUserMessage      = "user_message"
	EventTypeAssistantMessage = "assistant_message"

	// EventTypeCapped is committed when a session trips its turn cap
	// (FR6) or cost cap (FR7). Payload carries which cap tripped
	// (session.CapKind's wire value, "turns" or "cost") -- see
	// whagent_net/worker/caps.go.
	EventTypeCapped = "capped"

	// EventTypeFailure is committed when a session ends `failed` (FR2).
	// Payload carries the same error_category/error_detail GetSession
	// reports (FR3) -- one classification, two surfaces, never two
	// independently-derived answers. Never originated for a domain
	// server's own `isError` tool result -- that stays an ordinary
	// tool-result event (FR2's boundary; see
	// whagent_net/worker/tools/dispatch.go's package doc comment,
	// "isError is not a whagent-net failure"). See
	// whagent_net/worker/classify.go.
	EventTypeFailure = "failure"

	// EventTypeToolCall and EventTypeToolResult (issue #2121) are the two
	// transcript event type *prefixes* SessionWorkflow.processTurn's
	// tool-dispatch step commits for each of a turn's model-requested
	// tool calls (FR2, FR8): EventTypeToolCall records the call as the
	// model requested it (name + arguments) before dispatch;
	// EventTypeToolResult records
	// whagent_net/worker/tools.Dispatcher.Dispatch's outcome (content +
	// the domain server's own IsError, per dispatch.go's "isError is not
	// a whagent-net failure") after. The committed `type` column is never
	// this bare constant -- whagent_net/worker/activities.go's
	// DispatchTool commits "tool_call:<call_index>"/
	// "tool_result:<call_index>" (context.go's
	// toolCallEventType/toolResultEventType), since
	// TranscriptStore.AppendIfAbsent's idempotency key is (session_id,
	// turn, type) only and a single turn may carry more than one tool
	// call; a consumer recognizing "is this a tool_call/tool_result
	// event" should match on this prefix (strings.HasPrefix), not on
	// equality with these constants.
	EventTypeToolCall   = "tool_call"
	EventTypeToolResult = "tool_result"

	// EventTypeToolUnlock (issue #2668) is committed, in addition to (never
	// instead of) the ordinary tool_call/tool_result pair a search_tools
	// call produces, to durably record which tool names that call
	// sticky-unlocked for the rest of the session (FR5, FR6): the LB1
	// shape means an unlock survives a worker restart or workflow replay,
	// since it is re-derived from Postgres rather than kept in workflow
	// memory. Like EventTypeToolCall/EventTypeToolResult above, this is a
	// *prefix*, never the bare committed `type` column value --
	// whagent_net/worker/context.go's toolUnlockEventType derives
	// "tool_unlock:<call_index>" for the same AppendIfAbsent idempotency-key
	// reason (a single turn may carry more than one search_tools call); a
	// consumer should match it with strings.HasPrefix.
	EventTypeToolUnlock = "tool_unlock"

	// EventTypeStatusChange (whagent-net M5) is committed for a session
	// status transition (running/awaiting_input/done/stopped). Like
	// EventTypeToolCall/EventTypeToolResult/EventTypeToolUnlock above,
	// this is a *prefix*, never the bare committed `type` column value:
	// TranscriptStore.AppendIfAbsent's idempotency key is (session_id,
	// turn, type), and `running` is written at the same `turn` value the
	// trailing `awaiting_input`/`done` for that loop iteration uses
	// (whagent_net/worker/workflow.go's `turn` variable does not advance
	// between them) -- a bare "status_change" type would collide across
	// that pair and silently drop the second event under AppendIfAbsent.
	// Use StatusChangeEventType to derive the committed type and
	// ParseStatusChangeEventType to recover the status from it; no call
	// site should format or parse this string itself.
	EventTypeStatusChange = "status_change"

	// EventTypeHostContext is committed once per turn whose SendTurn carried
	// host_context, before that turn's user_message. Its payload is
	// HostContextEventPayload. The bare type is safe as a key: a turn carries
	// at most one host_context. Never a message: readers must not show it as
	// the user's text.
	EventTypeHostContext = "host_context"
)

// HostContextEventPayload is EventTypeHostContext's transcript-event payload:
// the host-supplied untrusted context for one turn, verbatim.
type HostContextEventPayload struct {
	Context string `json:"context"`
}

// StatusChangeEventType returns the committed `type` column value for a
// transition to status: "status_change:<status>" (EventTypeStatusChange's
// doc comment explains why this must never be committed as the bare
// prefix).
func StatusChangeEventType(status string) string {
	return fmt.Sprintf("%s:%s", EventTypeStatusChange, status)
}

// ParseStatusChangeEventType reports the status a committed
// "status_change:<status>" type refers to. ok is false for any other
// type, including the bare EventTypeStatusChange constant and a
// "status_change:" with an empty status suffix.
func ParseStatusChangeEventType(eventType string) (status string, ok bool) {
	rest, found := strings.CutPrefix(eventType, EventTypeStatusChange+":")
	if !found || rest == "" {
		return "", false
	}
	return rest, true
}

// StatusChangeEventPayload is EventTypeStatusChange's transcript-event
// payload (NFR2): the session status transitioned to. This is the minimum
// a future embedded consumer (C19 -> M3) needs, alongside the
// already-meaningful Seq/Turn/EventID/SessionID/CommittedAt on Event.
type StatusChangeEventPayload struct {
	Status string `json:"status"`
	// Reason is optional and additive: StatusChangeReasonSingleTurn on a
	// done transition that ended a single-turn session. Empty otherwise.
	Reason string `json:"reason,omitempty"`
}

// StatusChangeReasonSingleTurn is the Reason on a `status_change:done`
// event for a session whose effective max_turns is 1.
const StatusChangeReasonSingleTurn = "single_turn"

// StatusChangeReasonIdleTimeout is the Reason on a `status_change:expired`
// event: the session sat in awaiting_input past its effective idle timeout.
const StatusChangeReasonIdleTimeout = "idle_timeout"

// Event is the whagent-net LB1 record: the single definition of a
// committed transcript event. The `transcript_event` Postgres row, the
// RabbitMQ message body, and -- later -- the S3 jsonl line are all this
// same record, not three independent projections of it. EventID is
// globally unique and time-ordered (UUIDv7 or equivalent) and stable
// across re-publish onto the bus; Seq is a per-session monotonic sequence
// assigned at commit time.
type Event struct {
	EventID     uuid.UUID       `json:"event_id"`
	SessionID   uuid.UUID       `json:"session_id"`
	Seq         int64           `json:"seq"`
	Turn        int             `json:"turn"`
	Type        string          `json:"type"`
	Payload     json.RawMessage `json:"payload"`
	CommittedAt time.Time       `json:"committed_at"`
}

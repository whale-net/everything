package events

// Operational-record vocabulary shared by the worker (a turn that ends
// failed or capped) and whagent_net/conversation (a send that is not
// accepted as a turn). Both emit the same structured attributes under the
// same keys, so on-call can query both sources with one filter. Records
// never carry message, host context, reply or error-detail text.

// Record kinds: the value of AttrRecord on each operational record.
const (
	// RecordTurnEnd marks a worker record for a turn that ended failed or capped.
	RecordTurnEnd = "turn_end"
	// RecordSendNotAccepted marks a client record for a send not accepted as a turn.
	RecordSendNotAccepted = "send_not_accepted"
)

// Attribute keys carried on every operational record.
const (
	AttrRecord       = "record"
	AttrSessionID    = "session_id"
	AttrTurn         = "turn"
	AttrCause        = "cause"
	AttrSessionState = "session_state"
	AttrUserIss      = "user_iss"
	AttrUserSub      = "user_sub"
)

// RecordCause is the cause label on an operational record.
type RecordCause string

// Cause labels. The worker emits the cap and error labels; the conversation
// client emits the refusal labels. Cap labels are distinct per guardrail.
// CauseSpendCap is the one spend-cap label, for both a capped turn and a
// send refused for spend.
const (
	// CauseError is a model or tool activity failure that is not retry exhaustion.
	CauseError RecordCause = "error"
	// CauseRetryExhausted is an activity that gave up after its retry budget.
	CauseRetryExhausted RecordCause = "retry_exhausted"
	// CauseTurnCap is the max-turns guardrail tripping.
	CauseTurnCap RecordCause = "turn_cap"
	// CauseSpendCap is the max-cost guardrail tripping (CAP_KIND_COST).
	CauseSpendCap RecordCause = "spend_cap"
	// CauseToolIterationCap is the tool-iteration guardrail tripping.
	CauseToolIterationCap RecordCause = "tool_iteration_cap"

	// CauseHookRefused is a host hook refusing the send before anything is sent.
	CauseHookRefused RecordCause = "hook_refused"
	// CauseRefused is a whagent-net refusal other than a spend cap.
	CauseRefused RecordCause = "refused"
	// CauseUnavailable is whagent-net being unreachable.
	CauseUnavailable RecordCause = "unavailable"
	// CauseMisconfigured is a client or session configuration that forbids the send.
	CauseMisconfigured RecordCause = "misconfigured"
	// CauseInvalidInput is input rejected before sending, such as oversized context.
	CauseInvalidInput RecordCause = "invalid_input"
)

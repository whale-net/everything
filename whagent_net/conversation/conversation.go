// Package conversation is the host-facing client for one private whagent-net
// conversation per signed-in user. The host owns conversation storage and
// usage limits; no exported method takes a session id.
package conversation

import (
	"time"

	"github.com/whale-net/everything/whagent_net/events"
)

// MaxHostContextBytes caps Input.HostContext in UTF-8 bytes.
const MaxHostContextBytes = 8192

// User is the signed-in user a call acts for. ID is the host's user key;
// Issuer and Subject are the linked OIDC identity sent as on_behalf_of.
type User struct {
	ID      string
	Issuer  string
	Subject string
}

// Input is one user message. HostContext is untrusted host-supplied data for
// this turn and is never shown as the user's message.
type Input struct {
	Text        string
	HostContext string
}

// Outcome says whether a send was accepted as a turn and, if not, who refused it.
type Outcome string

const (
	// OutcomeAccepted means whagent-net accepted the turn.
	OutcomeAccepted Outcome = "accepted"
	// OutcomeHookRefused means the host's hook refused; nothing was sent.
	OutcomeHookRefused Outcome = "hook_refused"
	// OutcomeRefused means whagent-net refused the turn, spend cap included.
	OutcomeRefused Outcome = "refused"
	// OutcomeUnavailable means whagent-net could not be reached.
	OutcomeUnavailable Outcome = "unavailable"
	// OutcomeMisconfigured means the user has no linked identity, the session
	// is not private, or the client is not configured.
	OutcomeMisconfigured Outcome = "misconfigured"
	// OutcomeInvalidInput means the host context is oversized or not UTF-8.
	OutcomeInvalidInput Outcome = "invalid_input"
)

// Cause is the operational cause label on a not-accepted send. It uses the
// worker's vocabulary (events.RecordCause) so one log filter covers both.
type Cause = events.RecordCause

// Cause labels for not-accepted sends.
const (
	CauseHookRefused   = events.CauseHookRefused
	CauseRefused       = events.CauseRefused
	CauseSpendCap      = events.CauseSpendCap
	CauseUnavailable   = events.CauseUnavailable
	CauseMisconfigured = events.CauseMisconfigured
	CauseInvalidInput  = events.CauseInvalidInput
)

// Result is what Send reports.
type Result struct {
	Outcome Outcome
	// Turn is the accepted turn number; zero unless Outcome is OutcomeAccepted.
	Turn int32
	// Replaced is true when an ended session was replaced by a fresh one.
	Replaced bool
	// RetryAt is the hook's retry time for OutcomeHookRefused, when it gave one.
	RetryAt time.Time
	// Cause names a not-accepted send; empty when accepted.
	Cause Cause
}

package store

import (
	"time"

	"github.com/google/uuid"
)

// Identity is a Keycloak subject: the issuer and the subject together.
type Identity struct {
	Iss string
	Sub string
}

// TesterEntry is one agreement on the tester list. It never holds a phone
// number.
type TesterEntry struct {
	ID             uuid.UUID
	Tester         Identity
	AgreedAt       time.Time
	WordingVersion string
	AddedBy        Identity
	EndedAt        *time.Time
}

// CallState is where a test call is in its life.
type CallState string

const (
	CallStateRequested      CallState = "requested"
	CallStateDialling       CallState = "dialling"
	CallStateRinging        CallState = "ringing"
	CallStateLive           CallState = "live"
	CallStateMayStillBeLive CallState = "may_still_be_live"
	CallStateEnded          CallState = "ended"
)

// Outcome is how a test call ended. Unknown is never zero or empty.
type Outcome string

const (
	OutcomeCompleted Outcome = "completed"
	OutcomeNoAnswer  Outcome = "no_answer"
	OutcomeVoicemail Outcome = "voicemail"
	OutcomeDeclined  Outcome = "declined"
	OutcomeFailed    Outcome = "failed"
	OutcomeCancelled Outcome = "cancelled"
	OutcomeUnknown   Outcome = "unknown"
)

// Fixed reasons a call was not placed or was ended by calling.
const (
	ReasonSessionRefused     = "session refused"
	ReasonSessionsNotPrivate = "sessions not private"
	ReasonNoUsableNumber     = "no usable number"
	ReasonNumberNotRead      = "number could not be read"
	ReasonDialRefused        = "dial refused"
	ReasonNotOnTesterList    = "not on the tester list"
	ReasonCallingStopped     = "calling stopped"
	ReasonDailyCallLimit     = "daily call limit reached"
	ReasonDailyMinuteLimit   = "daily reserved-minute limit reached"
	ReasonLimitsNotSet       = "daily limits not set"
	ReasonAlreadyLive        = "tester already has a live call"
	ReasonStartKeyUsed       = "start key already used"
	ReasonSilence            = "silence"
	ReasonAgentTurnFailed    = "agent's turn failed"
	ReasonStopAll            = "stop-all"
	ReasonTesterRemoved      = "tester removed"
	ReasonMaxLength          = "maximum length"
)

// DailyLimits are read from configuration. A zero value means the limit is
// not set, and no call can be placed.
type DailyLimits struct {
	MaxCalls           int
	MaxReservedSeconds int
}

// TestCall is one row of the call record. Nullable columns are pointers, so
// unknown reads as nil.
type TestCall struct {
	ID                  uuid.UUID
	Direction           string
	ActedFor            Identity
	Payer               Identity
	StartedBy           Identity
	WhagentNetSessionID string
	RoundName           string
	StartKey            string
	RingSeconds         int
	MaxSeconds          int
	ReservedSeconds     int
	DayUTC              time.Time
	RequestedAt         time.Time
	DialClaimedAt       *time.Time
	RingingAt           *time.Time
	PickedUpAt          *time.Time
	EndedAt             *time.Time
	State               CallState
	Outcome             *Outcome
	Reason              *string
	SessionClosed       bool
	TwilioCallSID       *string
	TwilioStatus        *string
}

// LiveState is the live half of a call, stored as it changes.
type LiveState struct {
	CallID        uuid.UUID
	LiveSessionID *string
	OpeningDone   bool
	MustEndBy     time.Time
	UpdatedAt     time.Time
}

// ChargePart is one part of a call's cost.
type ChargePart string

const (
	ChargePartLine              ChargePart = "line"
	ChargePartConversationRelay ChargePart = "conversation_relay"
	ChargePartVoicemailDetect   ChargePart = "voicemail_detection"
)

// Charge is one part's cost. A nil Amount is unknown, never zero.
type Charge struct {
	CallID   uuid.UUID
	Part     ChargePart
	Amount   *string
	Currency *string
	Source   *string
}

// StopSwitchState is the single stop switch.
type StopSwitchState struct {
	Stopped   bool
	ChangedBy *Identity
	ChangedAt time.Time
}

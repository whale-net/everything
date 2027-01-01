package setuphelp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// errNotImplemented marks the scaffold stubs until the behaviour lands.
var errNotImplemented = errors.New("setuphelp: not implemented")

// User identifies the signed-in LeafLab user a setup-help call acts for.
type User struct {
	// LeafLabUserID is the local leaflab_user id; 0 means unresolved, and no
	// session or turn is started for an unresolved user.
	LeafLabUserID int64
	// OIDCSub is the user's Keycloak subject (leaflab_user.oidc_sub).
	OIDCSub string
	// OIDCIssuer is the issuer of OIDCSub, sent as on_behalf_of.iss.
	OIDCIssuer string
}

// AvailabilityState is setup help's state for one user.
type AvailabilityState string

const (
	// AvailabilityOn means a turn may be sent now.
	AvailabilityOn AvailabilityState = "on"
	// AvailabilityOff means the feature switch is off.
	AvailabilityOff AvailabilityState = "off"
	// AvailabilityOverLimit means the shared daily limit is reached; RetryAt
	// says when the user can try again.
	AvailabilityOverLimit AvailabilityState = "over-limit"
	// AvailabilityUnavailable means whagent-net is unreachable or
	// misconfigured.
	AvailabilityUnavailable AvailabilityState = "unavailable"
)

// Availability is what Availability(user) reports.
type Availability struct {
	State AvailabilityState
	// RetryAt is set when State is AvailabilityOverLimit.
	RetryAt time.Time
	// Reason names the cause for operator logs; carries no message text,
	// tool arguments or secrets.
	Reason string
}

// TurnState is the state of the user's current turn.
type TurnState string

const (
	TurnStatePending  TurnState = "pending"
	TurnStateComplete TurnState = "complete"
	TurnStateFailed   TurnState = "failed"
)

// Message is one message in a user's setup help conversation.
type Message struct {
	Turn int32
	// Role is "user" or "assistant".
	Role string
	Text string
}

// Conversation is the user's server-side conversation as Conversation
// returns it.
type Conversation struct {
	Messages  []Message
	TurnState TurnState
	// SessionReplaced is true when a finished or idle-expired whagent session
	// was replaced cleanly by a fresh one.
	SessionReplaced bool
}

// SendOutcome distinguishes Send's results: accepted, failed turn, switched
// off, over the daily limit, and unreachable/misconfigured service.
type SendOutcome string

const (
	SendAccepted    SendOutcome = "accepted"
	SendTurnFailed  SendOutcome = "turn-failed"
	SendOff         SendOutcome = "off"
	SendOverLimit   SendOutcome = "over-limit"
	SendUnavailable SendOutcome = "unavailable"
)

// SendResult is what Send(user, text) reports.
type SendResult struct {
	Outcome SendOutcome
	// RetryAt is set when Outcome is SendOverLimit.
	RetryAt time.Time
	// Reason names the cause for operator logs; carries no message text,
	// tool arguments or secrets.
	Reason string
}

// Service is the setup help backend. It reads and writes only the
// setup_help_conversation and setup_help_daily_usage tables (migration 041)
// plus leaflab_user; it calls whagent-net through WhagentClient.
type Service struct {
	cfg    Config
	pool   *pgxpool.Pool
	client *WhagentClient
	log    *slog.Logger
}

// NewService builds the setup help backend from cfg, the UI's Postgres pool
// and the whagent-net client. A nil logger falls back to slog.Default.
func NewService(cfg Config, pool *pgxpool.Pool, client *WhagentClient, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{cfg: cfg, pool: pool, client: client, log: log}
}

// Send starts or continues the user's own conversation, appending text as
// the next turn. The whagent session id is looked up from the user's
// identity, never accepted from the caller.
func (s *Service) Send(ctx context.Context, user User, text string) (SendResult, error) {
	return SendResult{Outcome: SendUnavailable, Reason: errNotImplemented.Error()}, errNotImplemented
}

// Conversation loads the user's own conversation and its current turn state
// from whagent-net.
func (s *Service) Conversation(ctx context.Context, user User) (Conversation, error) {
	return Conversation{}, errNotImplemented
}

// Availability reports whether setup help is on, off, over the shared daily
// limit (with the retry time), or unavailable.
func (s *Service) Availability(ctx context.Context, user User) (Availability, error) {
	return Availability{}, errNotImplemented
}

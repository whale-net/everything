// Package dial starts one test call: it admits the request, starts the
// whagent-net session, claims the single dial and places the call through
// Twilio. Every refusal ends the record with a fixed reason and rings nobody.
package dial

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

// ErrNotImplemented marks a method whose body lands in a later phase.
var ErrNotImplemented = errors.New("calling/dial: not implemented")

// maxCallSeconds is the longest dial calling will ever send, as Twilio
// enforces it.
const maxCallSeconds = 600

// NumberSource returns a tester's phone number for a user id. A later task
// supplies the Keycloak version. Until then the server refuses every start
// with store.ReasonNumberNotRead.
type NumberSource interface {
	TesterNumber(ctx context.Context, userID string) (string, error)
}

// Store is the part of calling/store that the service uses.
type Store interface {
	AdmitTestCall(ctx context.Context, in store.AdmitTestCallInput) (store.TestCall, error)
	GetTestCall(ctx context.Context, id uuid.UUID) (store.TestCall, error)
	ClaimTestCallDial(ctx context.Context, id uuid.UUID, at time.Time) (bool, error)
	SetTestCallState(ctx context.Context, id uuid.UUID, state store.CallState, at time.Time, outcome *store.Outcome, reason *string) error
	SetTestCallTwilio(ctx context.Context, id uuid.UUID, sid, status *string) error
	SetTestCallSessionClosed(ctx context.Context, id uuid.UUID) error
	StopSwitch(ctx context.Context) (store.StopSwitchState, error)
	CurrentTesterEntry(ctx context.Context, tester store.Identity) (store.TesterEntry, error)
}

// Sessions is the part of calling/agentsession that the service uses.
type Sessions interface {
	SessionsPrivate(ctx context.Context, agentID string) (bool, error)
	StartTestSession(ctx context.Context, agentID string, tester store.Identity) (string, error)
	StopSession(ctx context.Context, sessionID string) error
}

// Calls is the part of calling/twilio that the service uses.
type Calls interface {
	CreateCall(ctx context.Context, in twilio.CreateCallInput) (twilio.Call, error)
	EndCall(ctx context.Context, sid string) error
}

// Config is read from the environment at startup.
type Config struct {
	AgentID         string
	CallbackBaseURL string
	TwimlURL        string
	RingSeconds     int
	MaxSeconds      int
	Limits          store.DailyLimits
}

// Service places test calls.
type Service struct {
	store    Store
	sessions Sessions
	calls    Calls
	numbers  NumberSource
	cfg      Config
	now      func() time.Time
}

// New returns a Service. now is the clock; nil means time.Now.
func New(s Store, sessions Sessions, calls Calls, numbers NumberSource, cfg Config, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: s, sessions: sessions, calls: calls, numbers: numbers, cfg: cfg, now: now}
}

// StartTestCallInput is one start request, after the server has checked the
// caller is signed in.
type StartTestCallInput struct {
	Tester    store.Identity
	StartedBy store.Identity
	RoundName string
	StartKey  string
}

// StartTestCall admits one start and, if it passes every check, places one
// dial. It returns the call record in its final or in-flight state.
func (s *Service) StartTestCall(ctx context.Context, in StartTestCallInput) (store.TestCall, error) {
	_ = ctx
	_ = in
	return store.TestCall{}, ErrNotImplemented
}

// Compile-time check that the real store and the real clients satisfy the
// interfaces this package needs.
var (
	_ Store = (*store.Store)(nil)
)

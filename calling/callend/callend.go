// Package callend learns from Twilio what happened to each call and is the one
// way calling ends a call. It handles Twilio's call status and voicemail
// detection callbacks, hangs up voicemail, stops all calling, ends a tester's
// entry, stores charges and runs the server's periodic sweep. Bodies are stubs
// until the Implementation phase.
package callend

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

// ErrNotImplemented marks a method whose body lands in a later phase.
var ErrNotImplemented = errors.New("calling/callend: not implemented")

// Twilio posts to the callback paths calling/dial sends each dial, carrying
// calling's own call id in dial.CallIDQueryParam.

// StatusCallback is the part of Twilio's call status callback that calling
// reads. Twilio's number, name and location fields are dropped on arrival and
// never reach this type. Callbacks may repeat or arrive out of order.
type StatusCallback struct {
	CallID     uuid.UUID
	TwilioSID  string
	Status     string
	AnsweredBy string
	Price      *string
	PriceUnit  *string
}

// AmdCallback is Twilio's voicemail detection result for a call. AnsweredBy is
// Twilio's machine result; "unknown" counts as no result.
type AmdCallback struct {
	CallID     uuid.UUID
	TwilioSID  string
	AnsweredBy string
}

// StopAllResult lists the calls StopAll could not confirm as ended, including
// any whose dial result is unknown.
type StopAllResult struct {
	Unconfirmed []uuid.UUID
}

// Config is read from the environment at startup.
type Config struct {
	PublicBaseURL string
	SweepInterval time.Duration
	StopAllWait   time.Duration
}

// Store is the part of calling/store that the service uses. Listing open calls
// and the calls a sweep must end or retry lands with the Implementation phase.
type Store interface {
	GetTestCall(ctx context.Context, id uuid.UUID) (store.TestCall, error)
	SetTestCallState(ctx context.Context, id uuid.UUID, state store.CallState, at time.Time, outcome *store.Outcome, reason *string) error
	SetTestCallTwilio(ctx context.Context, id uuid.UUID, sid, status *string) error
	SetTestCallSessionClosed(ctx context.Context, id uuid.UUID) error
	SetTestCallCharge(ctx context.Context, c store.Charge) error
	StopSwitch(ctx context.Context) (store.StopSwitchState, error)
	SetStopSwitch(ctx context.Context, stopped bool, by store.Identity) error
	EndTesterEntry(ctx context.Context, tester store.Identity, endedAt time.Time) error
}

// Sessions is the part of calling/agentsession that the service uses.
type Sessions interface {
	StopSession(ctx context.Context, sessionID string) error
}

// Calls is the part of calling/twilio that the service uses.
type Calls interface {
	EndCall(ctx context.Context, sid string) error
	FetchCall(ctx context.Context, sid string) (twilio.Call, error)
}

// Service follows and ends calls.
type Service struct {
	store    Store
	sessions Sessions
	calls    Calls
	cfg      Config
	now      func() time.Time
}

// New returns a Service. now is the clock; nil means time.Now.
func New(s Store, sessions Sessions, calls Calls, cfg Config, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: s, sessions: sessions, calls: calls, cfg: cfg, now: now}
}

// HandleStatusCallback records what Twilio reported about a call: the status,
// whether it rang, the outcome, the end and any reported price. A repeated or
// out-of-order callback changes only what is still unknown.
func (s *Service) HandleStatusCallback(ctx context.Context, cb StatusCallback) error {
	_, _, _ = s, ctx, cb
	return ErrNotImplemented
}

// HandleAmdCallback records Twilio's voicemail detection result. A machine or
// fax hangs the call up within 2 seconds, leaves no message and records
// voicemail, even late in the call.
func (s *Service) HandleAmdCallback(ctx context.Context, cb AmdCallback) error {
	_, _, _ = s, ctx, cb
	return ErrNotImplemented
}

// EndCall is the one way calling ends a call. It acts through Twilio's API,
// never through the replica holding the live connection. reason is a fixed
// reason from calling/store.
func (s *Service) EndCall(ctx context.Context, callID uuid.UUID, reason string) error {
	_, _, _ = s, ctx, callID
	_ = reason
	return ErrNotImplemented
}

// StopAll turns the stop switch on, then ends every ringing or live call
// within the wait, including one whose live connection is lost. It returns
// the calls that could not be confirmed as ended.
func (s *Service) StopAll(ctx context.Context, by store.Identity) (StopAllResult, error) {
	_, _, _ = s, ctx, by
	return StopAllResult{}, ErrNotImplemented
}

// EndTester ends the tester's current entry and ends that tester's call if it
// is being dialled or is ringing.
func (s *Service) EndTester(ctx context.Context, tester store.Identity) error {
	_, _, _ = s, ctx, tester
	return ErrNotImplemented
}

// Sweep ends may-still-be-live calls once ring time plus maximum length has
// passed, retries closing whagent-net sessions and fetches late prices. It is
// safe with two replicas.
func (s *Service) Sweep(ctx context.Context) error {
	_, _ = s, ctx
	return ErrNotImplemented
}

// RunSweep calls Sweep once at start and then every SweepInterval until ctx is
// done.
func (s *Service) RunSweep(ctx context.Context) {
	_, _ = s, ctx
}

// Compile-time check that the real store and the real clients satisfy the
// interfaces this package needs.
var (
	_ Store    = (*store.Store)(nil)
	_ Sessions = (*agentsession.Client)(nil)
	_ Calls    = (*twilio.Client)(nil)
)

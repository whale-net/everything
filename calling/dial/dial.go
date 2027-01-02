// Package dial starts one test call: it admits the request, starts the
// whagent-net session, claims the single dial and places the call through
// Twilio. Every refusal ends the record with a fixed reason and rings nobody.
package dial

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

// maxCallSeconds is the longest dial calling will ever send, as Twilio
// enforces it.
const maxCallSeconds = 600

// asyncAmdTimeoutSeconds is Twilio's background voicemail detection timeout.
// It is longer than the 10 seconds calling waits for its result before the
// agent may speak.
const asyncAmdTimeoutSeconds = 30

// machineDetectionEnable asks Twilio to detect a machine in the background.
const machineDetectionEnable = "Enable"

// directionOutbound is the only direction calling dials.
const directionOutbound = "outbound"

// Callback addresses sent with every dial. Each is POST only and carries
// calling's own call id in CallIDQueryParam, never a number.
const (
	// CallIDQueryParam is the query parameter carrying calling's call id.
	CallIDQueryParam = "call_id"
	// StatusCallbackPath receives Twilio's call status callbacks.
	StatusCallbackPath = "/callbacks/status"
	// AmdStatusCallbackPath receives Twilio's voicemail detection callbacks.
	AmdStatusCallbackPath = "/callbacks/amd"
)

// ErrNotConfigured is returned when the service is missing a setting it needs
// before any call can be admitted. The text is fixed.
var ErrNotConfigured = errors.New("calling/dial: not configured")

// Refusal is returned when nobody was rung. Reason is always a fixed reason
// from calling/store and is safe to show to the operator.
type Refusal struct {
	Reason string
}

func (r *Refusal) Error() string { return r.Reason }

// NumberSource returns a tester's phone number for a user id. A later task
// supplies the Keycloak version. Until then a nil source makes the server
// refuse every start with store.ReasonNumberNotRead.
type NumberSource interface {
	TesterNumber(ctx context.Context, userID string) (string, error)
}

// Store is the part of calling/store that the service uses.
type Store interface {
	AdmitTestCall(ctx context.Context, in store.AdmitTestCallInput) (store.TestCall, error)
	GetTestCall(ctx context.Context, id uuid.UUID) (store.TestCall, error)
	SetSessionID(ctx context.Context, callID uuid.UUID, sessionID string) error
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
	StartTestSession(ctx context.Context, agentID string, tester agentsession.Identity) (string, error)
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
	FromNumber      string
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

// New returns a Service. now is the clock; nil means time.Now. A nil numbers
// source makes every start refuse with store.ReasonNumberNotRead.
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
// dial. It returns the call record in its final or in-flight state. A start
// that rings nobody returns a *Refusal carrying the fixed reason. An unclear
// dial result returns the record marked may still be live with a nil error:
// calling never dials again for it.
func (s *Service) StartTestCall(ctx context.Context, in StartTestCallInput) (store.TestCall, error) {
	if err := s.checkConfig(); err != nil {
		return store.TestCall{}, err
	}

	now := s.now()
	call, err := s.store.AdmitTestCall(ctx, store.AdmitTestCallInput{
		ID:                  uuid.New(),
		Direction:           directionOutbound,
		Tester:              in.Tester,
		StartedBy:           in.StartedBy,
		WhagentNetSessionID: "", // set once the session is started
		RoundName:           in.RoundName,
		StartKey:            in.StartKey,
		RingSeconds:         s.cfg.RingSeconds,
		MaxSeconds:          s.callSeconds(),
		RequestedAt:         now,
		Limits:              s.cfg.Limits,
	})
	if err != nil {
		return store.TestCall{}, refusalForAdmission(err)
	}

	// A repeated start key returns the call already made. Only a call still in
	// requested, with no dial claimed, may go on to start a session and dial.
	if call.State != store.CallStateRequested || call.DialClaimedAt != nil {
		return call, nil
	}

	// The agent's sessions must be private before any session is started.
	private, err := s.sessions.SessionsPrivate(ctx, s.cfg.AgentID)
	if err != nil || !private {
		return s.refuse(ctx, call, "", store.ReasonSessionsNotPrivate)
	}

	sessionID, err := s.sessions.StartTestSession(ctx, s.cfg.AgentID, agentsession.Identity{
		Iss: in.Tester.Iss,
		Sub: in.Tester.Sub,
	})
	if err != nil {
		return s.refuse(ctx, call, "", store.ReasonSessionRefused)
	}

	// Store the session id once. A concurrent start for the same key may have
	// stored its own first: this one stops its extra session and leaves the
	// single dial to the winner.
	if err := s.store.SetSessionID(ctx, call.ID, sessionID); err != nil {
		if errors.Is(err, store.ErrSessionIDAlreadySet) || errors.Is(err, store.ErrSessionIDAfterDial) {
			s.stopSession(ctx, call.ID, sessionID)
			return s.reload(ctx, call)
		}
		s.stopSession(ctx, call.ID, sessionID)
		return store.TestCall{}, err
	}

	claimed, err := s.store.ClaimTestCallDial(ctx, call.ID, s.now())
	if err != nil {
		// No dial was sent. The session id is stored on the call, so the
		// call's owner keeps the session to close.
		reloaded, reloadErr := s.reload(ctx, call)
		if reloadErr != nil {
			return store.TestCall{}, err
		}
		return reloaded, err
	}
	if !claimed {
		// The one dial was already claimed: this start dials nothing.
		return s.reload(ctx, call)
	}

	// Check the tester entry and the stop switch again, right before dialling.
	if s.stopSwitchOn(ctx) {
		return s.refuse(ctx, call, sessionID, store.ReasonCallingStopped)
	}
	if s.testerOffList(ctx, in.Tester) {
		return s.refuse(ctx, call, sessionID, store.ReasonNotOnTesterList)
	}

	// Read the number and dial in the same step. The number is never stored,
	// logged or returned.
	number, reason := s.numberFor(ctx, in.Tester.Sub)
	if reason != "" {
		return s.refuse(ctx, call, sessionID, reason)
	}

	reply, err := s.calls.CreateCall(ctx, s.dialInput(call, number))
	switch {
	case errors.Is(err, twilio.ErrRejected):
		// Twilio refused the create, so nobody was rung.
		return s.refuse(ctx, call, sessionID, store.ReasonDialRefused)
	case err != nil:
		// It is unclear whether Twilio accepted the dial. Never dial again:
		// the call counts as one that may still be live.
		return s.markMayStillBeLive(ctx, call)
	}

	// Keep Twilio's id and status beside the record before anything else.
	twilioErr := s.store.SetTestCallTwilio(ctx, call.ID, &reply.SID, &reply.Status)

	// Check again when Twilio replies: a stop or an ended tester entry while
	// the dial was in flight ends the call at once.
	reason = s.interruptedReason(ctx, in.Tester)
	if reason == "" {
		reloaded, reloadErr := s.reload(ctx, call)
		if twilioErr != nil {
			return reloaded, twilioErr
		}
		return reloaded, reloadErr
	}
	if endErr := s.calls.EndCall(ctx, reply.SID); endErr != nil {
		// The call may still be ringing; leave it for the ending sweep.
		marked, markErr := s.markMayStillBeLive(ctx, call)
		if twilioErr != nil {
			return marked, twilioErr
		}
		return marked, markErr
	}
	cancelled, endErr := s.endDialled(ctx, call, sessionID, store.OutcomeCancelled, reason)
	if twilioErr != nil {
		return cancelled, twilioErr
	}
	return cancelled, endErr
}

// callSeconds is the maximum length sent in every dial, clamped so Twilio is
// never asked for more than 10 minutes.
func (s *Service) callSeconds() int {
	if s.cfg.MaxSeconds > maxCallSeconds {
		return maxCallSeconds
	}
	return s.cfg.MaxSeconds
}

// checkConfig refuses a service that is missing a setting a dial needs.
func (s *Service) checkConfig() error {
	if s.cfg.AgentID == "" || s.cfg.FromNumber == "" {
		return ErrNotConfigured
	}
	for _, raw := range []string{s.cfg.CallbackBaseURL, s.cfg.TwimlURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return ErrNotConfigured
		}
	}
	return nil
}

// refusalForAdmission turns a store admission refusal into a *Refusal with a
// fixed reason. Any other error is a fixed store code and passes through.
func refusalForAdmission(err error) error {
	switch {
	case errors.Is(err, store.ErrCallingStopped):
		return &Refusal{Reason: store.ReasonCallingStopped}
	case errors.Is(err, store.ErrNoTesterEntry):
		return &Refusal{Reason: store.ReasonNotOnTesterList}
	case errors.Is(err, store.ErrTesterHasOpenCall):
		return &Refusal{Reason: store.ReasonAlreadyLive}
	case errors.Is(err, store.ErrDailyCallLimit):
		return &Refusal{Reason: store.ReasonDailyCallLimit}
	case errors.Is(err, store.ErrDailyMinuteLimit):
		return &Refusal{Reason: store.ReasonDailyMinuteLimit}
	case errors.Is(err, store.ErrLimitNotSet):
		return &Refusal{Reason: store.ReasonLimitsNotSet}
	case errors.Is(err, store.ErrStartKeyUsed):
		return &Refusal{Reason: store.ReasonStartKeyUsed}
	}
	return err
}

// refuse ends an admitted call as failed with a fixed reason, stops the
// session if one was started, and returns the ended record with a *Refusal.
func (s *Service) refuse(ctx context.Context, call store.TestCall, sessionID, reason string) (store.TestCall, error) {
	reloaded, err := s.endCall(ctx, call, sessionID, store.OutcomeFailed, reason)
	if err != nil {
		return reloaded, err
	}
	return reloaded, &Refusal{Reason: reason}
}

// endDialled ends a call that was dialled and then ended by calling, and
// returns the ended record.
func (s *Service) endDialled(ctx context.Context, call store.TestCall, sessionID string, outcome store.Outcome, reason string) (store.TestCall, error) {
	return s.endCall(ctx, call, sessionID, outcome, reason)
}

// endCall ends the call with outcome and reason, stops the session if one was
// started, and returns the record as stored. An already ended call is left as
// it is.
func (s *Service) endCall(ctx context.Context, call store.TestCall, sessionID string, outcome store.Outcome, reason string) (store.TestCall, error) {
	err := s.store.SetTestCallState(ctx, call.ID, store.CallStateEnded, s.now(), &outcome, &reason)
	if err != nil && !errors.Is(err, store.ErrCallEnded) {
		s.stopSession(ctx, call.ID, sessionID)
		reloaded, reloadErr := s.reload(ctx, call)
		if reloadErr != nil {
			return store.TestCall{}, err
		}
		return reloaded, err
	}
	s.stopSession(ctx, call.ID, sessionID)
	return s.reload(ctx, call)
}

// markMayStillBeLive marks a call whose dial result is unknown, and returns
// the record as stored.
func (s *Service) markMayStillBeLive(ctx context.Context, call store.TestCall) (store.TestCall, error) {
	err := s.store.SetTestCallState(ctx, call.ID, store.CallStateMayStillBeLive, s.now(), nil, nil)
	if err != nil && !errors.Is(err, store.ErrCallEnded) {
		reloaded, reloadErr := s.reload(ctx, call)
		if reloadErr != nil {
			return store.TestCall{}, err
		}
		return reloaded, err
	}
	return s.reload(ctx, call)
}

// stopSession stops sessionID and records that the call's session is closed
// when whagent-net confirms it. A failed stop is left for the ending sweep.
func (s *Service) stopSession(ctx context.Context, callID uuid.UUID, sessionID string) {
	if sessionID == "" {
		return
	}
	if err := s.sessions.StopSession(ctx, sessionID); err != nil {
		return
	}
	_ = s.store.SetTestCallSessionClosed(ctx, callID)
}

// reload reads the call back so the returned record matches what is stored.
func (s *Service) reload(ctx context.Context, call store.TestCall) (store.TestCall, error) {
	return s.store.GetTestCall(ctx, call.ID)
}

// stopSwitchOn reports whether calling is stopped or the switch could not be
// read. Unknown counts as stopped, so nobody is rung.
func (s *Service) stopSwitchOn(ctx context.Context) bool {
	st, err := s.store.StopSwitch(ctx)
	return err != nil || st.Stopped
}

// testerOffList reports whether the tester has no current entry or the entry
// could not be read. Unknown counts as off the list, so nobody is rung.
func (s *Service) testerOffList(ctx context.Context, tester store.Identity) bool {
	entry, err := s.store.CurrentTesterEntry(ctx, tester)
	return err != nil || entry.EndedAt != nil
}

// interruptedReason is the fixed reason a dialled call must be ended at once:
// stop-all or the tester removed. Empty means it may go on.
func (s *Service) interruptedReason(ctx context.Context, tester store.Identity) string {
	if s.stopSwitchOn(ctx) {
		return store.ReasonStopAll
	}
	if s.testerOffList(ctx, tester) {
		return store.ReasonTesterRemoved
	}
	return ""
}

// numberFor reads the tester's number for the dialling step only. Any error
// from the source becomes a fixed reason, because a source's error text can
// quote the number. A nil source refuses with store.ReasonNumberNotRead.
func (s *Service) numberFor(ctx context.Context, userID string) (string, string) {
	if s.numbers == nil || userID == "" {
		return "", store.ReasonNumberNotRead
	}
	number, err := s.numbers.TesterNumber(ctx, userID)
	if err != nil {
		return "", store.ReasonNumberNotRead
	}
	if !usableNumber(number) {
		return "", store.ReasonNoUsableNumber
	}
	return number, ""
}

// usableNumber reports whether number is a full international number: a plus
// followed by 7 to 15 digits and nothing else. Calling never guesses a country
// code.
func usableNumber(number string) bool {
	if len(number) < 8 || len(number) > 16 || number[0] != '+' {
		return false
	}
	if number[1] < '1' || number[1] > '9' {
		return false
	}
	for i := 2; i < len(number); i++ {
		if number[i] < '0' || number[i] > '9' {
			return false
		}
	}
	return true
}

// dialInput is one dial at Twilio. The number is used only here and never
// stored, logged or returned.
func (s *Service) dialInput(call store.TestCall, number string) twilio.CreateCallInput {
	id := call.ID.String()
	return twilio.CreateCallInput{
		To:                     number,
		From:                   s.cfg.FromNumber,
		URL:                    withCallID(s.cfg.TwimlURL, id),
		StatusCallback:         joinCallback(s.cfg.CallbackBaseURL, StatusCallbackPath, id),
		TimeLimitSeconds:       call.MaxSeconds,
		TimeoutSeconds:         call.RingSeconds,
		MachineDetection:       machineDetectionEnable,
		AsyncAmdTimeoutSecs:    asyncAmdTimeoutSeconds,
		AsyncAmdStatusCallback: joinCallback(s.cfg.CallbackBaseURL, AmdStatusCallbackPath, id),
		Record:                 false,
	}
}

// joinCallback is the callback address for path under base, carrying callID.
func joinCallback(base, path, callID string) string {
	return withCallID(strings.TrimSuffix(base, "/")+path, callID)
}

// withCallID returns raw with callID set as CallIDQueryParam, keeping any
// other query parameters.
func withCallID(raw, callID string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set(CallIDQueryParam, callID)
	u.RawQuery = q.Encode()
	return u.String()
}

// Compile-time check that the real store and the real clients satisfy the
// interfaces this package needs.
var (
	_ Store    = (*store.Store)(nil)
	_ Sessions = (*agentsession.Client)(nil)
	_ Calls    = (*twilio.Client)(nil)
)

// Package callend learns from Twilio what happened to each call and is the one
// way calling ends a call. It handles Twilio's call status and voicemail
// detection callbacks, hangs up voicemail, stops all calling, ends a tester's
// entry, stores charges and runs the server's periodic sweep.
package callend

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
	"github.com/whale-net/everything/libs/go/logging"
)

// Errors whose text is fixed: they never carry Twilio's reply, a number or
// anything read from a callback.
var (
	// ErrUnknownCall means no call has that calling id.
	ErrUnknownCall = errors.New("calling/callend: unknown call")
	// ErrSIDMismatch means the callback named a different Twilio call than the
	// one stored beside calling's id.
	ErrSIDMismatch = errors.New("calling/callend: Twilio call id does not match")
	// ErrNoTwilioSID means the call has no Twilio id, so it cannot be ended
	// through Twilio's API. Its dial result is unknown.
	ErrNoTwilioSID = errors.New("calling/callend: call has no Twilio id")
)

const (
	// defaultStopAllWait is how long StopAll waits for ends to be confirmed
	// when Config.StopAllWait is not set. The operator's limit is 10 seconds.
	defaultStopAllWait = 10 * time.Second
	// stopAllPollInterval is how often StopAll re-checks the calls it has not
	// confirmed as ended.
	stopAllPollInterval = 100 * time.Millisecond
	// defaultSweepInterval is how often the sweep runs when
	// Config.SweepInterval is not set.
	defaultSweepInterval = 15 * time.Second
	// sweepBatch caps how many calls one sweep pass retries or prices.
	sweepBatch = 100
	// priceWindow is how long after a call ends the sweep keeps asking Twilio
	// for its price. A call that is never priced stays unknown.
	priceWindow = 24 * time.Hour
	// chargeSourceTwilio is the source recorded for a charge Twilio reported.
	chargeSourceTwilio = "twilio"
	// defaultCurrency is the price unit used when Twilio names none.
	defaultCurrency = "USD"
	// maxCallbackBytes caps how much of a Twilio callback body is read.
	maxCallbackBytes = 32 << 10
	// callbackLogger names the package's logger.
	callbackLogger = "callend"
)

// chargeParts are the three parts every dialled call stores a charge for.
var chargeParts = []store.ChargePart{
	store.ChargePartLine,
	store.ChargePartConversationRelay,
	store.ChargePartVoicemailDetect,
}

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
	// SweepInterval is how often RunSweep runs the sweep; zero means 15
	// seconds.
	SweepInterval time.Duration
	// StopAllWait is how long StopAll waits for ends to be confirmed before
	// reporting the rest as unconfirmed; zero means 10 seconds.
	StopAllWait time.Duration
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
	ListOpenCalls(ctx context.Context) ([]store.TestCall, error)
	OpenCallForTester(ctx context.Context, tester store.Identity) (store.TestCall, error)
	ListExpiredDialledCalls(ctx context.Context, now time.Time) ([]store.TestCall, error)
	ListUnclosedSessionCalls(ctx context.Context, limit int) ([]store.TestCall, error)
	ListDialledCallsAwaitingPrice(ctx context.Context, since time.Time, limit int) ([]store.TestCall, error)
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
	call, err := s.loadCall(ctx, cb.CallID)
	if err != nil {
		return err
	}
	if err := s.checkSID(call, cb.TwilioSID); err != nil {
		return err
	}
	if err := s.recordTwilio(ctx, call, cb.TwilioSID, cb.Status); err != nil {
		return err
	}

	// A dialled call stores all three charge parts, and the line charge is
	// filled in once Twilio reports its price.
	if err := s.ensureCharges(ctx, call.ID); err != nil {
		return err
	}
	if cb.Price != nil {
		if err := s.recordLinePrice(ctx, call.ID, cb.Price, cb.PriceUnit); err != nil {
			return err
		}
	}

	// A machine or fax reported at any point ends the call now.
	if isMachine(cb.AnsweredBy) && call.State != store.CallStateEnded {
		if _, ended := outcomeForStatus(cb.Status); ended {
			return s.finishEnded(ctx, call, store.OutcomeVoicemail, "")
		}
		return s.hangUpVoicemail(ctx, call, cb.TwilioSID)
	}
	return s.applyReportedStatus(ctx, call, cb.Status)
}

// HandleAmdCallback records Twilio's voicemail detection result. A machine or
// fax hangs the call up within 2 seconds, leaves no message and records
// voicemail, even late in the call.
func (s *Service) HandleAmdCallback(ctx context.Context, cb AmdCallback) error {
	call, err := s.loadCall(ctx, cb.CallID)
	if err != nil {
		return err
	}
	if err := s.checkSID(call, cb.TwilioSID); err != nil {
		return err
	}
	if err := s.recordTwilio(ctx, call, cb.TwilioSID, ""); err != nil {
		return err
	}
	// "unknown", a person and an empty result all count as no result.
	if !isMachine(cb.AnsweredBy) || call.State == store.CallStateEnded {
		return nil
	}
	return s.hangUpVoicemail(ctx, call, cb.TwilioSID)
}

// EndCall is the one way calling ends a call. It acts through Twilio's API,
// never through the replica holding the live connection. reason is a fixed
// reason from calling/store.
func (s *Service) EndCall(ctx context.Context, callID uuid.UUID, reason string) error {
	call, err := s.loadCall(ctx, callID)
	if err != nil {
		return err
	}
	if call.State == store.CallStateEnded {
		return nil
	}

	sid := twilioSID(call)
	if sid == "" {
		// The dial result is unknown: nothing can be ended through Twilio yet.
		// The call stays open for the sweep, which ends it once its ring time
		// plus maximum length has passed.
		return ErrNoTwilioSID
	}
	if err := s.ensureCharges(ctx, call.ID); err != nil {
		return err
	}
	if err := s.calls.EndCall(ctx, sid); err != nil {
		// Twilio did not confirm the end: the call may still be live.
		s.markMayStillBeLive(ctx, call.ID)
		return err
	}
	return s.finishEnded(ctx, call, store.OutcomeCancelled, reason)
}

// StopAll turns the stop switch on, then ends every ringing or live call
// within the wait, including one whose live connection is lost. It returns
// the calls that could not be confirmed as ended.
func (s *Service) StopAll(ctx context.Context, by store.Identity) (StopAllResult, error) {
	if err := s.store.SetStopSwitch(ctx, true, by); err != nil {
		return StopAllResult{}, err
	}

	open, err := s.store.ListOpenCalls(ctx)
	if err != nil {
		return StopAllResult{}, err
	}
	var ids []uuid.UUID
	for _, call := range open {
		// A call that was never dialled rang nobody: its start refuses once
		// the switch is on.
		if call.DialClaimedAt == nil || call.State == store.CallStateEnded {
			continue
		}
		ids = append(ids, call.ID)
	}
	if len(ids) == 0 {
		return StopAllResult{}, nil
	}

	var unconfirmed []uuid.UUID
	deadline := time.Now().Add(s.stopAllWait())
	for {
		unconfirmed = unconfirmed[:0]
		for _, id := range ids {
			if !s.endForStop(ctx, id) {
				unconfirmed = append(unconfirmed, id)
			}
		}
		if len(unconfirmed) == 0 || !time.Now().Before(deadline) || ctx.Err() != nil {
			break
		}
		timer := time.NewTimer(stopAllPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		if ctx.Err() != nil {
			break
		}
	}
	return StopAllResult{Unconfirmed: append([]uuid.UUID(nil), unconfirmed...)}, nil
}

// EndTester ends the tester's current entry and ends that tester's call if it
// is being dialled or is ringing.
func (s *Service) EndTester(ctx context.Context, tester store.Identity) error {
	entryErr := s.store.EndTesterEntry(ctx, tester, s.now())

	call, err := s.store.OpenCallForTester(ctx, tester)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return entryErr
	}
	if !endsForTesterRemoved(call.State) {
		return entryErr
	}
	if endErr := s.EndCall(ctx, call.ID, store.ReasonTesterRemoved); endErr != nil && !errors.Is(endErr, ErrNoTwilioSID) {
		// A call still being dialled with no Twilio id yet is ended by the
		// dialling step as soon as Twilio replies, because the entry is gone.
		return endErr
	}
	return entryErr
}

// Sweep ends may-still-be-live calls once ring time plus maximum length has
// passed, retries closing whagent-net sessions and fetches late prices. It is
// safe with two replicas: every step is idempotent and re-reads what is stored.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.now()
	var firstErr error
	fail := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	expired, err := s.store.ListExpiredDialledCalls(ctx, now)
	fail(err)
	for _, call := range expired {
		fail(s.endExpired(ctx, call, now))
	}

	unclosed, err := s.store.ListUnclosedSessionCalls(ctx, sweepBatch)
	fail(err)
	for _, call := range unclosed {
		s.closeSession(ctx, call)
	}

	awaiting, err := s.store.ListDialledCallsAwaitingPrice(ctx, now.Add(-priceWindow), sweepBatch)
	fail(err)
	for _, call := range awaiting {
		fail(s.sweepCharges(ctx, call))
	}
	return firstErr
}

// RunSweep calls Sweep once at start and then every SweepInterval until ctx is
// done.
func (s *Service) RunSweep(ctx context.Context) {
	s.runSweepOnce(ctx)
	ticker := time.NewTicker(s.sweepInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runSweepOnce(ctx)
		}
	}
}

// runSweepOnce runs one sweep and logs a failure with its fixed error only.
func (s *Service) runSweepOnce(ctx context.Context) {
	if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
		logging.Get(callbackLogger).Warn("sweep failed", "error", err)
	}
}

// loadCall reads one call by calling's own id.
func (s *Service) loadCall(ctx context.Context, id uuid.UUID) (store.TestCall, error) {
	call, err := s.store.GetTestCall(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.TestCall{}, ErrUnknownCall
		}
		return store.TestCall{}, err
	}
	return call, nil
}

// checkSID refuses a callback naming a different Twilio call than the one
// stored beside calling's id, so nothing is changed.
func (s *Service) checkSID(call store.TestCall, sid string) error {
	if sid != "" && call.TwilioCallSID != nil && *call.TwilioCallSID != sid {
		return ErrSIDMismatch
	}
	return nil
}

// recordTwilio keeps Twilio's id and status beside the record. A repeated or
// out-of-order callback never replaces a recorded end status with a live one.
func (s *Service) recordTwilio(ctx context.Context, call store.TestCall, sid, status string) error {
	var sidPtr, statusPtr *string
	if sid != "" && (call.TwilioCallSID == nil || *call.TwilioCallSID != sid) {
		sidPtr = &sid
	}
	regresses := isTerminalStatus(call.TwilioStatus) && !isTerminalStatus(&status)
	if status != "" && !regresses && (call.TwilioStatus == nil || *call.TwilioStatus != status) {
		statusPtr = &status
	}
	if sidPtr == nil && statusPtr == nil {
		return nil
	}
	if err := s.store.SetTestCallTwilio(ctx, call.ID, sidPtr, statusPtr); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrUnknownCall
		}
		return err
	}
	return nil
}

// applyReportedStatus moves a call forward to the state Twilio's status
// reports, or ends it with that status's outcome. A live status never moves a
// call back, and an end status for a call that already ended changes nothing.
func (s *Service) applyReportedStatus(ctx context.Context, call store.TestCall, status string) error {
	if call.State == store.CallStateEnded {
		return nil
	}
	if outcome, ended := outcomeForStatus(status); ended {
		return s.finishEnded(ctx, call, outcome, s.endReason(call, outcome))
	}
	target := stateForStatus(status)
	if target == "" || stateRank(target) <= stateRank(call.State) {
		return nil
	}
	// Ringing is recorded only when Twilio reports it: no other path moves a
	// call to ringing.
	if err := s.store.SetTestCallState(ctx, call.ID, target, s.now(), nil, nil); err != nil && !errors.Is(err, store.ErrCallEnded) {
		return err
	}
	return nil
}

// endReason is the fixed reason for a call Twilio ended at its maximum length,
// and none otherwise.
func (s *Service) endReason(call store.TestCall, outcome store.Outcome) string {
	if outcome == store.OutcomeCompleted && s.atMaxLength(call, s.now()) {
		return store.ReasonMaxLength
	}
	return ""
}

// atMaxLength reports whether a call Twilio just ended ran for at least its
// maximum length from pick-up, which means Twilio ended it at the limit.
func (s *Service) atMaxLength(call store.TestCall, now time.Time) bool {
	if call.PickedUpAt == nil || call.MaxSeconds <= 0 {
		return false
	}
	return now.Sub(*call.PickedUpAt) >= time.Duration(call.MaxSeconds)*time.Second
}

// hangUpVoicemail hangs a voicemail call up through Twilio and records it as
// voicemail. Twilio's reported voicemail result is never spoken to and leaves
// no message.
func (s *Service) hangUpVoicemail(ctx context.Context, call store.TestCall, reportedSID string) error {
	sid := twilioSID(call)
	if sid == "" {
		sid = reportedSID
	}
	if sid == "" {
		// No Twilio id yet: the call may still be live and the sweep ends it
		// once its full time has passed.
		s.markMayStillBeLive(ctx, call.ID)
		return ErrNoTwilioSID
	}
	if err := s.calls.EndCall(ctx, sid); err != nil {
		// Twilio did not confirm the hang-up: the call may still be live.
		s.markMayStillBeLive(ctx, call.ID)
		return err
	}
	return s.finishEnded(ctx, call, store.OutcomeVoicemail, "")
}

// endExpired ends a call whose ring time plus maximum length has passed. The
// outcome is what Twilio reported, and unknown when it reported nothing.
func (s *Service) endExpired(ctx context.Context, call store.TestCall, now time.Time) error {
	if call.State == store.CallStateEnded {
		return nil
	}
	outcome := store.OutcomeUnknown
	reason := store.ReasonMaxLength

	if sid := twilioSID(call); sid != "" {
		reported, err := s.calls.FetchCall(ctx, sid)
		if err != nil {
			// Twilio could not be asked: hurry the end and leave it unknown.
			_ = s.calls.EndCall(ctx, sid)
		} else {
			if o, ended := outcomeForStatus(reported.Status); ended {
				outcome = o
				if o == store.OutcomeCompleted && s.atMaxLength(call, now) {
					reason = store.ReasonMaxLength
				} else {
					reason = ""
				}
				if isMachine(reported.AnsweredBy) {
					outcome = store.OutcomeVoicemail
				}
			} else {
				// Twilio has not reported an end yet: hurry it along and leave
				// the outcome unknown.
				_ = s.calls.EndCall(ctx, sid)
			}
			_ = s.recordTwilio(ctx, call, reported.SID, reported.Status)
			if err := s.recordLinePrice(ctx, call.ID, reported.Price, reported.PriceUnit); err != nil {
				return err
			}
		}
	}
	return s.finishEnded(ctx, call, outcome, reason)
}

// sweepCharges keeps all three charge parts for a dialled call and fills in
// the line charge once Twilio reports its price. A call that is never priced
// stays unknown.
func (s *Service) sweepCharges(ctx context.Context, call store.TestCall) error {
	if err := s.ensureCharges(ctx, call.ID); err != nil {
		return err
	}
	sid := twilioSID(call)
	if sid == "" {
		return nil
	}
	reported, err := s.calls.FetchCall(ctx, sid)
	if err != nil {
		// Twilio could not be asked this time; the next sweep tries again.
		return nil
	}
	return s.recordLinePrice(ctx, call.ID, reported.Price, reported.PriceUnit)
}

// endForStop ends one call for StopAll and reports whether it is now confirmed
// as ended.
func (s *Service) endForStop(ctx context.Context, id uuid.UUID) bool {
	call, err := s.store.GetTestCall(ctx, id)
	if err != nil {
		return false
	}
	if call.State == store.CallStateEnded {
		return true
	}
	return s.EndCall(ctx, id, store.ReasonStopAll) == nil
}

// finishEnded records the call as ended with outcome and reason, then stops
// its whagent-net session. An already ended call is left as it is.
func (s *Service) finishEnded(ctx context.Context, call store.TestCall, outcome store.Outcome, reason string) error {
	var reasonPtr *string
	if reason != "" {
		reasonPtr = &reason
	}
	err := s.store.SetTestCallState(ctx, call.ID, store.CallStateEnded, s.now(), &outcome, reasonPtr)
	if err != nil {
		if errors.Is(err, store.ErrCallEnded) {
			return nil
		}
		return err
	}
	s.closeSession(ctx, call)
	return nil
}

// markMayStillBeLive flags a call whose end could not be confirmed. The sweep
// then ends it once its ring time plus maximum length has passed.
func (s *Service) markMayStillBeLive(ctx context.Context, id uuid.UUID) {
	_ = s.store.SetTestCallState(ctx, id, store.CallStateMayStillBeLive, s.now(), nil, nil)
}

// closeSession stops the call's whagent-net session and records it closed. A
// failed stop is left for the sweep to retry.
func (s *Service) closeSession(ctx context.Context, call store.TestCall) {
	if call.SessionClosed || call.WhagentNetSessionID == "" {
		return
	}
	if err := s.sessions.StopSession(ctx, call.WhagentNetSessionID); err != nil {
		return
	}
	_ = s.store.SetTestCallSessionClosed(ctx, call.ID)
}

// ensureCharges writes the three charge parts of a dialled call as unknown. A
// part Twilio already reported is never replaced with unknown.
func (s *Service) ensureCharges(ctx context.Context, callID uuid.UUID) error {
	for _, part := range chargeParts {
		if err := s.store.SetTestCallCharge(ctx, store.Charge{CallID: callID, Part: part}); err != nil {
			return err
		}
	}
	return nil
}

// recordLinePrice stores the line charge Twilio reported. Twilio reports a
// negative price; calling stores the amount as a positive charge. A price that
// cannot be read leaves the part unknown, never zero.
func (s *Service) recordLinePrice(ctx context.Context, callID uuid.UUID, price, unit *string) error {
	amount, ok := chargeAmount(price)
	if !ok {
		return nil
	}
	currency := defaultCurrency
	if unit != nil && strings.TrimSpace(*unit) != "" {
		currency = strings.ToUpper(strings.TrimSpace(*unit))
	}
	source := chargeSourceTwilio
	return s.store.SetTestCallCharge(ctx, store.Charge{
		CallID:   callID,
		Part:     store.ChargePartLine,
		Amount:   &amount,
		Currency: &currency,
		Source:   &source,
	})
}

// chargeAmount reads Twilio's price into a non-negative decimal string. A
// missing or unreadable amount is unknown.
func chargeAmount(price *string) (string, bool) {
	if price == nil {
		return "", false
	}
	p := strings.TrimSpace(*price)
	p = strings.TrimPrefix(p, "-")
	p = strings.TrimPrefix(p, "+")
	if p == "" {
		return "", false
	}
	digits, point := false, false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c >= '0' && c <= '9':
			digits = true
		case c == '.' && !point:
			point = true
		default:
			return "", false
		}
	}
	if !digits {
		return "", false
	}
	return p, true
}

// twilioSID is the Twilio call id stored beside the record, or empty when the
// dial result is unknown.
func twilioSID(call store.TestCall) string {
	if call.TwilioCallSID == nil {
		return ""
	}
	return *call.TwilioCallSID
}

// isMachine reports whether Twilio's voicemail result names a machine or a
// fax. "unknown", a person and an empty result count as no result.
func isMachine(answeredBy string) bool {
	switch strings.ToLower(strings.TrimSpace(answeredBy)) {
	case "machine_start", "machine_end_beep", "machine_end_silence", "machine_end_other", "fax":
		return true
	}
	return false
}

// isTerminalStatus reports whether status is one of Twilio's end statuses.
func isTerminalStatus(status *string) bool {
	if status == nil {
		return false
	}
	_, ended := outcomeForStatus(*status)
	return ended
}

// outcomeForStatus maps Twilio's status to calling's outcome. The second result
// is false for a status that is not an end, which reads as unknown until
// Twilio reports one.
func outcomeForStatus(status string) (store.Outcome, bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed":
		return store.OutcomeCompleted, true
	case "no-answer":
		return store.OutcomeNoAnswer, true
	case "busy":
		return store.OutcomeDeclined, true
	case "canceled", "cancelled":
		return store.OutcomeCancelled, true
	case "failed":
		return store.OutcomeFailed, true
	}
	return store.OutcomeUnknown, false
}

// stateForStatus maps a live Twilio status to the state it moves a call to.
// Empty means it moves nothing.
func stateForStatus(status string) store.CallState {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued", "initiated":
		return store.CallStateDialling
	case "ringing":
		return store.CallStateRinging
	case "in-progress":
		return store.CallStateLive
	}
	return ""
}

// stateRank orders a call's states so a late callback never moves a call back.
// A call whose dial result is unknown ranks with dialling: any news from
// Twilio moves it on.
func stateRank(state store.CallState) int {
	switch state {
	case store.CallStateRequested:
		return 0
	case store.CallStateDialling, store.CallStateMayStillBeLive:
		return 1
	case store.CallStateRinging:
		return 2
	case store.CallStateLive:
		return 3
	case store.CallStateEnded:
		return 4
	}
	return 0
}

// endsForTesterRemoved reports whether a call must be ended when the tester's
// entry is ended: one being dialled or still ringing.
func endsForTesterRemoved(state store.CallState) bool {
	return state == store.CallStateDialling || state == store.CallStateRinging
}

// sweepInterval is the interval RunSweep ticks at.
func (s *Service) sweepInterval() time.Duration {
	if s.cfg.SweepInterval > 0 {
		return s.cfg.SweepInterval
	}
	return defaultSweepInterval
}

// stopAllWait is how long StopAll waits for ends to be confirmed.
func (s *Service) stopAllWait() time.Duration {
	if s.cfg.StopAllWait > 0 {
		return s.cfg.StopAllWait
	}
	return defaultStopAllWait
}

// Callbacks serves Twilio's call status and voicemail detection callbacks. The
// signature is checked against the configured public address before anything
// is read from the store, changed or logged.
type Callbacks struct {
	svc     *Service
	checker *twilio.SignatureChecker
	base    string
}

// NewCallbacks returns the callback handlers for svc. checker is built from
// the Twilio auth token; an empty token refuses every request.
func NewCallbacks(svc *Service, checker *twilio.SignatureChecker) *Callbacks {
	if checker == nil {
		checker = twilio.NewSignatureChecker("")
	}
	return &Callbacks{svc: svc, checker: checker, base: svc.cfg.PublicBaseURL}
}

// Register mounts the status and voicemail detection callbacks on mux. Both
// are POST only.
func (c *Callbacks) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST "+dial.StatusCallbackPath, c.Status)
	mux.HandleFunc("POST "+dial.AmdStatusCallbackPath, c.Amd)
}

// Status handles one call status callback.
func (c *Callbacks) Status(w http.ResponseWriter, r *http.Request) {
	callID, form, ok := c.read(w, r)
	if !ok {
		return
	}
	// Only the fields calling keeps are read: Twilio's number, name and
	// location fields are dropped here and never reach the service.
	cb := StatusCallback{
		CallID:     callID,
		TwilioSID:  form.Get("CallSid"),
		Status:     form.Get("CallStatus"),
		AnsweredBy: form.Get("AnsweredBy"),
		Price:      formValue(form, "Price"),
		PriceUnit:  formValue(form, "PriceUnit"),
	}
	c.answer(w, c.svc.HandleStatusCallback(r.Context(), cb))
}

// Amd handles one voicemail detection callback.
func (c *Callbacks) Amd(w http.ResponseWriter, r *http.Request) {
	callID, form, ok := c.read(w, r)
	if !ok {
		return
	}
	cb := AmdCallback{
		CallID:     callID,
		TwilioSID:  form.Get("CallSid"),
		AnsweredBy: form.Get("AnsweredBy"),
	}
	c.answer(w, c.svc.HandleAmdCallback(r.Context(), cb))
}

// read checks Twilio's signature and returns calling's call id and the posted
// fields. Nothing is read from the store, changed or logged before the
// signature verifies. On any failure the refusal is written and ok is false.
func (c *Callbacks) read(w http.ResponseWriter, r *http.Request) (uuid.UUID, url.Values, bool) {
	signature := r.Header.Get(twilio.SignatureHeader)
	if signature == "" {
		w.WriteHeader(http.StatusForbidden)
		return uuid.Nil, nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCallbackBytes)
	if err := r.ParseForm(); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return uuid.Nil, nil, false
	}
	// The signed address comes from the configured public address: the ingress
	// changes the host and scheme the server sees.
	signedURL := twilio.PublicURL(c.base, r.URL.Path, r.URL.Query())
	if !c.checker.Verify(signedURL, r.PostForm, signature) {
		w.WriteHeader(http.StatusForbidden)
		return uuid.Nil, nil, false
	}
	callID, err := uuid.Parse(r.URL.Query().Get(dial.CallIDQueryParam))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return uuid.Nil, nil, false
	}
	return callID, r.PostForm, true
}

// answer writes the reply for one handled callback. An unknown call or a
// mismatched Twilio id is accepted with nothing changed, so Twilio does not
// retry it; a failure to record is a server error so Twilio retries. A failure
// is logged with its fixed error only, never a callback field.
func (c *Callbacks) answer(w http.ResponseWriter, err error) {
	switch {
	case err == nil, errors.Is(err, ErrUnknownCall), errors.Is(err, ErrSIDMismatch):
		w.WriteHeader(http.StatusNoContent)
	default:
		logging.Get(callbackLogger).Warn("callback failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
	}
}

// formValue returns the named posted field, or nil when it is empty, so an
// unreported value reads as unknown.
func formValue(form url.Values, name string) *string {
	v := strings.TrimSpace(form.Get(name))
	if v == "" {
		return nil
	}
	return &v
}

// Compile-time check that the real store and the real clients satisfy the
// interfaces this package needs.
var (
	_ Store    = (*store.Store)(nil)
	_ Sessions = (*agentsession.Client)(nil)
	_ Calls    = (*twilio.Client)(nil)
)

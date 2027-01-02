// Tests of calling/callend against an in-memory store, a fake session stopper
// and a fake Twilio calls API, plus Twilio signature checks over the callback
// HTTP handlers and one end-to-end path through the in-process fakes in
// calling/fakes. No Twilio account or database is needed.
package callend_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

const (
	callendTestBaseURL   = "https://calling.example"
	callendTestAuthToken = "callend-test-token"
	callendTestIssuer    = "https://sso.example/realms/whale"
	callendTestNumber    = "+447700900123"
	callendTestSID       = "CA00000000000000000000000000000001"
)

var (
	callendTestTester       = store.Identity{Iss: callendTestIssuer, Sub: "tester-01"}
	callendTestOtherTester  = store.Identity{Iss: callendTestIssuer, Sub: "tester-02"}
	callendTestOperator     = store.Identity{Iss: callendTestIssuer, Sub: "operator-01"}
	callendTestStart        = time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	callendTestErrStoreDown = errors.New("store down")
)

func callendTestStrPtr(s string) *string { return &s }

func callendTestOutcomePtr(o store.Outcome) *store.Outcome { return &o }

func callendTestTimePtr(t time.Time) *time.Time { return &t }

// callendTestClock is a movable clock for the service.
type callendTestClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *callendTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *callendTestClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// callendTestStore is an in-memory callend.Store mirroring the real store's
// rules for state moves, charges, open calls, expiry and sweeps.
type callendTestStore struct {
	mu            sync.Mutex
	calls         map[uuid.UUID]*store.TestCall
	charges       map[uuid.UUID]map[store.ChargePart]store.Charge
	entries       map[store.Identity]store.TesterEntry
	stopped       bool
	stopChangedBy *store.Identity
	setStateErr   error
}

func newCallendTestStore() *callendTestStore {
	return &callendTestStore{
		calls:   map[uuid.UUID]*store.TestCall{},
		charges: map[uuid.UUID]map[store.ChargePart]store.Charge{},
		entries: map[store.Identity]store.TesterEntry{},
	}
}

func (s *callendTestStore) seedEntry(who store.Identity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[who] = store.TesterEntry{
		ID:             uuid.New(),
		Tester:         who,
		AgreedAt:       callendTestStart.Add(-24 * time.Hour),
		WordingVersion: "v1",
		AddedBy:        callendTestOperator,
	}
}

func (s *callendTestStore) seed(c store.TestCall) uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	clone := callendTestCloneCall(c)
	s.calls[c.ID] = &clone
	return c.ID
}

func (s *callendTestStore) mustCall(t *testing.T, id uuid.UUID) store.TestCall {
	t.Helper()
	c, err := s.GetTestCall(context.Background(), id)
	if err != nil {
		t.Fatalf("GetTestCall(%s) error = %v, want nil", id, err)
	}
	return c
}

func (s *callendTestStore) chargeOf(id uuid.UUID, part store.ChargePart) (store.Charge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.charges[id][part]
	if !ok {
		return store.Charge{}, false
	}
	return callendTestCloneCharge(ch), true
}

func (s *callendTestStore) chargeCount(id uuid.UUID) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.charges[id])
}

func (s *callendTestStore) entryEnded(who store.Identity) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[who]
	return !ok || e.EndedAt != nil
}

func (s *callendTestStore) stopState() store.StopSwitchState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := store.StopSwitchState{Stopped: s.stopped}
	if s.stopChangedBy != nil {
		by := *s.stopChangedBy
		st.ChangedBy = &by
	}
	return st
}

func (s *callendTestStore) dump() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("calls=%+v charges=%+v entries=%+v", s.calls, s.charges, s.entries)
}

func (s *callendTestStore) GetTestCall(_ context.Context, id uuid.UUID) (store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[id]
	if !ok {
		return store.TestCall{}, store.ErrNotFound
	}
	return callendTestCloneCall(*c), nil
}

func (s *callendTestStore) SetTestCallState(_ context.Context, id uuid.UUID, state store.CallState, at time.Time, outcome *store.Outcome, reason *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setStateErr != nil {
		return s.setStateErr
	}
	c, ok := s.calls[id]
	if !ok {
		return store.ErrNotFound
	}
	if c.State == store.CallStateEnded {
		return store.ErrCallEnded
	}
	c.State = state
	switch state {
	case store.CallStateRinging:
		t := at
		c.RingingAt = &t
	case store.CallStateLive:
		t := at
		c.PickedUpAt = &t
	case store.CallStateEnded:
		t := at
		c.EndedAt = &t
		if outcome != nil {
			o := *outcome
			c.Outcome = &o
		}
		if reason != nil {
			r := *reason
			c.Reason = &r
		} else {
			c.Reason = nil
		}
	}
	return nil
}

func (s *callendTestStore) SetTestCallTwilio(_ context.Context, id uuid.UUID, sid, status *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[id]
	if !ok {
		return store.ErrNotFound
	}
	if sid != nil {
		v := *sid
		c.TwilioCallSID = &v
	}
	if status != nil {
		v := *status
		c.TwilioStatus = &v
	}
	return nil
}

func (s *callendTestStore) SetTestCallSessionClosed(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[id]
	if !ok {
		return store.ErrNotFound
	}
	c.SessionClosed = true
	return nil
}

func (s *callendTestStore) SetTestCallCharge(_ context.Context, c store.Charge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.calls[c.CallID]; !ok {
		return store.ErrNotFound
	}
	parts := s.charges[c.CallID]
	if parts == nil {
		parts = map[store.ChargePart]store.Charge{}
		s.charges[c.CallID] = parts
	}
	if existing, ok := parts[c.Part]; ok && existing.Amount != nil && c.Amount == nil {
		return nil
	}
	parts[c.Part] = callendTestCloneCharge(c)
	return nil
}

func (s *callendTestStore) StopSwitch(_ context.Context) (store.StopSwitchState, error) {
	return s.stopState(), nil
}

func (s *callendTestStore) SetStopSwitch(_ context.Context, stopped bool, by store.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = stopped
	copyBy := by
	s.stopChangedBy = &copyBy
	return nil
}

func (s *callendTestStore) EndTesterEntry(_ context.Context, tester store.Identity, endedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[tester]
	if !ok || entry.EndedAt != nil {
		return store.ErrNotFound
	}
	at := endedAt
	entry.EndedAt = &at
	s.entries[tester] = entry
	return nil
}

func (s *callendTestStore) ListOpenCalls(context.Context) ([]store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.TestCall
	for _, c := range s.calls {
		if callendTestOpenState(c.State) {
			out = append(out, callendTestCloneCall(*c))
		}
	}
	callendTestSortCalls(out)
	return out, nil
}

func (s *callendTestStore) OpenCallForTester(_ context.Context, tester store.Identity) (store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calls {
		if c.ActedFor == tester && callendTestOpenState(c.State) {
			return callendTestCloneCall(*c), nil
		}
	}
	return store.TestCall{}, store.ErrNotFound
}

func (s *callendTestStore) ListExpiredDialledCalls(_ context.Context, now time.Time) ([]store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.TestCall
	for _, c := range s.calls {
		if c.State == store.CallStateEnded || c.DialClaimedAt == nil {
			continue
		}
		expiry := c.RequestedAt.Add(time.Duration(c.RingSeconds+c.MaxSeconds) * time.Second)
		if !expiry.After(now) {
			out = append(out, callendTestCloneCall(*c))
		}
	}
	callendTestSortCalls(out)
	return out, nil
}

func (s *callendTestStore) ListUnclosedSessionCalls(_ context.Context, limit int) ([]store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.TestCall
	for _, c := range s.calls {
		if c.State != store.CallStateEnded || c.SessionClosed || c.WhagentNetSessionID == "" {
			continue
		}
		out = append(out, callendTestCloneCall(*c))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EndedAt == nil || out[j].EndedAt == nil {
			return out[j].EndedAt == nil && out[i].EndedAt != nil
		}
		if !out[i].EndedAt.Equal(*out[j].EndedAt) {
			return out[i].EndedAt.Before(*out[j].EndedAt)
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *callendTestStore) ListDialledCallsAwaitingPrice(_ context.Context, since time.Time, limit int) ([]store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.TestCall
	for _, c := range s.calls {
		if c.TwilioCallSID == nil {
			continue
		}
		if c.EndedAt != nil && c.EndedAt.Before(since) {
			continue
		}
		if ch, ok := s.charges[c.ID][store.ChargePartLine]; ok && ch.Amount != nil {
			continue
		}
		out = append(out, callendTestCloneCall(*c))
	}
	callendTestSortCalls(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func callendTestOpenState(state store.CallState) bool {
	switch state {
	case store.CallStateRequested, store.CallStateDialling, store.CallStateRinging,
		store.CallStateLive, store.CallStateMayStillBeLive:
		return true
	}
	return false
}

func callendTestSortCalls(calls []store.TestCall) {
	sort.Slice(calls, func(i, j int) bool {
		if !calls[i].RequestedAt.Equal(calls[j].RequestedAt) {
			return calls[i].RequestedAt.Before(calls[j].RequestedAt)
		}
		return calls[i].ID.String() < calls[j].ID.String()
	})
}

func callendTestCloneCall(c store.TestCall) store.TestCall {
	for _, p := range []**string{&c.Reason, &c.TwilioCallSID, &c.TwilioStatus} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	for _, p := range []**time.Time{&c.DialClaimedAt, &c.RingingAt, &c.PickedUpAt, &c.EndedAt} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	if c.Outcome != nil {
		o := *c.Outcome
		c.Outcome = &o
	}
	return c
}

func callendTestCloneCharge(c store.Charge) store.Charge {
	for _, p := range []**string{&c.Amount, &c.Currency, &c.Source} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	return c
}

// callendTestSessions is a fake calling/agentsession stop client.
type callendTestSessions struct {
	mu            sync.Mutex
	attempts      []string
	stopped       []string
	failRemaining int
}

func (s *callendTestSessions) StopSession(_ context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts = append(s.attempts, sessionID)
	if s.failRemaining > 0 {
		s.failRemaining--
		return agentsession.ErrStopFailed
	}
	s.stopped = append(s.stopped, sessionID)
	return nil
}

func (s *callendTestSessions) Stopped() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.stopped...)
}

func (s *callendTestSessions) Attempts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.attempts...)
}

// callendTestCalls is a fake calling/twilio end and fetch client.
type callendTestCalls struct {
	mu               sync.Mutex
	endAttempts      []string
	ends             []string
	endErr           error
	endFailRemaining int
	fetchAttempts    []string
	fetchResults     map[string]twilio.Call
	fetchErrs        map[string]error
}

func newCallendTestCalls() *callendTestCalls {
	return &callendTestCalls{
		fetchResults: map[string]twilio.Call{},
		fetchErrs:    map[string]error{},
	}
}

func (c *callendTestCalls) EndCall(_ context.Context, sid string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endAttempts = append(c.endAttempts, sid)
	if c.endFailRemaining > 0 {
		c.endFailRemaining--
		return twilio.ErrRequestFailed
	}
	if c.endErr != nil {
		return c.endErr
	}
	c.ends = append(c.ends, sid)
	return nil
}

func (c *callendTestCalls) FetchCall(_ context.Context, sid string) (twilio.Call, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fetchAttempts = append(c.fetchAttempts, sid)
	if err := c.fetchErrs[sid]; err != nil {
		return twilio.Call{}, err
	}
	if res, ok := c.fetchResults[sid]; ok {
		return res, nil
	}
	return twilio.Call{SID: sid}, nil
}

func (c *callendTestCalls) EndAttempts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.endAttempts...)
}

func (c *callendTestCalls) FetchAttempts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.fetchAttempts...)
}

func (c *callendTestCalls) SetFetchResult(call twilio.Call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fetchResults[call.SID] = call
}

func (c *callendTestCalls) SetFetchErr(sid string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fetchErrs[sid] = err
}

// callendTestCall builds a fully populated call record in state at time at.
func callendTestCall(state store.CallState, at time.Time) store.TestCall {
	c := store.TestCall{
		ID:                  uuid.New(),
		Direction:           "outbound",
		ActedFor:            callendTestTester,
		Payer:               callendTestTester,
		StartedBy:           callendTestOperator,
		WhagentNetSessionID: "ws-call",
		RoundName:           "round-1",
		StartKey:            uuid.NewString(),
		RingSeconds:         30,
		MaxSeconds:          600,
		ReservedSeconds:     630,
		DayUTC:              time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC),
		RequestedAt:         at,
		State:               state,
	}
	if state != store.CallStateRequested {
		c.DialClaimedAt = callendTestTimePtr(at.Add(time.Second))
	}
	switch state {
	case store.CallStateRinging:
		c.RingingAt = callendTestTimePtr(at.Add(5 * time.Second))
	case store.CallStateLive:
		c.RingingAt = callendTestTimePtr(at.Add(5 * time.Second))
		c.PickedUpAt = callendTestTimePtr(at.Add(10 * time.Second))
	case store.CallStateEnded:
		c.EndedAt = callendTestTimePtr(at.Add(20 * time.Second))
		c.Outcome = callendTestOutcomePtr(store.OutcomeCompleted)
	}
	return c
}

// callendTestRig is one service's world.
type callendTestRig struct {
	t        *testing.T
	ctx      context.Context
	store    *callendTestStore
	sessions *callendTestSessions
	calls    *callendTestCalls
	clock    *callendTestClock
	cfg      callend.Config
}

func newCallendTestRig(t *testing.T) *callendTestRig {
	t.Helper()
	return &callendTestRig{
		t:        t,
		ctx:      context.Background(),
		store:    newCallendTestStore(),
		sessions: &callendTestSessions{},
		calls:    newCallendTestCalls(),
		clock:    &callendTestClock{t: callendTestStart},
		cfg: callend.Config{
			PublicBaseURL: callendTestBaseURL,
			StopAllWait:   20 * time.Millisecond,
			SweepInterval: time.Hour,
		},
	}
}

func (r *callendTestRig) service() *callend.Service {
	return callend.New(r.store, r.sessions, r.calls, r.cfg, r.clock.Now)
}

// callendTestSign computes Twilio's signature for signedURL and form.
func callendTestSign(token, signedURL string, form url.Values) string {
	names := make([]string, 0, len(form))
	for name := range form {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(signedURL)
	for _, name := range names {
		for _, value := range form[name] {
			b.WriteString(name)
			b.WriteString(value)
		}
	}
	mac := hmac.New(sha1.New, []byte(token))
	_, _ = mac.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func callendTestSignedURL(path, callID string) string {
	q := url.Values{}
	q.Set(dial.CallIDQueryParam, callID)
	return twilio.PublicURL(callendTestBaseURL, path, q)
}

func callendTestPost(mux *http.ServeMux, path, callID string, form url.Values, signature string) *httptest.ResponseRecorder {
	return callendTestPostRaw(mux, path, callID, form.Encode(), signature)
}

func callendTestPostRaw(mux *http.ServeMux, path, callID, rawBody, signature string) *httptest.ResponseRecorder {
	q := url.Values{}
	q.Set(dial.CallIDQueryParam, callID)
	req := httptest.NewRequest(http.MethodPost, path+"?"+q.Encode(), strings.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if signature != "" {
		req.Header.Set(twilio.SignatureHeader, signature)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func callendTestMux(svc *callend.Service) *http.ServeMux {
	mux := http.NewServeMux()
	callend.NewCallbacks(svc, twilio.NewSignatureChecker(callendTestAuthToken)).Register(mux)
	return mux
}

func callendTestCaptureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestCallbacksRefuseMissingAndWrongSignatureWithoutChangingAnything(t *testing.T) {
	rig := newCallendTestRig(t)
	rig.store.seedEntry(callendTestTester)
	call := callendTestCall(store.CallStateLive, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	svc := rig.service()
	mux := callendTestMux(svc)
	logs := callendTestCaptureLogs(t)

	form := url.Values{
		"CallSid":    {callendTestSID},
		"CallStatus": {"completed"},
		"To":         {callendTestNumber},
	}
	// No signature and a wrong signature are both refused before anything changes.
	if rec := callendTestPost(mux, dial.StatusCallbackPath, id.String(), form, ""); rec.Code != http.StatusForbidden {
		t.Errorf("missing signature status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if rec := callendTestPost(mux, dial.StatusCallbackPath, id.String(), form, "wrong-signature"); rec.Code != http.StatusForbidden {
		t.Errorf("wrong signature status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	amd := url.Values{"CallSid": {callendTestSID}, "AnsweredBy": {"machine_start"}}
	if rec := callendTestPost(mux, dial.AmdStatusCallbackPath, id.String(), amd, "wrong-signature"); rec.Code != http.StatusForbidden {
		t.Errorf("amd wrong signature status = %d, want %d", rec.Code, http.StatusForbidden)
	}

	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateLive || got.Outcome != nil || got.EndedAt != nil {
		t.Errorf("call changed by refused callbacks: state=%q outcome=%v ended=%v", got.State, got.Outcome, got.EndedAt)
	}
	if got.TwilioStatus != nil {
		t.Errorf("TwilioStatus = %v, want nil", *got.TwilioStatus)
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
		t.Errorf("Twilio ends = %v, want none", attempts)
	}
	if attempts := rig.sessions.Attempts(); len(attempts) != 0 {
		t.Errorf("session stops = %v, want none", attempts)
	}
	if n := rig.store.chargeCount(id); n != 0 {
		t.Errorf("charges stored = %d, want 0", n)
	}
	if logs.Len() != 0 {
		t.Errorf("refused callbacks logged %q, want nothing", logs.String())
	}

	// Only POST is accepted on either callback path.
	for _, path := range []string{dial.StatusCallbackPath, dial.AmdStatusCallbackPath} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s status = %d, want %d", path, rec.Code, http.StatusMethodNotAllowed)
		}
	}
}

func TestCallbacksSignatureUsesConfiguredPublicAddress(t *testing.T) {
	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateRinging, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	mux := callendTestMux(rig.service())

	form := url.Values{"CallSid": {callendTestSID}, "CallStatus": {"in-progress"}}
	// A signature over the address the server itself saw (a different host)
	// must be refused: the signed address comes from the configured public base.
	seen := "http://" + "ingress.internal" + dial.StatusCallbackPath + "?call_id=" + id.String()
	if rec := callendTestPost(mux, dial.StatusCallbackPath, id.String(), form,
		callendTestSign(callendTestAuthToken, seen, form)); rec.Code != http.StatusForbidden {
		t.Errorf("signature over ingress host status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if got := rig.store.mustCall(t, id); got.State != store.CallStateRinging {
		t.Errorf("state = %q after refused signature, want %q", got.State, store.CallStateRinging)
	}

	// The signature over the configured public address is accepted.
	signed := callendTestSignedURL(dial.StatusCallbackPath, id.String())
	if rec := callendTestPost(mux, dial.StatusCallbackPath, id.String(), form,
		callendTestSign(callendTestAuthToken, signed, form)); rec.Code != http.StatusNoContent {
		t.Errorf("valid signature status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateLive || got.PickedUpAt == nil {
		t.Errorf("state=%q pickedUp=%v, want live with pick-up time", got.State, got.PickedUpAt)
	}
}

func TestCallbacksDropNumbersAndFieldsCallingDoesNotKeep(t *testing.T) {
	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateDialling, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	mux := callendTestMux(rig.service())
	logs := callendTestCaptureLogs(t)

	form := url.Values{
		"CallSid":           {callendTestSID},
		"CallStatus":        {"ringing"},
		"To":                {callendTestNumber},
		"From":              {"+15550001111"},
		"CallerName":        {"Tester Person"},
		"FromCity":          {"London"},
		"ToCity":            {"Berlin"},
		"PhoneNumber":       {callendTestNumber},
		"CustomRawPayload":  {"{raw json with " + callendTestNumber + "}"},
		"CallDuration":      {"12"},
		"AccountSid":        {"AC-test"},
		"ParentCallSid":     {""},
		"UnrecognizedField": {"whatever"},
	}
	signed := callendTestSignedURL(dial.StatusCallbackPath, id.String())
	if rec := callendTestPost(mux, dial.StatusCallbackPath, id.String(), form,
		callendTestSign(callendTestAuthToken, signed, form)); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}

	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateRinging || got.RingingAt == nil {
		t.Errorf("state=%q ringingAt=%v, want ringing with time", got.State, got.RingingAt)
	}
	dump := rig.store.dump()
	if strings.Contains(dump, callendTestNumber) || strings.Contains(dump, "4477009") {
		t.Errorf("stored state contains the number: %s", dump)
	}
	if strings.Contains(logs.String(), callendTestNumber) {
		t.Errorf("logs contain the number: %q", logs.String())
	}
}

func TestCallbacksUnreadableRequestLogsNoNumber(t *testing.T) {
	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateLive, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	mux := callendTestMux(rig.service())
	logs := callendTestCaptureLogs(t)

	numberBody := "To=" + url.QueryEscape(callendTestNumber) + "&CallSid=" + callendTestSID
	// A body that cannot be parsed is refused with a 400 and logs nothing.
	raw := "To=%zz&CallerName=" + url.QueryEscape(callendTestNumber)
	rec := callendTestPostRaw(mux, dial.StatusCallbackPath, id.String(), raw, "any-signature")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("malformed body status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if strings.Contains(logs.String(), callendTestNumber) || strings.Contains(rec.Body.String(), callendTestNumber) {
		t.Errorf("unreadable callback leaked number: log=%q body=%q", logs.String(), rec.Body.String())
	}

	// A validly signed callback with an unreadable call id is also refused
	// with no log.
	badID := "not-a-call-id"
	signed := callendTestSignedURL(dial.StatusCallbackPath, badID)
	contentTypeBody := numberBody
	parsed, err := url.ParseQuery(contentTypeBody)
	if err != nil {
		t.Fatalf("parse test body: %v", err)
	}
	rec = callendTestPostRaw(mux, dial.StatusCallbackPath, badID, contentTypeBody,
		callendTestSign(callendTestAuthToken, signed, parsed))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unreadable call id status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if strings.Contains(logs.String(), callendTestNumber) {
		t.Errorf("unreadable call id leaked number into log: %q", logs.String())
	}

	// A callback that fails while recording logs only its fixed error, never
	// the posted fields.
	rig.store.setStateErr = callendTestErrStoreDown
	form := url.Values{"CallSid": {callendTestSID}, "CallStatus": {"completed"}, "To": {callendTestNumber}}
	signed = callendTestSignedURL(dial.StatusCallbackPath, id.String())
	rec = callendTestPost(mux, dial.StatusCallbackPath, id.String(), form,
		callendTestSign(callendTestAuthToken, signed, form))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("recording failure status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if !strings.Contains(logs.String(), "callback failed") {
		t.Errorf("log = %q, want a callback failure line", logs.String())
	}
	if strings.Contains(logs.String(), callendTestNumber) || strings.Contains(logs.String(), "4477009") {
		t.Errorf("failed callback logged the number: %q", logs.String())
	}
}

func TestCallbacksUnknownCallAndMismatchedSIDChangeNothing(t *testing.T) {
	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateRinging, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	mux := callendTestMux(rig.service())

	// Unknown calling id is accepted with nothing changed.
	unknownID := uuid.New().String()
	form := url.Values{"CallSid": {callendTestSID}, "CallStatus": {"completed"}}
	signed := callendTestSignedURL(dial.StatusCallbackPath, unknownID)
	if rec := callendTestPost(mux, dial.StatusCallbackPath, unknownID, form,
		callendTestSign(callendTestAuthToken, signed, form)); rec.Code != http.StatusNoContent {
		t.Errorf("unknown call status = %d, want %d", rec.Code, http.StatusNoContent)
	}

	// A callback naming a different Twilio call is accepted with nothing changed.
	mismatch := url.Values{"CallSid": {"CA-different"}, "CallStatus": {"completed"}}
	signed = callendTestSignedURL(dial.StatusCallbackPath, id.String())
	if rec := callendTestPost(mux, dial.StatusCallbackPath, id.String(), mismatch,
		callendTestSign(callendTestAuthToken, signed, mismatch)); rec.Code != http.StatusNoContent {
		t.Errorf("mismatched sid status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateRinging || got.TwilioStatus != nil {
		t.Errorf("mismatched sid changed call: state=%q status=%v", got.State, got.TwilioStatus)
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
		t.Errorf("Twilio ends = %v, want none", attempts)
	}
}

func TestStatusCallbackRecordsRingingOnlyWhenTwilioReportsIt(t *testing.T) {
	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateDialling, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	svc := rig.service()

	if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
		CallID: id, TwilioSID: callendTestSID, Status: "queued",
	}); err != nil {
		t.Fatalf("queued callback error = %v, want nil", err)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateDialling || got.RingingAt != nil {
		t.Errorf("after queued: state=%q ringingAt=%v, want dialling and no ringing", got.State, got.RingingAt)
	}

	ringAt := callendTestStart.Add(5 * time.Second)
	rig.clock.Set(ringAt)
	if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
		CallID: id, TwilioSID: callendTestSID, Status: "ringing",
	}); err != nil {
		t.Fatalf("ringing callback error = %v, want nil", err)
	}
	got = rig.store.mustCall(t, id)
	if got.State != store.CallStateRinging || got.RingingAt == nil || !got.RingingAt.Equal(ringAt) {
		t.Errorf("after ringing: state=%q ringingAt=%v, want ringing at %v", got.State, got.RingingAt, ringAt)
	}

	pickupAt := callendTestStart.Add(10 * time.Second)
	rig.clock.Set(pickupAt)
	if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
		CallID: id, TwilioSID: callendTestSID, Status: "in-progress",
	}); err != nil {
		t.Fatalf("in-progress callback error = %v, want nil", err)
	}
	got = rig.store.mustCall(t, id)
	if got.State != store.CallStateLive || got.PickedUpAt == nil || !got.PickedUpAt.Equal(pickupAt) {
		t.Errorf("after in-progress: state=%q pickedUpAt=%v, want live at %v", got.State, got.PickedUpAt, pickupAt)
	}

	// Repeated and out-of-order live callbacks never move the call back.
	for _, status := range []string{"ringing", "queued", "initiated", "in-progress", "unknown-status"} {
		if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: status,
		}); err != nil {
			t.Fatalf("%s callback error = %v, want nil", status, err)
		}
	}
	got = rig.store.mustCall(t, id)
	if got.State != store.CallStateLive {
		t.Errorf("state = %q after late live callbacks, want %q", got.State, store.CallStateLive)
	}
	if got.RingingAt == nil || !got.RingingAt.Equal(ringAt) {
		t.Errorf("ringingAt = %v, want unchanged %v", got.RingingAt, ringAt)
	}
}

func TestStatusCallbackMapsStatusesToOutcomesAndMaximumLength(t *testing.T) {
	cases := []struct {
		status     string
		wantOut    store.Outcome
		wantReason string
	}{
		{"completed", store.OutcomeCompleted, ""},
		{"no-answer", store.OutcomeNoAnswer, ""},
		{"busy", store.OutcomeDeclined, ""},
		{"canceled", store.OutcomeCancelled, ""},
		{"failed", store.OutcomeFailed, ""},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			rig := newCallendTestRig(t)
			call := callendTestCall(store.CallStateLive, rig.clock.Now())
			call.TwilioCallSID = callendTestStrPtr(callendTestSID)
			call.PickedUpAt = callendTestTimePtr(rig.clock.Now().Add(-30 * time.Second))
			call.WhagentNetSessionID = "ws-status"
			id := rig.store.seed(call)
			svc := rig.service()

			if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
				CallID: id, TwilioSID: callendTestSID, Status: tc.status,
			}); err != nil {
				t.Fatalf("callback error = %v, want nil", err)
			}
			got := rig.store.mustCall(t, id)
			if got.State != store.CallStateEnded || got.EndedAt == nil {
				t.Fatalf("state=%q endedAt=%v, want ended", got.State, got.EndedAt)
			}
			if got.Outcome == nil || *got.Outcome != tc.wantOut {
				t.Errorf("outcome = %v, want %q", got.Outcome, tc.wantOut)
			}
			if tc.wantReason == "" && got.Reason != nil {
				t.Errorf("reason = %q, want nil", *got.Reason)
			}
			if !got.SessionClosed {
				t.Error("session_closed = false, want true")
			}
			if stops := rig.sessions.Stopped(); len(stops) != 1 || stops[0] != "ws-status" {
				t.Errorf("session stops = %v, want [ws-status]", stops)
			}
		})
	}

	t.Run("maximum length reason", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		call.MaxSeconds = 60
		call.PickedUpAt = callendTestTimePtr(rig.clock.Now().Add(-65 * time.Second))
		id := rig.store.seed(call)
		if err := rig.service().HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "completed",
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.Reason == nil || *got.Reason != store.ReasonMaxLength {
			t.Errorf("reason = %v, want %q", got.Reason, store.ReasonMaxLength)
		}
	})

	t.Run("completed before maximum length has no maximum length reason", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		call.MaxSeconds = 60
		call.PickedUpAt = callendTestTimePtr(rig.clock.Now().Add(-30 * time.Second))
		id := rig.store.seed(call)
		if err := rig.service().HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "completed",
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.Reason != nil {
			t.Errorf("reason = %q, want nil", *got.Reason)
		}
		if got.Outcome == nil || *got.Outcome != store.OutcomeCompleted {
			t.Errorf("outcome = %v, want completed", got.Outcome)
		}
	})

	t.Run("late end callback after end changes nothing", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateEnded, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		call.Outcome = callendTestOutcomePtr(store.OutcomeCancelled)
		call.Reason = callendTestStrPtr(store.ReasonStopAll)
		id := rig.store.seed(call)
		if err := rig.service().HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "completed",
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeCancelled {
			t.Errorf("state=%q outcome=%v, want ended cancelled", got.State, got.Outcome)
		}
		if got.Reason == nil || *got.Reason != store.ReasonStopAll {
			t.Errorf("reason = %v, want %q", got.Reason, store.ReasonStopAll)
		}
	})
}

func TestStatusCallbackLateMachineHangsUpVoicemail(t *testing.T) {
	t.Run("machine reported after opening statement ends call at once", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		call.PickedUpAt = callendTestTimePtr(rig.clock.Now().Add(-40 * time.Second))
		call.WhagentNetSessionID = "ws-voicemail"
		id := rig.store.seed(call)
		svc := rig.service()

		if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "in-progress", AnsweredBy: "machine_end_silence",
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeVoicemail {
			t.Errorf("state=%q outcome=%v, want ended voicemail", got.State, got.Outcome)
		}
		if got.Reason != nil {
			t.Errorf("reason = %q, want nil: calling leaves no message", *got.Reason)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 1 || attempts[0] != callendTestSID {
			t.Errorf("Twilio ends = %v, want [%s]", attempts, callendTestSID)
		}
		if !got.SessionClosed {
			t.Error("session_closed = false, want true")
		}
		if stops := rig.sessions.Stopped(); len(stops) != 1 || stops[0] != "ws-voicemail" {
			t.Errorf("session stops = %v, want [ws-voicemail]", stops)
		}
	})

	t.Run("machine in a terminal status records voicemail with no extra hang-up", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		if err := rig.service().HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "completed", AnsweredBy: "fax",
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeVoicemail {
			t.Errorf("state=%q outcome=%v, want ended voicemail", got.State, got.Outcome)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
			t.Errorf("Twilio ends = %v, want none for an ended call", attempts)
		}
	})

	t.Run("amd machine hangs up, unknown and human do not", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateRinging, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		svc := rig.service()

		for _, noResult := range []string{"unknown", "human", ""} {
			if err := svc.HandleAmdCallback(rig.ctx, callend.AmdCallback{
				CallID: id, TwilioSID: callendTestSID, AnsweredBy: noResult,
			}); err != nil {
				t.Fatalf("amd %q error = %v, want nil", noResult, err)
			}
		}
		if got := rig.store.mustCall(t, id); got.State != store.CallStateRinging {
			t.Errorf("state = %q after no-result amd, want ringing", got.State)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
			t.Errorf("Twilio ends = %v, want none", attempts)
		}

		if err := svc.HandleAmdCallback(rig.ctx, callend.AmdCallback{
			CallID: id, TwilioSID: callendTestSID, AnsweredBy: "machine_start",
		}); err != nil {
			t.Fatalf("amd machine error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeVoicemail {
			t.Errorf("state=%q outcome=%v, want ended voicemail", got.State, got.Outcome)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 1 || attempts[0] != callendTestSID {
			t.Errorf("Twilio ends = %v, want [%s]", attempts, callendTestSID)
		}
	})

	t.Run("machine hang-up failure leaves call may still be live", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		rig.calls.endErr = twilio.ErrRequestFailed

		err := rig.service().HandleAmdCallback(rig.ctx, callend.AmdCallback{
			CallID: id, TwilioSID: callendTestSID, AnsweredBy: "machine_end_beep",
		})
		if !errors.Is(err, twilio.ErrRequestFailed) {
			t.Fatalf("error = %v, want %v", err, twilio.ErrRequestFailed)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateMayStillBeLive || got.Outcome != nil {
			t.Errorf("state=%q outcome=%v, want may_still_be_live and no outcome", got.State, got.Outcome)
		}
		if got.SessionClosed {
			t.Error("session_closed = true, want false until confirmed")
		}
	})
}

func TestStatusCallbackStoresChargesPerPartAndUnknownWhenMissing(t *testing.T) {
	t.Run("three parts, line filled once Twilio reports its price", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateDialling, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		svc := rig.service()

		// Before any price is reported, all three parts exist and are unknown.
		if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "in-progress",
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		for _, part := range []store.ChargePart{
			store.ChargePartLine, store.ChargePartConversationRelay, store.ChargePartVoicemailDetect,
		} {
			ch, ok := rig.store.chargeOf(id, part)
			if !ok {
				t.Fatalf("charge part %q missing", part)
			}
			if ch.Amount != nil || ch.Currency != nil || ch.Source != nil {
				t.Errorf("part %q before price = %+v, want unknown (nil amount)", part, ch)
			}
		}

		if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "in-progress",
			Price: callendTestStrPtr("-0.0075"), PriceUnit: callendTestStrPtr("usd"),
		}); err != nil {
			t.Fatalf("priced callback error = %v, want nil", err)
		}
		line, _ := rig.store.chargeOf(id, store.ChargePartLine)
		if line.Amount == nil || *line.Amount != "0.0075" {
			t.Errorf("line amount = %v, want 0.0075", line.Amount)
		}
		if line.Currency == nil || *line.Currency != "USD" {
			t.Errorf("line currency = %v, want USD", line.Currency)
		}
		if line.Source == nil || *line.Source != "twilio" {
			t.Errorf("line source = %v, want twilio", line.Source)
		}
		for _, part := range []store.ChargePart{
			store.ChargePartConversationRelay, store.ChargePartVoicemailDetect,
		} {
			ch, _ := rig.store.chargeOf(id, part)
			if ch.Amount != nil {
				t.Errorf("part %q amount = %q, want unknown", part, *ch.Amount)
			}
		}

		// A later callback without a price never replaces the reported charge.
		if err := svc.HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "in-progress",
		}); err != nil {
			t.Fatalf("repeat callback error = %v, want nil", err)
		}
		line, _ = rig.store.chargeOf(id, store.ChargePartLine)
		if line.Amount == nil || *line.Amount != "0.0075" {
			t.Errorf("line amount after repeat = %v, want 0.0075", line.Amount)
		}
	})

	t.Run("unreadable price stays unknown, never zero", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		if err := rig.service().HandleStatusCallback(rig.ctx, callend.StatusCallback{
			CallID: id, TwilioSID: callendTestSID, Status: "completed",
			Price: callendTestStrPtr("not-a-price"), PriceUnit: callendTestStrPtr("usd"),
		}); err != nil {
			t.Fatalf("callback error = %v, want nil", err)
		}
		line, ok := rig.store.chargeOf(id, store.ChargePartLine)
		if !ok {
			t.Fatal("line charge missing")
		}
		if line.Amount != nil || line.Currency != nil || line.Source != nil {
			t.Errorf("line charge = %+v, want unknown", line)
		}
		if n := rig.store.chargeCount(id); n != 3 {
			t.Errorf("charge parts = %d, want 3", n)
		}
	})
}

func TestEndCallEndsThroughTwilioAndClosesSession(t *testing.T) {
	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateLive, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	call.WhagentNetSessionID = "ws-endcall"
	id := rig.store.seed(call)
	svc := rig.service()

	if err := svc.EndCall(rig.ctx, id, store.ReasonStopAll); err != nil {
		t.Fatalf("EndCall error = %v, want nil", err)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeCancelled {
		t.Errorf("state=%q outcome=%v, want ended cancelled", got.State, got.Outcome)
	}
	if got.Reason == nil || *got.Reason != store.ReasonStopAll {
		t.Errorf("reason = %v, want %q", got.Reason, store.ReasonStopAll)
	}
	if !got.SessionClosed {
		t.Error("session_closed = false, want true")
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) != 1 || attempts[0] != callendTestSID {
		t.Errorf("Twilio ends = %v, want [%s]", attempts, callendTestSID)
	}
	if stops := rig.sessions.Stopped(); len(stops) != 1 || stops[0] != "ws-endcall" {
		t.Errorf("session stops = %v, want [ws-endcall]", stops)
	}
	if n := rig.store.chargeCount(id); n != 3 {
		t.Errorf("charge parts = %d, want 3", n)
	}

	// Ending an already ended call is a no-op.
	if err := svc.EndCall(rig.ctx, id, store.ReasonStopAll); err != nil {
		t.Fatalf("repeat EndCall error = %v, want nil", err)
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) != 1 {
		t.Errorf("Twilio ends after repeat = %v, want still 1", attempts)
	}
}

func TestEndCallFailuresLeaveCallMayStillBeLive(t *testing.T) {
	t.Run("no Twilio id leaves unknown dial result for the sweep", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateDialling, rig.clock.Now())
		id := rig.store.seed(call)
		svc := rig.service()

		err := svc.EndCall(rig.ctx, id, store.ReasonStopAll)
		if !errors.Is(err, callend.ErrNoTwilioSID) {
			t.Fatalf("EndCall error = %v, want %v", err, callend.ErrNoTwilioSID)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateDialling {
			t.Errorf("state = %q, want %q (left open for the sweep)", got.State, store.CallStateDialling)
		}
		if got.Outcome != nil || got.EndedAt != nil {
			t.Errorf("ended=%v outcome=%v, want still open with no outcome", got.EndedAt, got.Outcome)
		}
	})

	t.Run("Twilio end failure leaves call may still be live", func(t *testing.T) {
		rig := newCallendTestRig(t)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		rig.calls.endErr = twilio.ErrRequestFailed

		err := rig.service().EndCall(rig.ctx, id, store.ReasonStopAll)
		if !errors.Is(err, twilio.ErrRequestFailed) {
			t.Fatalf("EndCall error = %v, want %v", err, twilio.ErrRequestFailed)
		}
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateMayStillBeLive || got.Outcome != nil {
			t.Errorf("state=%q outcome=%v, want may_still_be_live and no outcome", got.State, got.Outcome)
		}
		if got.SessionClosed {
			t.Error("session_closed = true, want false")
		}
	})

	t.Run("unknown call id is refused", func(t *testing.T) {
		rig := newCallendTestRig(t)
		if err := rig.service().EndCall(rig.ctx, uuid.New(), store.ReasonStopAll); !errors.Is(err, callend.ErrUnknownCall) {
			t.Errorf("EndCall error = %v, want %v", err, callend.ErrUnknownCall)
		}
	})
}

func TestEndCallThroughFakeTwilioAndFakeWhagentNet(t *testing.T) {
	twilioSrv := fakes.NewTwilio()
	t.Cleanup(twilioSrv.Close)
	twilioClient := twilio.New(twilio.Config{
		BaseURL:    twilioSrv.URL(),
		AccountSID: "AC-test",
		AuthToken:  "token",
	}, nil)

	ctx := context.Background()
	created, err := twilioClient.CreateCall(ctx, twilio.CreateCallInput{
		To:                  callendTestNumber,
		From:                "+15550001111",
		URL:                 callendTestBaseURL + "/twiml",
		TimeLimitSeconds:    600,
		TimeoutSeconds:      30,
		MachineDetection:    "Enable",
		AsyncAmdTimeoutSecs: 30,
	})
	if err != nil {
		t.Fatalf("CreateCall error = %v, want nil", err)
	}

	whagent, err := fakes.NewWhagentNet()
	if err != nil {
		t.Fatalf("start fake whagent-net: %v", err)
	}
	t.Cleanup(whagent.Close)
	conn, err := grpc.NewClient(whagent.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc client: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sessions := agentsession.New(conn)

	rig := newCallendTestRig(t)
	call := callendTestCall(store.CallStateLive, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(created.SID)
	call.WhagentNetSessionID = "ws-fake"
	id := rig.store.seed(call)
	svc := callend.New(rig.store, sessions, twilioClient, rig.cfg, rig.clock.Now)

	if err := svc.EndCall(rig.ctx, id, store.ReasonStopAll); err != nil {
		t.Fatalf("EndCall error = %v, want nil", err)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeCancelled {
		t.Errorf("state=%q outcome=%v, want ended cancelled", got.State, got.Outcome)
	}
	if !got.SessionClosed {
		t.Error("session_closed = false, want true")
	}

	sawEnd := false
	for _, req := range twilioSrv.Requests() {
		if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/Calls/"+created.SID+".json") &&
			req.Form.Get("Status") == "completed" {
			sawEnd = true
		}
	}
	if !sawEnd {
		t.Errorf("fake Twilio requests did not include the end for %s: %+v", created.SID, twilioSrv.Requests())
	}
	stops := whagent.Stopped()
	if len(stops) != 1 || stops[0].GetSessionId() != "ws-fake" {
		t.Errorf("fake whagent-net stops = %v, want [ws-fake]", stops)
	}
}

func TestStopAllEndsOpenDialledCallsAndTurnsSwitchOn(t *testing.T) {
	rig := newCallendTestRig(t)
	now := rig.clock.Now()

	ringing := callendTestCall(store.CallStateRinging, now)
	ringing.TwilioCallSID = callendTestStrPtr(callendTestSID + "-ringing")
	ringing.WhagentNetSessionID = "ws-ringing"
	ringingID := rig.store.seed(ringing)

	live := callendTestCall(store.CallStateLive, now)
	live.TwilioCallSID = callendTestStrPtr(callendTestSID + "-live")
	live.WhagentNetSessionID = "ws-live"
	liveID := rig.store.seed(live)

	dialling := callendTestCall(store.CallStateDialling, now)
	dialling.TwilioCallSID = callendTestStrPtr(callendTestSID + "-dialling")
	dialling.WhagentNetSessionID = "ws-dialling"
	diallingID := rig.store.seed(dialling)

	lost := callendTestCall(store.CallStateMayStillBeLive, now)
	lost.TwilioCallSID = callendTestStrPtr(callendTestSID + "-lost")
	lost.WhagentNetSessionID = "ws-lost"
	lostID := rig.store.seed(lost)

	requested := callendTestCall(store.CallStateRequested, now)
	requestedID := rig.store.seed(requested)

	ended := callendTestCall(store.CallStateEnded, now)
	endedID := rig.store.seed(ended)

	svc := rig.service()
	result, err := svc.StopAll(rig.ctx, callendTestOperator)
	if err != nil {
		t.Fatalf("StopAll error = %v, want nil", err)
	}
	if len(result.Unconfirmed) != 0 {
		t.Errorf("Unconfirmed = %v, want none", result.Unconfirmed)
	}

	st := rig.store.stopState()
	if !st.Stopped {
		t.Error("stop switch = off, want on")
	}
	if st.ChangedBy == nil || *st.ChangedBy != callendTestOperator {
		t.Errorf("stop changed by = %v, want %v", st.ChangedBy, callendTestOperator)
	}

	for name, id := range map[string]uuid.UUID{
		"ringing": ringingID, "live": liveID, "dialling": diallingID, "lost connection": lostID,
	} {
		got := rig.store.mustCall(t, id)
		if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeCancelled {
			t.Errorf("%s: state=%q outcome=%v, want ended cancelled", name, got.State, got.Outcome)
		}
		if got.Reason == nil || *got.Reason != store.ReasonStopAll {
			t.Errorf("%s: reason = %v, want %q", name, got.Reason, store.ReasonStopAll)
		}
		if !got.SessionClosed {
			t.Errorf("%s: session_closed = false, want true", name)
		}
	}

	if got := rig.store.mustCall(t, requestedID); got.State != store.CallStateRequested {
		t.Errorf("never-dialled call state = %q, want requested (untouched)", got.State)
	}
	if got := rig.store.mustCall(t, endedID); got.Outcome == nil || *got.Outcome != store.OutcomeCompleted {
		t.Errorf("already-ended call outcome = %v, want completed (untouched)", got.Outcome)
	}
	if got := len(rig.calls.EndAttempts()); got != 4 {
		t.Errorf("Twilio end attempts = %d, want 4", got)
	}
}

func TestStopAllListsUnconfirmedCallsIncludingUnknownDialResult(t *testing.T) {
	rig := newCallendTestRig(t)
	now := rig.clock.Now()

	failing := callendTestCall(store.CallStateLive, now)
	failing.TwilioCallSID = callendTestStrPtr(callendTestSID + "-failing")
	failingID := rig.store.seed(failing)

	dialling := callendTestCall(store.CallStateDialling, now.Add(time.Second))
	diallingID := rig.store.seed(dialling) // no Twilio id: dial result unknown

	rig.calls.endErr = twilio.ErrRequestFailed
	svc := rig.service()
	result, err := svc.StopAll(rig.ctx, callendTestOperator)
	if err != nil {
		t.Fatalf("StopAll error = %v, want nil", err)
	}
	if len(result.Unconfirmed) != 2 {
		t.Fatalf("Unconfirmed = %v, want both %s and %s", result.Unconfirmed, failingID, diallingID)
	}
	got := map[uuid.UUID]bool{}
	for _, id := range result.Unconfirmed {
		got[id] = true
	}
	if !got[failingID] || !got[diallingID] {
		t.Errorf("Unconfirmed = %v, want %s and %s", result.Unconfirmed, failingID, diallingID)
	}
	if !rig.store.stopState().Stopped {
		t.Error("stop switch = off, want on")
	}
	if c := rig.store.mustCall(t, failingID); c.State != store.CallStateMayStillBeLive {
		t.Errorf("failing call state = %q, want may_still_be_live", c.State)
	}
	if c := rig.store.mustCall(t, diallingID); c.State != store.CallStateDialling {
		t.Errorf("unknown dial call state = %q, want still dialling until its full time passes", c.State)
	}
}

func TestStopAllRetriesUntilEndConfirmed(t *testing.T) {
	rig := newCallendTestRig(t)
	rig.cfg.StopAllWait = 300 * time.Millisecond
	call := callendTestCall(store.CallStateRinging, rig.clock.Now())
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	id := rig.store.seed(call)
	rig.calls.endFailRemaining = 1

	result, err := rig.service().StopAll(rig.ctx, callendTestOperator)
	if err != nil {
		t.Fatalf("StopAll error = %v, want nil", err)
	}
	if len(result.Unconfirmed) != 0 {
		t.Errorf("Unconfirmed = %v, want none after a retry", result.Unconfirmed)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeCancelled {
		t.Errorf("state=%q outcome=%v, want ended cancelled", got.State, got.Outcome)
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) < 2 {
		t.Errorf("Twilio end attempts = %v, want at least 2", attempts)
	}
}

func TestEndTester(t *testing.T) {
	t.Run("ends entry and a dialling or ringing call", func(t *testing.T) {
		for _, state := range []store.CallState{store.CallStateDialling, store.CallStateRinging} {
			rig := newCallendTestRig(t)
			rig.store.seedEntry(callendTestTester)
			call := callendTestCall(state, rig.clock.Now())
			call.TwilioCallSID = callendTestStrPtr(callendTestSID)
			id := rig.store.seed(call)

			if err := rig.service().EndTester(rig.ctx, callendTestTester); err != nil {
				t.Fatalf("%s: EndTester error = %v, want nil", state, err)
			}
			if !rig.store.entryEnded(callendTestTester) {
				t.Errorf("%s: tester entry still current, want ended", state)
			}
			got := rig.store.mustCall(t, id)
			if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeCancelled {
				t.Errorf("%s: state=%q outcome=%v, want ended cancelled", state, got.State, got.Outcome)
			}
			if got.Reason == nil || *got.Reason != store.ReasonTesterRemoved {
				t.Errorf("%s: reason = %v, want %q", state, got.Reason, store.ReasonTesterRemoved)
			}
			if attempts := rig.calls.EndAttempts(); len(attempts) != 1 || attempts[0] != callendTestSID {
				t.Errorf("%s: Twilio ends = %v, want [%s]", state, attempts, callendTestSID)
			}
		}
	})

	t.Run("does not end a live call", func(t *testing.T) {
		rig := newCallendTestRig(t)
		rig.store.seedEntry(callendTestTester)
		call := callendTestCall(store.CallStateLive, rig.clock.Now())
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)

		if err := rig.service().EndTester(rig.ctx, callendTestTester); err != nil {
			t.Fatalf("EndTester error = %v, want nil", err)
		}
		if !rig.store.entryEnded(callendTestTester) {
			t.Error("tester entry still current, want ended")
		}
		if got := rig.store.mustCall(t, id); got.State != store.CallStateLive {
			t.Errorf("live call state = %q, want live (not ended)", got.State)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
			t.Errorf("Twilio ends = %v, want none", attempts)
		}
	})

	t.Run("dialling call with no Twilio id is left for the dialling step", func(t *testing.T) {
		rig := newCallendTestRig(t)
		rig.store.seedEntry(callendTestTester)
		call := callendTestCall(store.CallStateDialling, rig.clock.Now())
		id := rig.store.seed(call)

		if err := rig.service().EndTester(rig.ctx, callendTestTester); err != nil {
			t.Fatalf("EndTester error = %v, want nil", err)
		}
		if !rig.store.entryEnded(callendTestTester) {
			t.Error("tester entry still current, want ended")
		}
		if got := rig.store.mustCall(t, id); got.State != store.CallStateDialling {
			t.Errorf("call state = %q, want dialling for the dialling step to end", got.State)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
			t.Errorf("Twilio ends = %v, want none", attempts)
		}
	})

	t.Run("tester with no open call ends only the entry", func(t *testing.T) {
		rig := newCallendTestRig(t)
		rig.store.seedEntry(callendTestTester)
		other := callendTestCall(store.CallStateLive, rig.clock.Now())
		other.ActedFor = callendTestOtherTester
		other.Payer = callendTestOtherTester
		other.TwilioCallSID = callendTestStrPtr(callendTestSID)
		otherID := rig.store.seed(other)

		if err := rig.service().EndTester(rig.ctx, callendTestTester); err != nil {
			t.Fatalf("EndTester error = %v, want nil", err)
		}
		if !rig.store.entryEnded(callendTestTester) {
			t.Error("tester entry still current, want ended")
		}
		if got := rig.store.mustCall(t, otherID); got.State != store.CallStateLive {
			t.Errorf("other tester's call state = %q, want live", got.State)
		}
		if attempts := rig.calls.EndAttempts(); len(attempts) != 0 {
			t.Errorf("Twilio ends = %v, want none", attempts)
		}
	})

	t.Run("missing tester entry reports store not found", func(t *testing.T) {
		rig := newCallendTestRig(t)
		if err := rig.service().EndTester(rig.ctx, callendTestTester); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("EndTester error = %v, want %v", err, store.ErrNotFound)
		}
	})
}

func TestSweepEndsLostCallbackAsUnknownOnlyAfterFullTime(t *testing.T) {
	rig := newCallendTestRig(t)
	now := rig.clock.Now()
	call := callendTestCall(store.CallStateDialling, now)
	call.RingSeconds = 30
	call.MaxSeconds = 600
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	call.WhagentNetSessionID = "ws-lost-callback"
	id := rig.store.seed(call)
	rig.calls.SetFetchResult(twilio.Call{SID: callendTestSID, Status: "ringing"})
	svc := rig.service()

	// One second before ring time plus maximum length, the call is still open.
	rig.clock.Set(now.Add(629 * time.Second))
	if err := svc.Sweep(rig.ctx); err != nil {
		t.Fatalf("early Sweep error = %v, want nil", err)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateDialling || got.EndedAt != nil {
		t.Fatalf("early sweep ended the call: state=%q endedAt=%v", got.State, got.EndedAt)
	}
	if got.Outcome != nil {
		t.Errorf("outcome = %v before end, want nil", got.Outcome)
	}

	// Once ring time plus maximum length has passed, the sweep ends it with
	// unknown outcome because Twilio reported no end.
	rig.clock.Set(now.Add(630 * time.Second))
	if err := svc.Sweep(rig.ctx); err != nil {
		t.Fatalf("Sweep error = %v, want nil", err)
	}
	got = rig.store.mustCall(t, id)
	if got.State != store.CallStateEnded || got.EndedAt == nil {
		t.Fatalf("state=%q endedAt=%v, want ended after full time", got.State, got.EndedAt)
	}
	if got.Outcome == nil || *got.Outcome != store.OutcomeUnknown {
		t.Errorf("outcome = %v, want %q", got.Outcome, store.OutcomeUnknown)
	}
	if got.Reason == nil || *got.Reason != store.ReasonMaxLength {
		t.Errorf("reason = %v, want %q", got.Reason, store.ReasonMaxLength)
	}
	if !got.SessionClosed {
		t.Error("session_closed = false, want true")
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) != 1 || attempts[0] != callendTestSID {
		t.Errorf("Twilio hurrying ends = %v, want [%s]", attempts, callendTestSID)
	}
}

func TestSweepEndsExpiredCallsFromFetchedStatus(t *testing.T) {
	t.Run("completed at the limit records maximum length", func(t *testing.T) {
		rig := newCallendTestRig(t)
		now := rig.clock.Now()
		call := callendTestCall(store.CallStateLive, now)
		call.MaxSeconds = 60
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		call.PickedUpAt = callendTestTimePtr(now.Add(10 * time.Second))
		id := rig.store.seed(call)
		rig.calls.SetFetchResult(twilio.Call{SID: callendTestSID, Status: "completed"})
		rig.clock.Set(now.Add(630 * time.Second))

		if err := rig.service().Sweep(rig.ctx); err != nil {
			t.Fatalf("Sweep error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.Outcome == nil || *got.Outcome != store.OutcomeCompleted {
			t.Errorf("outcome = %v, want completed", got.Outcome)
		}
		if got.Reason == nil || *got.Reason != store.ReasonMaxLength {
			t.Errorf("reason = %v, want %q", got.Reason, store.ReasonMaxLength)
		}
	})

	t.Run("completed before the limit has no reason", func(t *testing.T) {
		rig := newCallendTestRig(t)
		now := rig.clock.Now()
		call := callendTestCall(store.CallStateLive, now)
		call.MaxSeconds = 600
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		call.PickedUpAt = callendTestTimePtr(now.Add(100 * time.Second))
		id := rig.store.seed(call)
		rig.calls.SetFetchResult(twilio.Call{SID: callendTestSID, Status: "completed"})
		rig.clock.Set(now.Add(630 * time.Second))

		if err := rig.service().Sweep(rig.ctx); err != nil {
			t.Fatalf("Sweep error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.Outcome == nil || *got.Outcome != store.OutcomeCompleted {
			t.Errorf("outcome = %v, want completed", got.Outcome)
		}
		if got.Reason != nil {
			t.Errorf("reason = %q, want nil", *got.Reason)
		}
	})

	t.Run("fetched machine result records voicemail", func(t *testing.T) {
		rig := newCallendTestRig(t)
		now := rig.clock.Now()
		call := callendTestCall(store.CallStateLive, now)
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		rig.calls.SetFetchResult(twilio.Call{SID: callendTestSID, Status: "completed", AnsweredBy: "machine_end_beep"})
		rig.clock.Set(now.Add(630 * time.Second))

		if err := rig.service().Sweep(rig.ctx); err != nil {
			t.Fatalf("Sweep error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.Outcome == nil || *got.Outcome != store.OutcomeVoicemail {
			t.Errorf("outcome = %v, want voicemail", got.Outcome)
		}
	})

	t.Run("fetch failure still ends with unknown outcome", func(t *testing.T) {
		rig := newCallendTestRig(t)
		now := rig.clock.Now()
		call := callendTestCall(store.CallStateMayStillBeLive, now)
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		rig.calls.SetFetchErr(callendTestSID, twilio.ErrRequestFailed)
		rig.clock.Set(now.Add(630 * time.Second))

		if err := rig.service().Sweep(rig.ctx); err != nil {
			t.Fatalf("Sweep error = %v, want nil", err)
		}
		got := rig.store.mustCall(t, id)
		if got.Outcome == nil || *got.Outcome != store.OutcomeUnknown {
			t.Errorf("outcome = %v, want unknown", got.Outcome)
		}
		if got.Reason == nil || *got.Reason != store.ReasonMaxLength {
			t.Errorf("reason = %v, want %q", got.Reason, store.ReasonMaxLength)
		}
	})
}

func TestSweepRetriesClosingSessions(t *testing.T) {
	rig := newCallendTestRig(t)
	now := rig.clock.Now()
	call := callendTestCall(store.CallStateEnded, now)
	call.WhagentNetSessionID = "ws-unclosed"
	call.SessionClosed = false
	id := rig.store.seed(call)
	rig.sessions.failRemaining = 1
	svc := rig.service()

	if err := svc.Sweep(rig.ctx); err != nil {
		t.Fatalf("first Sweep error = %v, want nil", err)
	}
	if got := rig.store.mustCall(t, id); got.SessionClosed {
		t.Error("session_closed = true after a failed stop, want false")
	}
	if err := svc.Sweep(rig.ctx); err != nil {
		t.Fatalf("second Sweep error = %v, want nil", err)
	}
	if got := rig.store.mustCall(t, id); !got.SessionClosed {
		t.Error("session_closed = false after a confirmed retry, want true")
	}
	if attempts := rig.sessions.Attempts(); len(attempts) != 2 {
		t.Errorf("session stop attempts = %v, want 2", attempts)
	}
	if stops := rig.sessions.Stopped(); len(stops) != 1 || stops[0] != "ws-unclosed" {
		t.Errorf("session stops = %v, want [ws-unclosed]", stops)
	}
}

func TestSweepFetchesLatePricesAndKeepsUnknownWhenNeverPriced(t *testing.T) {
	t.Run("late price fills only the line charge", func(t *testing.T) {
		rig := newCallendTestRig(t)
		now := rig.clock.Now()
		call := callendTestCall(store.CallStateEnded, now)
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		rig.calls.SetFetchResult(twilio.Call{
			SID: callendTestSID, Status: "completed",
			Price: callendTestStrPtr("-0.025"), PriceUnit: callendTestStrPtr("usd"),
		})
		svc := rig.service()

		if err := svc.Sweep(rig.ctx); err != nil {
			t.Fatalf("Sweep error = %v, want nil", err)
		}
		line, ok := rig.store.chargeOf(id, store.ChargePartLine)
		if !ok || line.Amount == nil || *line.Amount != "0.025" {
			t.Errorf("line charge = %+v, want amount 0.025", line)
		}
		if line.Currency == nil || *line.Currency != "USD" || line.Source == nil || *line.Source != "twilio" {
			t.Errorf("line charge currency/source = %v/%v, want USD/twilio", line.Currency, line.Source)
		}
		for _, part := range []store.ChargePart{
			store.ChargePartConversationRelay, store.ChargePartVoicemailDetect,
		} {
			ch, ok := rig.store.chargeOf(id, part)
			if !ok || ch.Amount != nil {
				t.Errorf("part %q = %+v, want unknown", part, ch)
			}
		}

		// A later sweep does not ask Twilio again for an already priced line.
		before := len(rig.calls.FetchAttempts())
		if err := svc.Sweep(rig.ctx); err != nil {
			t.Fatalf("second Sweep error = %v, want nil", err)
		}
		if got := len(rig.calls.FetchAttempts()); got != before {
			t.Errorf("fetch attempts grew from %d to %d after pricing", before, got)
		}
	})

	t.Run("call that is never priced stays unknown, never zero", func(t *testing.T) {
		rig := newCallendTestRig(t)
		now := rig.clock.Now()
		call := callendTestCall(store.CallStateEnded, now)
		call.TwilioCallSID = callendTestStrPtr(callendTestSID)
		id := rig.store.seed(call)
		rig.calls.SetFetchResult(twilio.Call{SID: callendTestSID, Status: "completed"})
		svc := rig.service()

		for i := 0; i < 2; i++ {
			if err := svc.Sweep(rig.ctx); err != nil {
				t.Fatalf("Sweep %d error = %v, want nil", i+1, err)
			}
			for _, part := range []store.ChargePart{
				store.ChargePartLine, store.ChargePartConversationRelay, store.ChargePartVoicemailDetect,
			} {
				ch, ok := rig.store.chargeOf(id, part)
				if !ok {
					t.Fatalf("charge part %q missing after sweep %d", part, i+1)
				}
				if ch.Amount != nil {
					t.Errorf("part %q amount = %q, want unknown (never zero)", part, *ch.Amount)
				}
			}
		}
		if attempts := rig.calls.FetchAttempts(); len(attempts) != 2 {
			t.Errorf("fetch attempts = %d, want 2 (retried each sweep)", len(attempts))
		}
	})
}

func TestSweepIsSafeWithTwoReplicas(t *testing.T) {
	rig := newCallendTestRig(t)
	now := rig.clock.Now()
	call := callendTestCall(store.CallStateDialling, now)
	call.TwilioCallSID = callendTestStrPtr(callendTestSID)
	call.WhagentNetSessionID = "ws-two"
	id := rig.store.seed(call)
	rig.calls.SetFetchErr(callendTestSID, twilio.ErrRequestFailed)
	rig.clock.Set(now.Add(630 * time.Second))

	replicaOne := rig.service()
	replicaTwo := rig.service()
	if err := replicaOne.Sweep(rig.ctx); err != nil {
		t.Fatalf("first replica Sweep error = %v, want nil", err)
	}
	if err := replicaTwo.Sweep(rig.ctx); err != nil {
		t.Fatalf("second replica Sweep error = %v, want nil", err)
	}
	got := rig.store.mustCall(t, id)
	if got.State != store.CallStateEnded || got.Outcome == nil || *got.Outcome != store.OutcomeUnknown {
		t.Errorf("state=%q outcome=%v, want ended unknown", got.State, got.Outcome)
	}
	if !got.SessionClosed {
		t.Error("session_closed = false, want true")
	}
	if attempts := rig.calls.EndAttempts(); len(attempts) != 1 {
		t.Errorf("Twilio end attempts = %d, want 1 across both replicas", len(attempts))
	}
	if attempts := rig.sessions.Attempts(); len(attempts) != 1 {
		t.Errorf("session stop attempts = %d, want 1 across both replicas", len(attempts))
	}
}

func TestRunSweepRunsAtStartAndStopsOnCancel(t *testing.T) {
	rig := newCallendTestRig(t)
	now := rig.clock.Now()
	call := callendTestCall(store.CallStateDialling, now)
	rig.clock.Set(now.Add(630 * time.Second))
	id := rig.store.seed(call)

	ctx, cancel := context.WithCancel(rig.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		rig.service().RunSweep(ctx)
	}()
	defer cancel()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := rig.store.mustCall(t, id); got.State == store.CallStateEnded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RunSweep did not sweep at start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunSweep did not return after cancel")
	}
}

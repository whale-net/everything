// Tests of dial.Service.StartTestCall against a fake store, fake whagent-net
// and fake Twilio. No Twilio account is needed: Twilio and whagent-net are
// the in-process fakes in calling/fakes, behind the real clients.
package dial_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	dialTestIssuer       = "https://sso.example/realms/whale"
	dialTestAgentID      = "agent-phone-test"
	dialTestFromNumber   = "+15550001111"
	dialTestTesterNumber = "+447700900123"
	dialTestRingSeconds  = 30
	dialTestMaxSeconds   = 600
	dialTestCallbackBase = "https://calling.example"
	dialTestTwimlURL     = "https://calling.example/twiml"
)

var (
	dialTestTester      = store.Identity{Iss: dialTestIssuer, Sub: "tester-01"}
	dialTestOtherTester = store.Identity{Iss: dialTestIssuer, Sub: "tester-02"}
	dialTestOperator    = store.Identity{Iss: dialTestIssuer, Sub: "operator-01"}
	dialTestNow         = time.Date(2027, 1, 2, 9, 10, 0, 0, time.UTC)
)

// dialTestStore is an in-memory store.Store that mirrors the real store's
// admission, session-id, dial-claim and state rules closely enough for the
// dial path, and can be changed while a dial is in flight.
type dialTestStore struct {
	mu         sync.Mutex
	calls      map[uuid.UUID]*store.TestCall
	byStartKey map[string]uuid.UUID
	entries    map[store.Identity]store.TesterEntry
	stopped    bool
	// afterClaim runs after a dial claim succeeds, outside the lock.
	afterClaim func()
}

func newDialTestStore() *dialTestStore {
	return &dialTestStore{
		calls:      map[uuid.UUID]*store.TestCall{},
		byStartKey: map[string]uuid.UUID{},
		entries:    map[store.Identity]store.TesterEntry{},
	}
}

func (f *dialTestStore) addTesterEntry(who store.Identity) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[who] = store.TesterEntry{
		ID:             uuid.New(),
		Tester:         who,
		AgreedAt:       dialTestNow.Add(-24 * time.Hour),
		WordingVersion: "v1",
		AddedBy:        dialTestOperator,
	}
}

func (f *dialTestStore) endTesterEntry(who store.Identity) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.entries[who]
	if !ok {
		return
	}
	ended := dialTestNow
	entry.EndedAt = &ended
	f.entries[who] = entry
}

func (f *dialTestStore) setStopped(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = on
}

func (f *dialTestStore) setAfterClaim(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.afterClaim = fn
}

func (f *dialTestStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// seedCall inserts a call row directly, for admission cases the dial path
// never creates itself.
func (f *dialTestStore) seedCall(who store.Identity, state store.CallState, startKey string, reserved int) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	day := time.Date(dialTestNow.Year(), dialTestNow.Month(), dialTestNow.Day(), 0, 0, 0, 0, time.UTC)
	c := &store.TestCall{
		ID:                  id,
		Direction:           "outbound",
		ActedFor:            who,
		Payer:               who,
		StartedBy:           dialTestOperator,
		WhagentNetSessionID: "ws-seeded",
		RoundName:           "round-0",
		StartKey:            startKey,
		RingSeconds:         dialTestRingSeconds,
		MaxSeconds:          dialTestMaxSeconds,
		ReservedSeconds:     reserved,
		DayUTC:              day,
		RequestedAt:         dialTestNow,
		State:               state,
	}
	if state == store.CallStateEnded {
		ended := dialTestNow.Add(-time.Minute)
		outcome := store.OutcomeCompleted
		reason := "seeded"
		c.EndedAt = &ended
		c.Outcome = &outcome
		c.Reason = &reason
	}
	f.calls[id] = c
	f.byStartKey[startKey] = id
	return id
}

func (f *dialTestStore) AdmitTestCall(_ context.Context, in store.AdmitTestCallInput) (store.TestCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in.Limits.MaxCalls <= 0 || in.Limits.MaxReservedSeconds <= 0 {
		return store.TestCall{}, store.ErrLimitNotSet
	}
	if in.RingSeconds <= 0 || in.MaxSeconds < 1 || in.MaxSeconds > 600 {
		return store.TestCall{}, store.ErrInvalidTiming
	}
	if id, ok := f.byStartKey[in.StartKey]; ok {
		existing := f.calls[id]
		if existing.ActedFor != in.Tester {
			return store.TestCall{}, store.ErrStartKeyUsed
		}
		return dialTestClone(*existing), nil
	}
	if f.stopped {
		return store.TestCall{}, store.ErrCallingStopped
	}
	if !f.hasCurrentEntryLocked(in.Tester) {
		return store.TestCall{}, store.ErrNoTesterEntry
	}
	for _, c := range f.calls {
		if c.ActedFor == in.Tester && c.State != store.CallStateEnded {
			return store.TestCall{}, store.ErrTesterHasOpenCall
		}
	}
	day := in.RequestedAt.UTC().Truncate(24 * time.Hour)
	todayCalls, todayReserved := 0, 0
	for _, c := range f.calls {
		if c.DayUTC.Equal(day) {
			todayCalls++
			todayReserved += c.ReservedSeconds
		}
	}
	if todayCalls+1 > in.Limits.MaxCalls {
		return store.TestCall{}, store.ErrDailyCallLimit
	}
	if todayReserved+in.RingSeconds+in.MaxSeconds > in.Limits.MaxReservedSeconds {
		return store.TestCall{}, store.ErrDailyMinuteLimit
	}
	created := &store.TestCall{
		ID:                  in.ID,
		Direction:           in.Direction,
		ActedFor:            in.Tester,
		Payer:               in.Tester,
		StartedBy:           in.StartedBy,
		WhagentNetSessionID: in.WhagentNetSessionID,
		RoundName:           in.RoundName,
		StartKey:            in.StartKey,
		RingSeconds:         in.RingSeconds,
		MaxSeconds:          in.MaxSeconds,
		ReservedSeconds:     in.RingSeconds + in.MaxSeconds,
		DayUTC:              day,
		RequestedAt:         in.RequestedAt,
		State:               store.CallStateRequested,
	}
	f.calls[in.ID] = created
	f.byStartKey[in.StartKey] = in.ID
	return dialTestClone(*created), nil
}

func (f *dialTestStore) hasCurrentEntryLocked(who store.Identity) bool {
	entry, ok := f.entries[who]
	return ok && entry.EndedAt == nil
}

func (f *dialTestStore) GetTestCall(_ context.Context, id uuid.UUID) (store.TestCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.calls[id]
	if !ok {
		return store.TestCall{}, store.ErrNotFound
	}
	return dialTestClone(*c), nil
}

func (f *dialTestStore) SetSessionID(_ context.Context, callID uuid.UUID, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sessionID == "" {
		return store.ErrSessionIDEmpty
	}
	c, ok := f.calls[callID]
	if !ok {
		return store.ErrNotFound
	}
	switch {
	case c.DialClaimedAt != nil:
		return store.ErrSessionIDAfterDial
	case c.WhagentNetSessionID == sessionID:
		return nil
	case c.WhagentNetSessionID != "":
		return store.ErrSessionIDAlreadySet
	}
	c.WhagentNetSessionID = sessionID
	return nil
}

func (f *dialTestStore) ClaimTestCallDial(_ context.Context, id uuid.UUID, at time.Time) (bool, error) {
	f.mu.Lock()
	c, ok := f.calls[id]
	if !ok {
		f.mu.Unlock()
		return false, store.ErrNotFound
	}
	if c.State == store.CallStateRequested && c.DialClaimedAt == nil && c.WhagentNetSessionID != "" {
		claimedAt := at
		c.DialClaimedAt = &claimedAt
		c.State = store.CallStateDialling
		hook := f.afterClaim
		f.mu.Unlock()
		if hook != nil {
			hook()
		}
		return true, nil
	}
	emptySession := c.WhagentNetSessionID == "" && c.DialClaimedAt == nil
	f.mu.Unlock()
	if emptySession {
		return false, store.ErrSessionIDEmpty
	}
	return false, nil
}

func (f *dialTestStore) SetTestCallState(_ context.Context, id uuid.UUID, state store.CallState, at time.Time, outcome *store.Outcome, reason *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.calls[id]
	if !ok {
		return store.ErrNotFound
	}
	if c.State == store.CallStateEnded {
		return store.ErrCallEnded
	}
	c.State = state
	switch state {
	case store.CallStateRinging:
		ringingAt := at
		c.RingingAt = &ringingAt
	case store.CallStateLive:
		pickedUpAt := at
		c.PickedUpAt = &pickedUpAt
	case store.CallStateEnded:
		endedAt := at
		c.EndedAt = &endedAt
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

func (f *dialTestStore) SetTestCallTwilio(_ context.Context, id uuid.UUID, sid, status *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.calls[id]
	if !ok {
		return store.ErrNotFound
	}
	if sid != nil {
		s := *sid
		c.TwilioCallSID = &s
	}
	if status != nil {
		s := *status
		c.TwilioStatus = &s
	}
	return nil
}

func (f *dialTestStore) SetTestCallSessionClosed(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.calls[id]
	if !ok {
		return store.ErrNotFound
	}
	c.SessionClosed = true
	return nil
}

func (f *dialTestStore) StopSwitch(_ context.Context) (store.StopSwitchState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return store.StopSwitchState{Stopped: f.stopped}, nil
}

func (f *dialTestStore) CurrentTesterEntry(_ context.Context, tester store.Identity) (store.TesterEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasCurrentEntryLocked(tester) {
		return store.TesterEntry{}, store.ErrNotFound
	}
	return f.entries[tester], nil
}

// dialTestClone copies a call so a caller cannot change the stored row.
func dialTestClone(c store.TestCall) store.TestCall {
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

// dialTestRig is one start's world: a fake store, fake whagent-net and fake
// Twilio behind the real clients, and a fake number source.
type dialTestRig struct {
	t         *testing.T
	ctx       context.Context
	store     *dialTestStore
	whagent   *fakes.WhagentNet
	sessions  dial.Sessions
	twilioSrv *fakes.Twilio
	twilioCli *twilio.Client
	numbers   *fakes.TesterNumbers
	cfg       dial.Config
}

func newDialTestRig(t *testing.T) *dialTestRig {
	t.Helper()
	ctx := context.Background()

	fakeStore := newDialTestStore()
	fakeStore.addTesterEntry(dialTestTester)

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

	twilioSrv := fakes.NewTwilio()
	t.Cleanup(twilioSrv.Close)

	return &dialTestRig{
		t:         t,
		ctx:       ctx,
		store:     fakeStore,
		whagent:   whagent,
		sessions:  agentsession.New(conn),
		twilioSrv: twilioSrv,
		twilioCli: twilio.New(twilio.Config{
			BaseURL:    twilioSrv.URL(),
			AccountSID: "AC-test",
			AuthToken:  "token",
		}, nil),
		numbers: fakes.NewTesterNumbers(dialTestTesterNumber),
		cfg: dial.Config{
			AgentID:         dialTestAgentID,
			FromNumber:      dialTestFromNumber,
			CallbackBaseURL: dialTestCallbackBase,
			TwimlURL:        dialTestTwimlURL,
			RingSeconds:     dialTestRingSeconds,
			MaxSeconds:      dialTestMaxSeconds,
			Limits:          store.DailyLimits{MaxCalls: 10, MaxReservedSeconds: 3600},
		},
	}
}

// service returns a Service over the rig's real clients and numbers.
func (r *dialTestRig) service() *dial.Service {
	return r.serviceWith(nil, r.numbers)
}

// serviceWith returns a Service with the given calls and numbers; a nil calls
// uses the rig's Twilio client and a nil numbers uses no source.
func (r *dialTestRig) serviceWith(calls dial.Calls, numbers dial.NumberSource) *dial.Service {
	if calls == nil {
		calls = r.twilioCli
	}
	return dial.New(r.store, r.sessions, calls, numbers, r.cfg, func() time.Time { return dialTestNow })
}

func (r *dialTestRig) start(svc *dial.Service, key string) (store.TestCall, error) {
	return svc.StartTestCall(r.ctx, dial.StartTestCallInput{
		Tester:    dialTestTester,
		StartedBy: dialTestOperator,
		RoundName: "round-1",
		StartKey:  key,
	})
}

// dialTestCreates returns every create-call request the fake Twilio got.
func dialTestCreates(r *dialTestRig) []fakes.TwilioRequest {
	var out []fakes.TwilioRequest
	for _, req := range r.twilioSrv.Requests() {
		if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/Calls.json") {
			out = append(out, req)
		}
	}
	return out
}

// dialTestEnds returns every end-call request the fake Twilio got.
func dialTestEnds(r *dialTestRig) []fakes.TwilioRequest {
	var out []fakes.TwilioRequest
	for _, req := range r.twilioSrv.Requests() {
		if req.Method == http.MethodPost &&
			strings.Contains(req.Path, "/Calls/") && !strings.HasSuffix(req.Path, "/Calls.json") {
			out = append(out, req)
		}
	}
	return out
}

// dialTestAssertNoNumber checks the tester's number is not in the record,
// the error text, or any Twilio field other than To.
func dialTestAssertNoNumber(t *testing.T, r *dialTestRig, call store.TestCall, err error) {
	t.Helper()
	if strings.Contains(fmt.Sprintf("%+v", call), dialTestTesterNumber) {
		t.Errorf("call record %+v contains the tester's number", call)
	}
	if err != nil && strings.Contains(err.Error(), dialTestTesterNumber) {
		t.Errorf("error %q contains the tester's number", err.Error())
	}
	for _, req := range r.twilioSrv.Requests() {
		if strings.Contains(req.Path, dialTestTesterNumber) {
			t.Errorf("Twilio request path %q contains the tester's number", req.Path)
		}
		for field, values := range req.Form {
			if field == "To" {
				continue
			}
			for _, v := range values {
				if strings.Contains(v, dialTestTesterNumber) {
					t.Errorf("Twilio dial field %s = %q contains the tester's number", field, v)
				}
			}
		}
	}
}

// dialTestRefusal asserts err is a *dial.Refusal with reason, the call ended
// as failed with the same reason, and nobody was rung.
func dialTestRefusal(t *testing.T, call store.TestCall, err error, reason string) {
	t.Helper()
	var refusal *dial.Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("error = %v, want *dial.Refusal", err)
	}
	if refusal.Reason != reason {
		t.Errorf("refusal reason = %q, want %q", refusal.Reason, reason)
	}
	if call.State != store.CallStateEnded {
		t.Errorf("call state = %q, want %q", call.State, store.CallStateEnded)
	}
	if call.Outcome == nil || *call.Outcome != store.OutcomeFailed {
		t.Errorf("call outcome = %v, want %q", call.Outcome, store.OutcomeFailed)
	}
	if call.Reason == nil || *call.Reason != reason {
		t.Errorf("call reason = %v, want %q", call.Reason, reason)
	}
	if call.EndedAt == nil {
		t.Error("call ended_at is nil, want a time")
	}
	if call.TwilioCallSID != nil {
		t.Errorf("call Twilio id = %q, want none: nobody was rung", *call.TwilioCallSID)
	}
}

// dialTestHookCalls runs beforeCreate before the dial is forwarded, so a test
// can change the store while the dial is in flight.
type dialTestHookCalls struct {
	inner        dial.Calls
	beforeCreate func()
}

func (h *dialTestHookCalls) CreateCall(ctx context.Context, in twilio.CreateCallInput) (twilio.Call, error) {
	if h.beforeCreate != nil {
		h.beforeCreate()
	}
	return h.inner.CreateCall(ctx, in)
}

func (h *dialTestHookCalls) EndCall(ctx context.Context, sid string) error {
	return h.inner.EndCall(ctx, sid)
}

// dialTestGatedCalls holds the first dial in flight until release is closed,
// and closes inFlight once the dial has started.
type dialTestGatedCalls struct {
	inner    dial.Calls
	inFlight chan struct{}
	release  chan struct{}
	once     sync.Once
}

func (g *dialTestGatedCalls) CreateCall(ctx context.Context, in twilio.CreateCallInput) (twilio.Call, error) {
	g.once.Do(func() { close(g.inFlight) })
	<-g.release
	return g.inner.CreateCall(ctx, in)
}

func (g *dialTestGatedCalls) EndCall(ctx context.Context, sid string) error {
	return g.inner.EndCall(ctx, sid)
}

type dialTestResult struct {
	call store.TestCall
	err  error
}

func TestStartTestCallDialsOnceWithEveryField(t *testing.T) {
	rig := newDialTestRig(t)
	svc := rig.service()

	call, err := rig.start(svc, "dial-ok-key")
	if err != nil {
		t.Fatalf("start error = %v, want nil", err)
	}

	// The record is complete and in flight, with Twilio's id beside it.
	wantChecks := []struct {
		name string
		ok   bool
	}{
		{"state is dialling", call.State == store.CallStateDialling},
		{"direction is outbound", call.Direction == "outbound"},
		{"acted for the tester", call.ActedFor == dialTestTester},
		{"payer is the tester", call.Payer == dialTestTester},
		{"started by the operator", call.StartedBy == dialTestOperator},
		{"round name kept", call.RoundName == "round-1"},
		{"start key kept", call.StartKey == "dial-ok-key"},
		{"ring seconds kept", call.RingSeconds == dialTestRingSeconds},
		{"max seconds kept", call.MaxSeconds == dialTestMaxSeconds},
		{"reserved is ring plus max", call.ReservedSeconds == dialTestRingSeconds+dialTestMaxSeconds},
		{"requested at now", call.RequestedAt.Equal(dialTestNow)},
		{"session id stored", call.WhagentNetSessionID == "ws-0001"},
		{"dial claimed", call.DialClaimedAt != nil},
		{"Twilio id stored", call.TwilioCallSID != nil && *call.TwilioCallSID != ""},
		{"Twilio status stored", call.TwilioStatus != nil && *call.TwilioStatus == "queued"},
		{"not ended", call.EndedAt == nil},
		{"no outcome yet", call.Outcome == nil},
		{"no reason yet", call.Reason == nil},
		{"session still open", !call.SessionClosed},
	}
	for _, c := range wantChecks {
		if !c.ok {
			t.Errorf("record: %s; got %+v", c.name, call)
		}
	}

	creates := dialTestCreates(rig)
	if len(creates) != 1 {
		t.Fatalf("Twilio dials = %d, want 1", len(creates))
	}
	id := call.ID.String()
	wantForm := map[string]string{
		"To":                           dialTestTesterNumber,
		"From":                         dialTestFromNumber,
		"Method":                       http.MethodPost,
		"Url":                          dialTestTwimlURL + "?" + dial.CallIDQueryParam + "=" + id,
		"StatusCallback":               dialTestCallbackBase + dial.StatusCallbackPath + "?" + dial.CallIDQueryParam + "=" + id,
		"StatusCallbackMethod":         http.MethodPost,
		"AsyncAmd":                     "true",
		"AsyncAmdStatusCallback":       dialTestCallbackBase + dial.AmdStatusCallbackPath + "?" + dial.CallIDQueryParam + "=" + id,
		"AsyncAmdStatusCallbackMethod": http.MethodPost,
		"MachineDetection":             "Enable",
		"Record":                       "false",
		"TimeLimit":                    "600",
		"Timeout":                      strconv.Itoa(dialTestRingSeconds),
	}
	for field, want := range wantForm {
		if got := creates[0].Form.Get(field); got != want {
			t.Errorf("dial %s = %q, want %q", field, got, want)
		}
	}
	amdTimeout, err := strconv.Atoi(creates[0].Form.Get("MachineDetectionTimeout"))
	if err != nil || amdTimeout <= 10 {
		t.Errorf("dial MachineDetectionTimeout = %q, want a timeout longer than 10s", creates[0].Form.Get("MachineDetectionTimeout"))
	}

	starts := rig.whagent.Started()
	if len(starts) != 1 {
		t.Fatalf("whagent-net starts = %d, want 1", len(starts))
	}
	if got := starts[0].GetAgentId(); got != dialTestAgentID {
		t.Errorf("session agent id = %q, want %q", got, dialTestAgentID)
	}
	obo := starts[0].GetOnBehalfOf()
	if obo == nil || obo.GetIss() != dialTestTester.Iss || obo.GetSub() != dialTestTester.Sub ||
		obo.GetKind() != whagentpb.SubjectKind_SUBJECT_KIND_HUMAN {
		t.Errorf("session on_behalf_of = %v, want the tester as human", obo)
	}
	if got := len(rig.whagent.Stopped()); got != 0 {
		t.Errorf("whagent-net stops = %d, want 0", got)
	}

	if asked := rig.numbers.Asked(); len(asked) != 1 || asked[0] != dialTestTester.Sub {
		t.Errorf("number lookups = %v, want [%s]", asked, dialTestTester.Sub)
	}
	dialTestAssertNoNumber(t, rig, call, err)
}

func TestStartTestCallClampsMaximumLengthToTenMinutes(t *testing.T) {
	cases := []struct {
		name       string
		maxSeconds int
		want       int
	}{
		{"under the limit is kept", 120, 120},
		{"at the limit is kept", 600, 600},
		{"over the limit is clamped", 3600, 600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newDialTestRig(t)
			rig.cfg.MaxSeconds = tc.maxSeconds
			svc := rig.service()

			call, err := rig.start(svc, "dial-limit-key")
			if err != nil {
				t.Fatalf("start error = %v, want nil", err)
			}
			creates := dialTestCreates(rig)
			if len(creates) != 1 {
				t.Fatalf("Twilio dials = %d, want 1", len(creates))
			}
			if got := creates[0].Form.Get("TimeLimit"); got != strconv.Itoa(tc.want) {
				t.Errorf("dial TimeLimit = %q, want %q", got, strconv.Itoa(tc.want))
			}
			if call.MaxSeconds != tc.want {
				t.Errorf("record MaxSeconds = %d, want %d", call.MaxSeconds, tc.want)
			}
		})
	}
}

func TestStartTestCallRefusesUnusableNumber(t *testing.T) {
	bad := []string{
		"",
		"07700900123",
		"+123456",
		"+0123456789",
		"+44 7700 900123",
		"+4477009oo123",
		"+4477009001234567",
	}
	for _, number := range bad {
		t.Run(fmt.Sprintf("number %q", number), func(t *testing.T) {
			rig := newDialTestRig(t)
			rig.numbers.SetNumber(number)
			svc := rig.service()

			call, err := rig.start(svc, "dial-bad-number-key")
			dialTestRefusal(t, call, err, store.ReasonNoUsableNumber)

			if got := len(rig.twilioSrv.Requests()); got != 0 {
				t.Errorf("Twilio requests = %d, want 0", got)
			}
			if got := len(rig.whagent.Stopped()); got != 1 {
				t.Errorf("whagent-net stops = %d, want 1: the session must be closed", got)
			}
			if !call.SessionClosed {
				t.Error("record session_closed = false, want true")
			}
			if got := len(rig.numbers.Asked()); got != 1 {
				t.Errorf("number lookups = %d, want 1", got)
			}
			dialTestAssertNoNumber(t, rig, call, err)
		})
	}
}

func TestStartTestCallRefusesWhenNumberCannotBeRead(t *testing.T) {
	t.Run("no number source", func(t *testing.T) {
		rig := newDialTestRig(t)
		svc := rig.serviceWith(nil, nil)

		call, err := rig.start(svc, "dial-no-source-key")
		dialTestRefusal(t, call, err, store.ReasonNumberNotRead)
		if got := len(rig.twilioSrv.Requests()); got != 0 {
			t.Errorf("Twilio requests = %d, want 0", got)
		}
		if got := len(rig.whagent.Stopped()); got != 1 {
			t.Errorf("whagent-net stops = %d, want 1", got)
		}
		if !call.SessionClosed {
			t.Error("record session_closed = false, want true")
		}
	})

	t.Run("source fails quoting the number", func(t *testing.T) {
		rig := newDialTestRig(t)
		rig.numbers.SetError(errors.New("keycloak lookup for " + dialTestTesterNumber + " failed"))
		svc := rig.service()

		call, err := rig.start(svc, "dial-source-error-key")
		dialTestRefusal(t, call, err, store.ReasonNumberNotRead)
		if got := len(rig.twilioSrv.Requests()); got != 0 {
			t.Errorf("Twilio requests = %d, want 0", got)
		}
		if got := len(rig.whagent.Stopped()); got != 1 {
			t.Errorf("whagent-net stops = %d, want 1", got)
		}
		if !call.SessionClosed {
			t.Error("record session_closed = false, want true")
		}
		dialTestAssertNoNumber(t, rig, call, err)
	})
}

func TestStartTestCallRefusesWhenSessionsNotPrivate(t *testing.T) {
	rig := newDialTestRig(t)
	rig.whagent.SetSessionsPrivate(false)
	svc := rig.service()

	call, err := rig.start(svc, "dial-not-private-key")
	dialTestRefusal(t, call, err, store.ReasonSessionsNotPrivate)
	if got := len(rig.whagent.Started()); got != 0 {
		t.Errorf("whagent-net starts = %d, want 0", got)
	}
	if got := len(rig.twilioSrv.Requests()); got != 0 {
		t.Errorf("Twilio requests = %d, want 0", got)
	}
	if call.WhagentNetSessionID != "" {
		t.Errorf("record session id = %q, want none", call.WhagentNetSessionID)
	}
}

func TestStartTestCallRefusesWhenSessionRefused(t *testing.T) {
	rig := newDialTestRig(t)
	rig.whagent.RefuseStarts(true)
	svc := rig.service()

	call, err := rig.start(svc, "dial-session-refused-key")
	dialTestRefusal(t, call, err, store.ReasonSessionRefused)
	if got := len(rig.whagent.Started()); got != 1 {
		t.Errorf("whagent-net starts = %d, want 1 attempted", got)
	}
	if got := len(rig.twilioSrv.Requests()); got != 0 {
		t.Errorf("Twilio requests = %d, want 0", got)
	}
	if call.WhagentNetSessionID != "" {
		t.Errorf("record session id = %q, want none", call.WhagentNetSessionID)
	}
	if call.SessionClosed {
		t.Error("record session_closed = true, want false: no session existed")
	}
}

func TestStartTestCallRefusesWhenTwilioRefusesDial(t *testing.T) {
	rig := newDialTestRig(t)
	rig.twilioSrv.SetCreateReply(http.StatusBadRequest,
		`{"code": 21211, "message": "The 'To' number `+dialTestTesterNumber+` is not valid."}`)
	svc := rig.service()

	call, err := rig.start(svc, "dial-refused-key")
	dialTestRefusal(t, call, err, store.ReasonDialRefused)
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Errorf("Twilio dials = %d, want 1 attempted", got)
	}
	if got := len(rig.whagent.Stopped()); got != 1 {
		t.Errorf("whagent-net stops = %d, want 1", got)
	}
	if !call.SessionClosed {
		t.Error("record session_closed = false, want true")
	}
	dialTestAssertNoNumber(t, rig, call, err)
}

func TestStartTestCallMarksMayStillBeLiveWhenReplyLost(t *testing.T) {
	rig := newDialTestRig(t)
	rig.twilioSrv.LoseCreateReplies(true)
	svc := rig.service()

	call, err := rig.start(svc, "dial-lost-reply-key")
	if err != nil {
		t.Fatalf("start error = %v, want nil", err)
	}
	if call.State != store.CallStateMayStillBeLive {
		t.Errorf("call state = %q, want %q", call.State, store.CallStateMayStillBeLive)
	}
	if call.Outcome != nil || call.Reason != nil {
		t.Errorf("outcome/reason = %v/%v, want unknown and no fixed reason", call.Outcome, call.Reason)
	}
	if call.EndedAt != nil {
		t.Error("call ended_at set, want a call that may still be live")
	}
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Fatalf("Twilio dials = %d, want 1", got)
	}
	if got := len(rig.whagent.Stopped()); got != 0 {
		t.Errorf("whagent-net stops = %d, want 0: the call may still be live", got)
	}

	// Pressing start again with the same key never dials a second time.
	again, err := rig.start(rig.service(), "dial-lost-reply-key")
	if err != nil {
		t.Fatalf("repeated start error = %v, want nil", err)
	}
	if again.ID != call.ID {
		t.Errorf("repeated start call id = %s, want %s", again.ID, call.ID)
	}
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Errorf("Twilio dials after repeated start = %d, want 1", got)
	}
}

func TestStartTestCallDoesNotDialAgainAfterRestartDuringDial(t *testing.T) {
	rig := newDialTestRig(t)
	gated := &dialTestGatedCalls{inner: rig.twilioCli, inFlight: make(chan struct{}), release: make(chan struct{})}
	first := rig.serviceWith(gated, rig.numbers)

	done := make(chan dialTestResult, 1)
	go func() {
		call, err := rig.start(first, "dial-restart-key")
		done <- dialTestResult{call: call, err: err}
	}()

	select {
	case <-gated.inFlight:
	case <-time.After(10 * time.Second):
		close(gated.release)
		t.Fatal("the dial never started")
	}

	// A restarted server has a fresh Service over the same store and receives
	// the same start again while the dial's reply is still outstanding.
	again, err := rig.start(rig.service(), "dial-restart-key")
	if err != nil {
		close(gated.release)
		t.Fatalf("restarted start error = %v, want nil", err)
	}
	if again.State != store.CallStateDialling {
		t.Errorf("restarted start state = %q, want %q", again.State, store.CallStateDialling)
	}
	if got := len(rig.whagent.Started()); got != 1 {
		t.Errorf("whagent-net starts = %d, want 1", got)
	}

	close(gated.release)
	res := <-done
	if res.err != nil {
		t.Fatalf("first start error = %v, want nil", res.err)
	}
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Errorf("Twilio dials = %d, want 1", got)
	}
	if res.call.TwilioCallSID == nil {
		t.Error("first call Twilio id = nil, want the dialled call's id")
	}
}

func TestStartTestCallRepeatedStartKeyAfterDialDialsNothing(t *testing.T) {
	rig := newDialTestRig(t)
	svc := rig.service()

	first, err := rig.start(svc, "dial-twice-key")
	if err != nil {
		t.Fatalf("first start error = %v, want nil", err)
	}
	second, err := rig.start(svc, "dial-twice-key")
	if err != nil {
		t.Fatalf("second start error = %v, want nil", err)
	}
	if second.ID != first.ID {
		t.Errorf("second start call id = %s, want %s", second.ID, first.ID)
	}
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Errorf("Twilio dials = %d, want 1", got)
	}
	if got := len(rig.whagent.Started()); got != 1 {
		t.Errorf("whagent-net starts = %d, want 1", got)
	}
	if got := len(rig.whagent.Stopped()); got != 0 {
		t.Errorf("whagent-net stops = %d, want 0", got)
	}
}

func TestStartTestCallPressedTwiceAtOnceDialsOnce(t *testing.T) {
	for run := 0; run < 5; run++ {
		t.Run(fmt.Sprintf("run %d", run), func(t *testing.T) {
			rig := newDialTestRig(t)
			const key = "dial-race-key"
			gate := make(chan struct{})
			results := make(chan dialTestResult, 2)
			for _, svc := range []*dial.Service{rig.service(), rig.service()} {
				go func(s *dial.Service) {
					<-gate
					call, err := rig.start(s, key)
					results <- dialTestResult{call: call, err: err}
				}(svc)
			}
			close(gate)

			ids := map[uuid.UUID]bool{}
			for i := 0; i < 2; i++ {
				res := <-results
				if res.err != nil {
					t.Fatalf("start error = %v, want nil", res.err)
				}
				ids[res.call.ID] = true
			}
			if len(ids) != 1 {
				t.Errorf("distinct call records = %d, want 1", len(ids))
			}
			if got := len(dialTestCreates(rig)); got != 1 {
				t.Errorf("Twilio dials = %d, want 1", got)
			}
			starts, stops := len(rig.whagent.Started()), len(rig.whagent.Stopped())
			if starts-stops != 1 {
				t.Errorf("live sessions = %d starts minus %d stops, want 1", starts, stops)
			}
		})
	}
}

func TestStartTestCallEndsCallWhenTesterEntryEndsMidDial(t *testing.T) {
	rig := newDialTestRig(t)
	calls := &dialTestHookCalls{inner: rig.twilioCli, beforeCreate: func() {
		rig.store.endTesterEntry(dialTestTester)
	}}
	svc := rig.serviceWith(calls, rig.numbers)

	call, err := rig.start(svc, "dial-entry-ended-key")
	if err != nil {
		t.Fatalf("start error = %v, want nil", err)
	}
	if call.State != store.CallStateEnded {
		t.Errorf("call state = %q, want %q", call.State, store.CallStateEnded)
	}
	if call.Outcome == nil || *call.Outcome != store.OutcomeCancelled {
		t.Errorf("call outcome = %v, want %q", call.Outcome, store.OutcomeCancelled)
	}
	if call.Reason == nil || *call.Reason != store.ReasonTesterRemoved {
		t.Errorf("call reason = %v, want %q", call.Reason, store.ReasonTesterRemoved)
	}
	if !call.SessionClosed {
		t.Error("record session_closed = false, want true")
	}
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Errorf("Twilio dials = %d, want 1", got)
	}
	ends := dialTestEnds(rig)
	if len(ends) != 1 {
		t.Fatalf("Twilio ends = %d, want 1", len(ends))
	}
	if got := ends[0].Form.Get("Status"); got != "completed" {
		t.Errorf("Twilio end Status = %q, want %q", got, "completed")
	}
	if call.TwilioCallSID == nil || !strings.Contains(ends[0].Path, *call.TwilioCallSID) {
		t.Errorf("Twilio end path = %q, want it to end the dialled call %v", ends[0].Path, call.TwilioCallSID)
	}
	if got := len(rig.whagent.Stopped()); got != 1 {
		t.Errorf("whagent-net stops = %d, want 1", got)
	}
}

func TestStartTestCallEndsCallWhenStopAllMidDial(t *testing.T) {
	rig := newDialTestRig(t)
	calls := &dialTestHookCalls{inner: rig.twilioCli, beforeCreate: func() {
		rig.store.setStopped(true)
	}}
	svc := rig.serviceWith(calls, rig.numbers)

	call, err := rig.start(svc, "dial-stopped-key")
	if err != nil {
		t.Fatalf("start error = %v, want nil", err)
	}
	if call.State != store.CallStateEnded {
		t.Errorf("call state = %q, want %q", call.State, store.CallStateEnded)
	}
	if call.Outcome == nil || *call.Outcome != store.OutcomeCancelled {
		t.Errorf("call outcome = %v, want %q", call.Outcome, store.OutcomeCancelled)
	}
	if call.Reason == nil || *call.Reason != store.ReasonStopAll {
		t.Errorf("call reason = %v, want %q", call.Reason, store.ReasonStopAll)
	}
	if got := len(dialTestCreates(rig)); got != 1 {
		t.Errorf("Twilio dials = %d, want 1", got)
	}
	if got := len(dialTestEnds(rig)); got != 1 {
		t.Errorf("Twilio ends = %d, want 1", got)
	}
	if !call.SessionClosed {
		t.Error("record session_closed = false, want true")
	}
}

func TestStartTestCallRechecksStopSwitchAndTesterBeforeDialling(t *testing.T) {
	t.Run("stop switch on after the dial was claimed", func(t *testing.T) {
		rig := newDialTestRig(t)
		rig.store.setAfterClaim(func() { rig.store.setStopped(true) })
		svc := rig.service()

		call, err := rig.start(svc, "dial-recheck-stop-key")
		dialTestRefusal(t, call, err, store.ReasonCallingStopped)
		if got := len(rig.twilioSrv.Requests()); got != 0 {
			t.Errorf("Twilio requests = %d, want 0", got)
		}
		if got := len(rig.whagent.Stopped()); got != 1 {
			t.Errorf("whagent-net stops = %d, want 1", got)
		}
		if !call.SessionClosed {
			t.Error("record session_closed = false, want true")
		}
		if call.WhagentNetSessionID != "ws-0001" {
			t.Errorf("record session id = %q, want ws-0001", call.WhagentNetSessionID)
		}
	})

	t.Run("entry ended after the dial was claimed", func(t *testing.T) {
		rig := newDialTestRig(t)
		rig.store.setAfterClaim(func() { rig.store.endTesterEntry(dialTestTester) })
		svc := rig.service()

		call, err := rig.start(svc, "dial-recheck-entry-key")
		dialTestRefusal(t, call, err, store.ReasonNotOnTesterList)
		if got := len(rig.twilioSrv.Requests()); got != 0 {
			t.Errorf("Twilio requests = %d, want 0", got)
		}
		if got := len(rig.whagent.Stopped()); got != 1 {
			t.Errorf("whagent-net stops = %d, want 1", got)
		}
		if !call.SessionClosed {
			t.Error("record session_closed = false, want true")
		}
	})
}

func TestStartTestCallAdmissionRefusalsRingNobody(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(r *dialTestRig)
		key    string
		reason string
	}{
		{
			name: "calling stopped",
			setup: func(r *dialTestRig) {
				r.store.setStopped(true)
			},
			key:    "dial-admit-stopped-key",
			reason: store.ReasonCallingStopped,
		},
		{
			name: "tester not on the list",
			setup: func(r *dialTestRig) {
				r.store.endTesterEntry(dialTestTester)
			},
			key:    "dial-admit-not-listed-key",
			reason: store.ReasonNotOnTesterList,
		},
		{
			name: "limits not set",
			setup: func(r *dialTestRig) {
				r.cfg.Limits = store.DailyLimits{}
			},
			key:    "dial-admit-no-limits-key",
			reason: store.ReasonLimitsNotSet,
		},
		{
			name: "tester already has a live call",
			setup: func(r *dialTestRig) {
				r.store.seedCall(dialTestTester, store.CallStateRinging, "dial-seed-open-key", 630)
			},
			key:    "dial-admit-open-key",
			reason: store.ReasonAlreadyLive,
		},
		{
			name: "daily call limit reached",
			setup: func(r *dialTestRig) {
				r.cfg.Limits.MaxCalls = 1
				r.store.seedCall(dialTestOtherTester, store.CallStateEnded, "dial-seed-daily-key", 630)
			},
			key:    "dial-admit-call-limit-key",
			reason: store.ReasonDailyCallLimit,
		},
		{
			name: "daily reserved-minute limit reached",
			setup: func(r *dialTestRig) {
				r.cfg.Limits.MaxReservedSeconds = 1000
				r.store.seedCall(dialTestOtherTester, store.CallStateEnded, "dial-seed-minutes-key", 630)
			},
			key:    "dial-admit-minute-limit-key",
			reason: store.ReasonDailyMinuteLimit,
		},
		{
			name: "start key already used by another tester",
			setup: func(r *dialTestRig) {
				r.store.seedCall(dialTestOtherTester, store.CallStateEnded, "dial-admit-used-key", 630)
			},
			key:    "dial-admit-used-key",
			reason: store.ReasonStartKeyUsed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newDialTestRig(t)
			tc.setup(rig)
			before := rig.store.callCount()
			svc := rig.service()

			call, err := rig.start(svc, tc.key)
			var refusal *dial.Refusal
			if !errors.As(err, &refusal) {
				t.Fatalf("error = %v, want *dial.Refusal", err)
			}
			if refusal.Reason != tc.reason {
				t.Errorf("refusal reason = %q, want %q", refusal.Reason, tc.reason)
			}
			if call.ID != uuid.Nil {
				t.Errorf("returned call id = %s, want no record", call.ID)
			}
			if got := rig.store.callCount(); got != before {
				t.Errorf("stored calls = %d, want %d: a refusal stores no new call", got, before)
			}
			if got := len(rig.twilioSrv.Requests()); got != 0 {
				t.Errorf("Twilio requests = %d, want 0", got)
			}
			if got := len(rig.whagent.Started()); got != 0 {
				t.Errorf("whagent-net starts = %d, want 0", got)
			}
			if got := len(rig.numbers.Asked()); got != 0 {
				t.Errorf("number lookups = %d, want 0", got)
			}
		})
	}
}

func TestStartTestCallRefusesWhenNotConfigured(t *testing.T) {
	cases := []struct {
		name   string
		update func(c *dial.Config)
	}{
		{"no agent id", func(c *dial.Config) { c.AgentID = "" }},
		{"no from number", func(c *dial.Config) { c.FromNumber = "" }},
		{"no callback base url", func(c *dial.Config) { c.CallbackBaseURL = "" }},
		{"callback base url without scheme", func(c *dial.Config) { c.CallbackBaseURL = "calling.example" }},
		{"no twiml url", func(c *dial.Config) { c.TwimlURL = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newDialTestRig(t)
			tc.update(&rig.cfg)
			svc := rig.service()

			_, err := rig.start(svc, "dial-unconfigured-key")
			if !errors.Is(err, dial.ErrNotConfigured) {
				t.Fatalf("error = %v, want %v", err, dial.ErrNotConfigured)
			}
			if got := rig.store.callCount(); got != 0 {
				t.Errorf("stored calls = %d, want 0", got)
			}
			if got := len(rig.twilioSrv.Requests()); got != 0 {
				t.Errorf("Twilio requests = %d, want 0", got)
			}
			if got := len(rig.whagent.Started()); got != 0 {
				t.Errorf("whagent-net starts = %d, want 0", got)
			}
		})
	}
}

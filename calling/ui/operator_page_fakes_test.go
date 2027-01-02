package ui

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const (
	operatorPageTestIssuer    = "https://sso.example/realms/whale"
	operatorPageSessionCookie = "calling_test_session"
)

var operatorPageTestNow = time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)

// operatorPageTestOperator is the signed-in operator's store identity.
var operatorPageTestOperator = store.Identity{Iss: operatorPageTestIssuer, Sub: "operator-sub"}

type operatorPageUserKey struct{}

// operatorPageAuth is a signed-in session store: each cookie value names a
// user, and no cookie means no sign-in, like htmxauth's RequireAuth.
type operatorPageAuth struct {
	sessions map[string]*htmxauth.UserInfo
}

func newOperatorPageAuth() *operatorPageAuth {
	return &operatorPageAuth{sessions: map[string]*htmxauth.UserInfo{
		"operator": {Sub: "operator-sub", PreferredUsername: "op-name", Roles: []string{DefaultOperatorRole}},
		"viewer":   {Sub: "viewer-sub", Roles: []string{"viewer"}},
		"admin":    {Sub: "admin-sub", Roles: []string{"admin"}},
		"noroles":  {Sub: "noroles-sub", Roles: nil},
		"empty":    {Sub: "empty-sub", Roles: []string{}},
		"star":     {Sub: "dev-sub", Roles: []string{"*"}},
		"nosub":    {Sub: "", PreferredUsername: "no-sub", Roles: []string{DefaultOperatorRole}},
	}}
}

func (a *operatorPageAuth) add(key string, user *htmxauth.UserInfo) {
	a.sessions[key] = user
}

func (a *operatorPageAuth) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(operatorPageSessionCookie)
		if err != nil {
			http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		user, ok := a.sessions[c.Value]
		if !ok {
			http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), operatorPageUserKey{}, user)))
	})
}

func (a *operatorPageAuth) CurrentUser(r *http.Request) (*htmxauth.UserInfo, error) {
	user, ok := r.Context().Value(operatorPageUserKey{}).(*htmxauth.UserInfo)
	if !ok {
		return nil, errors.New("operator page test: no signed-in user")
	}
	return user, nil
}

func (a *operatorPageAuth) HandleLogin(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "login", http.StatusNotImplemented)
}

func (a *operatorPageAuth) HandleCallback(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "callback", http.StatusNotImplemented)
}

func (a *operatorPageAuth) HandleLogout(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "logout", http.StatusNotImplemented)
}

// operatorPageStore is an in-memory store.Store for the page and dial.Store
// for the double-press test, counting every read and write.
type operatorPageStore struct {
	mu           sync.Mutex
	entries      []store.TesterEntry
	calls        []*store.TestCall
	byStartKey   map[string]uuid.UUID
	stopped      bool
	stopBy       *store.Identity
	reads        int
	writes       int
	stopErr      error
	entriesErr   error
	callsErr     error
	addEntryErr  error
	setStopErr   error
	entryByIDErr error
}

func newOperatorPageStore() *operatorPageStore {
	return &operatorPageStore{byStartKey: map[string]uuid.UUID{}}
}

func (s *operatorPageStore) resetCounts() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads, s.writes = 0, 0
}

func (s *operatorPageStore) counts() (reads, writes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads, s.writes
}

func (s *operatorPageStore) seedEntry(e store.TesterEntry) store.TesterEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	s.entries = append(s.entries, e)
	return e
}

func (s *operatorPageStore) seedCall(c store.TestCall) store.TestCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	cp := c
	s.calls = append(s.calls, &cp)
	s.byStartKey[c.StartKey] = c.ID
	return c
}

func (s *operatorPageStore) entryCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *operatorPageStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (s *operatorPageStore) entriesSnapshot() []store.TesterEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.TesterEntry(nil), s.entries...)
}

func (s *operatorPageStore) stopState() (bool, *store.Identity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var by *store.Identity
	if s.stopBy != nil {
		v := *s.stopBy
		by = &v
	}
	return s.stopped, by
}

func (s *operatorPageStore) findEntryLocked(id uuid.UUID) (store.TesterEntry, bool) {
	for _, e := range s.entries {
		if e.ID == id {
			return e, true
		}
	}
	return store.TesterEntry{}, false
}

func (s *operatorPageStore) hasCurrentEntryLocked(who store.Identity) bool {
	for _, e := range s.entries {
		if e.Tester == who && e.EndedAt == nil {
			return true
		}
	}
	return false
}

func (s *operatorPageStore) findCallLocked(id uuid.UUID) *store.TestCall {
	for _, c := range s.calls {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func operatorPageCloneCall(c store.TestCall) store.TestCall {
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

func (s *operatorPageStore) AddTesterEntry(_ context.Context, e store.TesterEntry) (store.TesterEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.addEntryErr != nil {
		return store.TesterEntry{}, s.addEntryErr
	}
	if e.Tester.Iss == "" || e.Tester.Sub == "" || e.AddedBy.Iss == "" || e.AddedBy.Sub == "" ||
		e.WordingVersion == "" || e.AgreedAt.IsZero() {
		return store.TesterEntry{}, store.ErrIncompleteRecord
	}
	if s.hasCurrentEntryLocked(e.Tester) {
		return store.TesterEntry{}, store.ErrTesterHasEntry
	}
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	s.entries = append(s.entries, e)
	return e, nil
}

func (s *operatorPageStore) ListTesterEntries(_ context.Context) ([]store.TesterEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.entriesErr != nil {
		return nil, s.entriesErr
	}
	return append([]store.TesterEntry(nil), s.entries...), nil
}

func (s *operatorPageStore) TesterEntryByID(_ context.Context, id uuid.UUID) (store.TesterEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.entryByIDErr != nil {
		return store.TesterEntry{}, s.entryByIDErr
	}
	e, ok := s.findEntryLocked(id)
	if !ok {
		return store.TesterEntry{}, store.ErrNotFound
	}
	return e, nil
}

func (s *operatorPageStore) ListTestCalls(_ context.Context) ([]store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.callsErr != nil {
		return nil, s.callsErr
	}
	out := make([]store.TestCall, 0, len(s.calls))
	for _, c := range s.calls {
		out = append(out, operatorPageCloneCall(*c))
	}
	return out, nil
}

func (s *operatorPageStore) StopSwitch(_ context.Context) (store.StopSwitchState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.stopErr != nil {
		return store.StopSwitchState{}, s.stopErr
	}
	st := store.StopSwitchState{Stopped: s.stopped}
	if s.stopBy != nil {
		v := *s.stopBy
		st.ChangedBy = &v
	}
	return st, nil
}

func (s *operatorPageStore) SetStopSwitch(_ context.Context, stopped bool, by store.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.setStopErr != nil {
		return s.setStopErr
	}
	s.stopped = stopped
	v := by
	s.stopBy = &v
	return nil
}

func (s *operatorPageStore) AdmitTestCall(_ context.Context, in store.AdmitTestCallInput) (store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if in.Limits.MaxCalls <= 0 || in.Limits.MaxReservedSeconds <= 0 {
		return store.TestCall{}, store.ErrLimitNotSet
	}
	if in.RingSeconds <= 0 || in.MaxSeconds < 1 || in.MaxSeconds > 600 {
		return store.TestCall{}, store.ErrInvalidTiming
	}
	if id, ok := s.byStartKey[in.StartKey]; ok {
		existing := s.findCallLocked(id)
		if existing != nil {
			if existing.ActedFor != in.Tester {
				return store.TestCall{}, store.ErrStartKeyUsed
			}
			return operatorPageCloneCall(*existing), nil
		}
	}
	if s.stopped {
		return store.TestCall{}, store.ErrCallingStopped
	}
	if !s.hasCurrentEntryLocked(in.Tester) {
		return store.TestCall{}, store.ErrNoTesterEntry
	}
	for _, c := range s.calls {
		if c.ActedFor == in.Tester && c.State != store.CallStateEnded {
			return store.TestCall{}, store.ErrTesterHasOpenCall
		}
	}
	day := in.RequestedAt.UTC().Truncate(24 * time.Hour)
	todayCalls, todayReserved := 0, 0
	for _, c := range s.calls {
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
	s.calls = append(s.calls, created)
	s.byStartKey[in.StartKey] = in.ID
	return operatorPageCloneCall(*created), nil
}

func (s *operatorPageStore) GetTestCall(_ context.Context, id uuid.UUID) (store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	c := s.findCallLocked(id)
	if c == nil {
		return store.TestCall{}, store.ErrNotFound
	}
	return operatorPageCloneCall(*c), nil
}

func (s *operatorPageStore) SetSessionID(_ context.Context, callID uuid.UUID, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if sessionID == "" {
		return store.ErrSessionIDEmpty
	}
	c := s.findCallLocked(callID)
	if c == nil {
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

func (s *operatorPageStore) ClaimTestCallDial(_ context.Context, id uuid.UUID, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	c := s.findCallLocked(id)
	if c == nil {
		return false, store.ErrNotFound
	}
	emptySession := c.WhagentNetSessionID == "" && c.DialClaimedAt == nil
	if c.State == store.CallStateRequested && c.DialClaimedAt == nil && c.WhagentNetSessionID != "" {
		claimedAt := at
		c.DialClaimedAt = &claimedAt
		c.State = store.CallStateDialling
		return true, nil
	}
	if emptySession {
		return false, store.ErrSessionIDEmpty
	}
	return false, nil
}

func (s *operatorPageStore) SetTestCallState(_ context.Context, id uuid.UUID, state store.CallState, at time.Time, outcome *store.Outcome, reason *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	c := s.findCallLocked(id)
	if c == nil {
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

func (s *operatorPageStore) SetTestCallTwilio(_ context.Context, id uuid.UUID, sid, status *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	c := s.findCallLocked(id)
	if c == nil {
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

func (s *operatorPageStore) SetTestCallSessionClosed(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	c := s.findCallLocked(id)
	if c == nil {
		return store.ErrNotFound
	}
	c.SessionClosed = true
	return nil
}

func (s *operatorPageStore) CurrentTesterEntry(_ context.Context, tester store.Identity) (store.TesterEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	for _, e := range s.entries {
		if e.Tester == tester && e.EndedAt == nil {
			return e, nil
		}
	}
	return store.TesterEntry{}, store.ErrNotFound
}

type operatorPageDialer struct {
	mu     sync.Mutex
	inputs []dial.StartTestCallInput
	result store.TestCall
	err    error
}

func (d *operatorPageDialer) StartTestCall(_ context.Context, in dial.StartTestCallInput) (store.TestCall, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inputs = append(d.inputs, in)
	return d.result, d.err
}

func (d *operatorPageDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.inputs)
}

func (d *operatorPageDialer) lastInput() (dial.StartTestCallInput, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.inputs) == 0 {
		return dial.StartTestCallInput{}, false
	}
	return d.inputs[len(d.inputs)-1], true
}

type operatorPageEnder struct {
	mu       sync.Mutex
	stopBys  []store.Identity
	stopRes  callend.StopAllResult
	stopErr  error
	endedFor []store.Identity
	endErr   error
}

func (e *operatorPageEnder) StopAll(_ context.Context, by store.Identity) (callend.StopAllResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopBys = append(e.stopBys, by)
	return e.stopRes, e.stopErr
}

func (e *operatorPageEnder) EndTester(_ context.Context, tester store.Identity) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.endedFor = append(e.endedFor, tester)
	return e.endErr
}

func (e *operatorPageEnder) stopCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.stopBys)
}

func (e *operatorPageEnder) endCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.endedFor)
}

func (e *operatorPageEnder) lastEnded() (store.Identity, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.endedFor) == 0 {
		return store.Identity{}, false
	}
	return e.endedFor[len(e.endedFor)-1], true
}

// operatorPageRig bundles an app with its in-memory collaborators.
type operatorPageRig struct {
	auth   *operatorPageAuth
	store  *operatorPageStore
	dialer *operatorPageDialer
	ender  *operatorPageEnder
	mux    *http.ServeMux
}

func newOperatorPageRig(t *testing.T) *operatorPageRig {
	t.Helper()
	return newOperatorPageRigWithConfig(t, Config{
		Issuer:       operatorPageTestIssuer,
		OperatorRole: DefaultOperatorRole,
	})
}

func newOperatorPageRigWithConfig(t *testing.T, cfg Config) *operatorPageRig {
	t.Helper()
	auth := newOperatorPageAuth()
	st := newOperatorPageStore()
	dl := &operatorPageDialer{}
	en := &operatorPageEnder{}
	app := New(cfg, Deps{
		Auth:   auth,
		Store:  st,
		Dialer: dl,
		Ender:  en,
		Now:    func() time.Time { return operatorPageTestNow },
	})
	mux := http.NewServeMux()
	app.Register(mux)
	return &operatorPageRig{auth: auth, store: st, dialer: dl, ender: en, mux: mux}
}

func (r *operatorPageRig) do(t *testing.T, method, target, session string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: operatorPageSessionCookie, Value: session})
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

var operatorPagePlaceholderRe = regexp.MustCompile(`\{[^/]+\}`)

// operatorPagePathFor turns a route pattern into a request path.
func operatorPagePathFor(rt Route) string {
	if rt.Path == "/{$}" {
		return "/"
	}
	return operatorPagePlaceholderRe.ReplaceAllString(rt.Path, uuid.NewString())
}

// operatorPageAssertQuiet fails when the collaborators were read or changed.
func operatorPageAssertQuiet(t *testing.T, rig *operatorPageRig) {
	t.Helper()
	if reads, writes := rig.store.counts(); reads != 0 || writes != 0 {
		t.Errorf("store touched on refusal: reads=%d writes=%d, want 0, 0", reads, writes)
	}
	if n := rig.dialer.count(); n != 0 {
		t.Errorf("dialer called on refusal: %d, want 0", n)
	}
	if n := rig.ender.stopCount(); n != 0 {
		t.Errorf("StopAll called on refusal: %d, want 0", n)
	}
	if n := rig.ender.endCount(); n != 0 {
		t.Errorf("EndTester called on refusal: %d, want 0", n)
	}
}

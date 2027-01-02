// Tests of calling/live against an in-memory store, a fake ender, a
// controllable clock and the fake ConversationRelay client in calling/fakes.
// No Twilio account or database is needed.
package live_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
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

	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/live"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

const (
	liveTestBaseURL    = "https://calling.example"
	liveTestAuthToken  = "live-test-token"
	liveTestIssuer     = "https://sso.example/realms/whale"
	liveTestNumber     = "+447700900123"
	liveTestFrom       = "+15550001111"
	liveTestName       = "Tester Example"
	liveTestLocation   = "51.5074,-0.1278"
	liveTestWords      = "my secret words ZX-9182-QQ"
	liveTestMaxSeconds = 600
	liveTestCallSID    = "CA00000000000000000000000000000001"
)

var (
	liveTestTester   = store.Identity{Iss: liveTestIssuer, Sub: "tester-01"}
	liveTestOperator = store.Identity{Iss: liveTestIssuer, Sub: "operator-01"}
	liveTestStart    = time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
)

// liveTestClock is a movable clock for the live server.
type liveTestClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *liveTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *liveTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// liveTestStore is an in-memory live.Store that counts reads and writes.
type liveTestStore struct {
	mu         sync.Mutex
	calls      map[uuid.UUID]store.TestCall
	live       map[uuid.UUID]store.LiveState
	reads      int
	liveWrites int
}

func newLiveTestStore() *liveTestStore {
	return &liveTestStore{
		calls: map[uuid.UUID]store.TestCall{},
		live:  map[uuid.UUID]store.LiveState{},
	}
}

func (s *liveTestStore) seed(call store.TestCall) uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[call.ID] = call
	return call.ID
}

func (s *liveTestStore) GetTestCall(_ context.Context, id uuid.UUID) (store.TestCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	call, ok := s.calls[id]
	if !ok {
		return store.TestCall{}, store.ErrNotFound
	}
	return call, nil
}

func (s *liveTestStore) GetLiveState(_ context.Context, callID uuid.UUID) (store.LiveState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	state, ok := s.live[callID]
	if !ok {
		return store.LiveState{}, store.ErrNotFound
	}
	return state, nil
}

func (s *liveTestStore) SetLiveState(_ context.Context, state store.LiveState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state.CallID == uuid.Nil || state.MustEndBy.IsZero() {
		return store.ErrIncompleteRecord
	}
	s.live[state.CallID] = state
	s.liveWrites++
	return nil
}

func (s *liveTestStore) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func (s *liveTestStore) writeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveWrites
}

func (s *liveTestStore) liveState(id uuid.UUID) (store.LiveState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.live[id]
	return state, ok
}

func (s *liveTestStore) dump() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(struct {
		Calls map[uuid.UUID]store.TestCall
		Live  map[uuid.UUID]store.LiveState
	}{Calls: s.calls, Live: s.live})
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// liveTestEnd is one EndCall the live server asked for.
type liveTestEnd struct {
	callID uuid.UUID
	reason string
}

// liveTestEnder is a fake live.Ender.
type liveTestEnder struct {
	mu   sync.Mutex
	ends []liveTestEnd
}

func (e *liveTestEnder) EndCall(_ context.Context, callID uuid.UUID, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ends = append(e.ends, liveTestEnd{callID: callID, reason: reason})
	return nil
}

func (e *liveTestEnder) Ends() []liveTestEnd {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]liveTestEnd(nil), e.ends...)
}

// liveTestLogBuffer is a concurrency-safe log sink.
type liveTestLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *liveTestLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *liveTestLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *liveTestLogBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func liveTestCaptureLogs(t *testing.T) *liveTestLogBuffer {
	t.Helper()
	buf := &liveTestLogBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// liveTestReplica is one live.Server behind an HTTP test server.
type liveTestReplica struct {
	server  *live.Server
	mux     *http.ServeMux
	httpSrv *httptest.Server
}

func liveTestStartReplica(t *testing.T, st *liveTestStore, ender *liveTestEnder, clock *liveTestClock, cfg live.Config) *liveTestReplica {
	t.Helper()
	if cfg.PublicBaseURL == "" {
		cfg.PublicBaseURL = liveTestBaseURL
	}
	srv := live.NewServer(st, ender, twilio.NewSignatureChecker(liveTestAuthToken), cfg, clock.Now)
	mux := http.NewServeMux()
	srv.Register(mux)
	httpSrv := httptest.NewServer(mux)
	rep := &liveTestReplica{server: srv, mux: mux, httpSrv: httpSrv}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		httpSrv.Close()
	})
	return rep
}

func liveTestCall(id uuid.UUID) store.TestCall {
	pickedUp := liveTestStart
	return store.TestCall{
		ID:                  id,
		Direction:           "outbound",
		ActedFor:            liveTestTester,
		Payer:               liveTestTester,
		StartedBy:           liveTestOperator,
		WhagentNetSessionID: "whagent-session-1",
		RoundName:           "round-1",
		StartKey:            "start-key-1",
		RingSeconds:         30,
		MaxSeconds:          liveTestMaxSeconds,
		ReservedSeconds:     630,
		RequestedAt:         liveTestStart.Add(-time.Minute),
		PickedUpAt:          &pickedUp,
		State:               store.CallStateLive,
		TwilioCallSID:       liveTestStrPtr(liveTestCallSID),
	}
}

func liveTestStrPtr(s string) *string { return &s }

// liveTestSign computes Twilio's signature for signedURL and POST params.
func liveTestSign(token, signedURL string, params url.Values) string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(signedURL)
	for _, name := range names {
		for _, value := range params[name] {
			b.WriteString(name)
			b.WriteString(value)
		}
	}
	mac := hmac.New(sha1.New, []byte(token))
	_, _ = mac.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func liveTestRelayQuery(id uuid.UUID) url.Values {
	q := url.Values{}
	q.Set(dial.CallIDQueryParam, id.String())
	return q
}

func liveTestRelaySignedURL(id uuid.UUID) string {
	return twilio.PublicURL("wss"+strings.TrimPrefix(liveTestBaseURL, "https"), live.RelayPath, liveTestRelayQuery(id))
}

func liveTestRelayWSURL(rep *liveTestReplica, id uuid.UUID) string {
	return "ws" + strings.TrimPrefix(rep.httpSrv.URL, "http") + live.RelayPath + "?" + liveTestRelayQuery(id).Encode()
}

func liveTestDialRaw(rep *liveTestReplica, id uuid.UUID, signature string) (*fakes.ConversationRelay, error) {
	header := http.Header{}
	if signature != "" {
		header.Set(twilio.SignatureHeader, signature)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return fakes.DialConversationRelay(ctx, liveTestRelayWSURL(rep, id), header)
}

func liveTestSetup(sessionID string) fakes.ConversationRelayMessage {
	return fakes.ConversationRelayMessage{
		Type:       "setup",
		SessionID:  sessionID,
		CallSID:    liveTestCallSID,
		From:       liveTestNumber,
		To:         liveTestFrom,
		CallerName: liveTestName,
		Raw: map[string]any{
			"forwardedFrom":  liveTestNumber,
			"location":       liveTestLocation,
			"callerLocation": liveTestLocation,
		},
	}
}

func liveTestConnect(t *testing.T, rep *liveTestReplica, id uuid.UUID, sessionID string) *fakes.ConversationRelay {
	t.Helper()
	c, err := liveTestDialRaw(rep, id, liveTestSign(liveTestAuthToken, liveTestRelaySignedURL(id), nil))
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Send(liveTestSetup(sessionID)); err != nil {
		t.Fatalf("send setup: %v", err)
	}
	return c
}

func liveTestNext(t *testing.T, c *fakes.ConversationRelay) fakes.ConversationRelayMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	msg, err := c.Receive(ctx)
	if err != nil {
		t.Fatalf("receive message: %v", err)
	}
	return msg
}

func liveTestExpectNoMessage(t *testing.T, c *fakes.ConversationRelay, wait time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	msg, err := c.Receive(ctx)
	switch {
	case err == nil:
		t.Errorf("unexpected message: %+v", msg)
	case errors.Is(err, context.DeadlineExceeded):
	default:
		t.Errorf("receive while expecting no message: %v", err)
	}
}

func liveTestWaitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func liveTestWaitClosed(t *testing.T, c *fakes.ConversationRelay) {
	t.Helper()
	liveTestWaitFor(t, "connection closed by the server", 3*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := c.Receive(ctx)
		return err != nil && !errors.Is(err, context.DeadlineExceeded)
	})
}

func liveTestMustLive(t *testing.T, st *liveTestStore, id uuid.UUID) store.LiveState {
	t.Helper()
	state, ok := st.liveState(id)
	if !ok {
		t.Fatalf("no live state stored for call %s", id)
	}
	return state
}

// liveTestExpectToken checks one fixed phrase message and its flags.
func liveTestExpectToken(t *testing.T, msg fakes.ConversationRelayMessage, want string) {
	t.Helper()
	if msg.Type != "text" {
		t.Errorf("message type = %q, want text", msg.Type)
	}
	if msg.Token != want {
		t.Errorf("token = %q, want %q", msg.Token, want)
	}
	if msg.Last == nil || !*msg.Last {
		t.Errorf("last = %v, want true", msg.Last)
	}
	if msg.Interruptible == nil || *msg.Interruptible {
		t.Errorf("interruptible = %v, want false", msg.Interruptible)
	}
}

// liveTestFinishOpening tells the server the opening statement finished.
func liveTestFinishOpening(t *testing.T, st *liveTestStore, c *fakes.ConversationRelay, id uuid.UUID) {
	t.Helper()
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentSpeaking", Value: "on"}); err != nil {
		t.Fatalf("send agentSpeaking on: %v", err)
	}
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentSpeaking", Value: "off"}); err != nil {
		t.Fatalf("send agentSpeaking off: %v", err)
	}
	liveTestWaitFor(t, "opening statement marked finished", 3*time.Second, func() bool {
		state, ok := st.liveState(id)
		return ok && state.OpeningDone
	})
}

func liveTestSendPrompt(t *testing.T, c *fakes.ConversationRelay, words string) {
	t.Helper()
	if err := c.Send(fakes.ConversationRelayMessage{Type: "prompt", VoicePrompt: words}); err != nil {
		t.Fatalf("send prompt: %v", err)
	}
}

func liveTestPostTwiml(rep *liveTestReplica, id uuid.UUID, form url.Values, signature string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, live.TwimlPath+"?"+liveTestRelayQuery(id).Encode(), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if signature != "" {
		req.Header.Set(twilio.SignatureHeader, signature)
	}
	rec := httptest.NewRecorder()
	rep.mux.ServeHTTP(rec, req)
	return rec
}

func liveTestDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type liveTestTwiml struct {
	XMLName xml.Name `xml:"Response"`
	Connect struct {
		Relay struct {
			URL                          string `xml:"url,attr"`
			Interruptible                string `xml:"interruptible,attr"`
			ReportInputDuringAgentSpeech string `xml:"reportInputDuringAgentSpeech,attr"`
			PartialPrompts               string `xml:"partialPrompts,attr"`
			Events                       string `xml:"events,attr"`
			ApplicationReconnect         string `xml:"applicationReconnect,attr"`
		} `xml:"ConversationRelay"`
	} `xml:"Connect"`
}

func TestLiveEndpointsRefuseMissingAndWrongSignatureBeforeReading(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))
	logs := liveTestCaptureLogs(t)

	// The relay refuses no signature, a wrong signature, and a signature
	// over the ingress address rather than the configured public address.
	if c, err := liveTestDialRaw(rep, id, ""); err == nil {
		_ = c.Close()
		t.Error("relay accepted a connection with no signature")
	}
	if c, err := liveTestDialRaw(rep, id, "wrong-signature"); err == nil {
		_ = c.Close()
		t.Error("relay accepted a connection with a wrong signature")
	}
	httpsRelay := twilio.PublicURL(liveTestBaseURL, live.RelayPath, liveTestRelayQuery(id))
	if c, err := liveTestDialRaw(rep, id, liveTestSign(liveTestAuthToken, httpsRelay, nil)); err == nil {
		_ = c.Close()
		t.Error("relay accepted a signature over the https address")
	}
	ingressRelay := rep.httpSrv.URL + live.RelayPath + "?" + liveTestRelayQuery(id).Encode()
	if c, err := liveTestDialRaw(rep, id, liveTestSign(liveTestAuthToken, ingressRelay, nil)); err == nil {
		_ = c.Close()
		t.Error("relay accepted a signature over the ingress address")
	}

	form := url.Values{"CallSid": {liveTestCallSID}, "CallStatus": {"in-progress"}}
	if rec := liveTestPostTwiml(rep, id, form, ""); rec.Code != http.StatusForbidden {
		t.Errorf("TwiML missing signature status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if rec := liveTestPostTwiml(rep, id, form, "wrong-signature"); rec.Code != http.StatusForbidden {
		t.Errorf("TwiML wrong signature status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	ingressTwiml := rep.httpSrv.URL + live.TwimlPath + "?" + liveTestRelayQuery(id).Encode()
	if rec := liveTestPostTwiml(rep, id, form, liveTestSign(liveTestAuthToken, ingressTwiml, form)); rec.Code != http.StatusForbidden {
		t.Errorf("TwiML ingress-address signature status = %d, want %d", rec.Code, http.StatusForbidden)
	}

	if got := st.readCount(); got != 0 {
		t.Errorf("store reads = %d, want 0: refusal must happen before anything is read", got)
	}
	if got := st.writeCount(); got != 0 {
		t.Errorf("store live writes = %d, want 0", got)
	}
	if ends := ender.Ends(); len(ends) != 0 {
		t.Errorf("EndCall calls = %v, want none", ends)
	}
	if logs.Len() != 0 {
		t.Errorf("refused connections logged %q, want nothing", logs.String())
	}
}

func TestLiveTwimlCarriesUninterruptibleRelaySettings(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))

	form := url.Values{"CallSid": {liveTestCallSID}, "CallStatus": {"in-progress"}}
	signed := twilio.PublicURL(liveTestBaseURL, live.TwimlPath, liveTestRelayQuery(id))
	rec := liveTestPostTwiml(rep, id, form, liveTestSign(liveTestAuthToken, signed, form))
	if rec.Code != http.StatusOK {
		t.Fatalf("TwiML status = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/xml") {
		t.Errorf("Content-Type = %q, want application/xml", ct)
	}
	var doc liveTestTwiml
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode TwiML: %v", err)
	}
	relay := doc.Connect.Relay
	wantURL := "wss://calling.example/live/conversation-relay?call_id=" + id.String()
	if relay.URL != wantURL {
		t.Errorf("url = %q, want %q", relay.URL, wantURL)
	}
	attrs := map[string]string{
		"interruptible":                "none",
		"reportInputDuringAgentSpeech": "speech",
		"partialPrompts":               "false",
		"events":                       "speaker-events",
		"applicationReconnect":         "true",
	}
	got := map[string]string{
		"interruptible":                relay.Interruptible,
		"reportInputDuringAgentSpeech": relay.ReportInputDuringAgentSpeech,
		"partialPrompts":               relay.PartialPrompts,
		"events":                       relay.Events,
		"applicationReconnect":         relay.ApplicationReconnect,
	}
	for name, want := range attrs {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
	body := rec.Body.String()
	if strings.Contains(body, liveTestNumber) || strings.Contains(liveTestDigits(body), strings.TrimPrefix(liveTestNumber, "+")) {
		t.Errorf("TwiML contains the tester's number: %s", body)
	}
}

func TestLiveOpeningStatementIsFirstAndUninterruptible(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))
	logs := liveTestCaptureLogs(t)

	c := liveTestConnect(t, rep, id, "session-1")
	const wantOpening = "Hi, this is an AI assistant from whale-net. This call is transcribed. You can hang up at any time."
	if live.OpeningStatement != wantOpening {
		t.Errorf("OpeningStatement = %q, want %q", live.OpeningStatement, wantOpening)
	}
	first := liveTestNext(t, c)
	liveTestExpectToken(t, first, live.OpeningStatement)
	if received := c.Received(); len(received) != 1 {
		t.Errorf("messages after setup = %d, want 1 (the opening statement)", len(received))
	}

	// The live state was stored before the statement went out: session,
	// statement not yet finished, and the time the call must be over.
	state := liveTestMustLive(t, st, id)
	if state.LiveSessionID == nil || *state.LiveSessionID != "session-1" {
		t.Errorf("LiveSessionID = %v, want session-1", state.LiveSessionID)
	}
	if state.OpeningDone {
		t.Error("OpeningDone = true before the statement finished")
	}
	wantEnd := liveTestStart.Add(liveTestMaxSeconds * time.Second)
	if !state.MustEndBy.Equal(wantEnd) {
		t.Errorf("MustEndBy = %v, want %v", state.MustEndBy, wantEnd)
	}

	// The statement finishing is stored as it changes.
	liveTestFinishOpening(t, st, c, id)
	state = liveTestMustLive(t, st, id)
	if !state.OpeningDone {
		t.Error("OpeningDone = false after the statement finished")
	}
	if state.LiveSessionID == nil || *state.LiveSessionID != "session-1" {
		t.Errorf("LiveSessionID changed to %v, want session-1", state.LiveSessionID)
	}
	if !state.MustEndBy.Equal(wantEnd) {
		t.Errorf("MustEndBy = %v after opening, want %v", state.MustEndBy, wantEnd)
	}

	// Number, name and location fields of the setup message are dropped.
	dump := st.dump()
	for _, marker := range []string{liveTestNumber, liveTestName, liveTestLocation, "447700900123"} {
		if strings.Contains(dump, marker) {
			t.Errorf("stored state contains %q: %s", marker, dump)
		}
		if strings.Contains(logs.String(), marker) {
			t.Errorf("logs contain %q: %q", marker, logs.String())
		}
	}
}

func TestLiveQuietTesterGetsOneCheckPhraseThenGoodbyeAndCallEnds(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))

	c := liveTestConnect(t, rep, id, "session-1")
	liveTestExpectToken(t, liveTestNext(t, c), live.OpeningStatement)
	liveTestFinishOpening(t, st, c, id)

	// Nine quiet seconds are not enough for the one check phrase.
	clock.Advance(9 * time.Second)
	liveTestExpectNoMessage(t, c, 150*time.Millisecond)
	clock.Advance(2 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceCheckPhrase)

	// Nine more quiet seconds are not enough for the goodbye.
	clock.Advance(9 * time.Second)
	liveTestExpectNoMessage(t, c, 150*time.Millisecond)
	clock.Advance(2 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceGoodbyePhrase)

	// Twilio reports the goodbye finished speaking; the call ends with reason silence.
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentSpeaking", Value: "on"}); err != nil {
		t.Fatalf("send agentSpeaking on: %v", err)
	}
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentSpeaking", Value: "off"}); err != nil {
		t.Fatalf("send agentSpeaking off: %v", err)
	}
	liveTestWaitFor(t, "EndCall with reason silence", 3*time.Second, func() bool {
		ends := ender.Ends()
		return len(ends) == 1 && ends[0].callID == id && ends[0].reason == store.ReasonSilence
	})
	liveTestWaitClosed(t, c)

	received := c.Received()
	if len(received) != 3 {
		t.Errorf("messages = %d, want opening statement, one check phrase and goodbye", len(received))
	}
	checkPhrases := 0
	for _, msg := range received {
		if msg.Token == live.SilenceCheckPhrase {
			checkPhrases++
		}
	}
	if checkPhrases != 1 {
		t.Errorf("check phrases = %d, want 1", checkPhrases)
	}
}

func TestLiveSilenceTimesComeFromConfiguration(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	cfg := live.Config{SilenceCheck: 2 * time.Second, SilenceGoodbye: 3 * time.Second}
	rep := liveTestStartReplica(t, st, ender, clock, cfg)
	id := st.seed(liveTestCall(uuid.New()))

	c := liveTestConnect(t, rep, id, "session-1")
	liveTestExpectToken(t, liveTestNext(t, c), live.OpeningStatement)
	liveTestFinishOpening(t, st, c, id)

	clock.Advance(1500 * time.Millisecond)
	liveTestExpectNoMessage(t, c, 120*time.Millisecond)
	clock.Advance(600 * time.Millisecond)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceCheckPhrase)

	clock.Advance(2500 * time.Millisecond)
	liveTestExpectNoMessage(t, c, 120*time.Millisecond)
	clock.Advance(600 * time.Millisecond)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceGoodbyePhrase)
}

func TestLiveTesterWhoKeepsTalkingIsNotCutOff(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))

	c := liveTestConnect(t, rep, id, "session-1")
	liveTestExpectToken(t, liveTestNext(t, c), live.OpeningStatement)
	liveTestFinishOpening(t, st, c, id)

	// The tester speaks before each ten second quiet window passes.
	for i := 0; i < 6; i++ {
		clock.Advance(9 * time.Second)
		liveTestSendPrompt(t, c, liveTestWords)
		// Let the server read the prompt at the current clock value.
		time.Sleep(150 * time.Millisecond)
	}
	if got := c.Received(); len(got) != 1 {
		t.Errorf("messages = %d, want only the opening statement while the tester talks", len(got))
	}
	if ends := ender.Ends(); len(ends) != 0 {
		t.Errorf("EndCall calls = %v, want none while the tester talks", ends)
	}

	// Once the tester stops speaking, the quiet rule runs from the last speech.
	clock.Advance(11 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceCheckPhrase)
	clock.Advance(11 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceGoodbyePhrase)
}

func TestLiveReconnectToSecondReplicaDoesNotRepeatOpeningStatement(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep1 := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))

	c1 := liveTestConnect(t, rep1, id, "session-1")
	liveTestExpectToken(t, liveTestNext(t, c1), live.OpeningStatement)
	liveTestFinishOpening(t, st, c1, id)
	before := liveTestMustLive(t, st, id)
	if err := c1.Close(); err != nil {
		t.Fatalf("close first connection: %v", err)
	}

	rep2 := liveTestStartReplica(t, st, ender, clock, live.Config{})
	c2 := liveTestConnect(t, rep2, id, "session-2")
	// The second replica carries on from the stored state and never repeats the statement.
	liveTestExpectNoMessage(t, c2, 200*time.Millisecond)

	clock.Advance(11 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c2), live.SilenceCheckPhrase)

	state := liveTestMustLive(t, st, id)
	if state.LiveSessionID == nil || *state.LiveSessionID != "session-2" {
		t.Errorf("LiveSessionID = %v, want session-2 after reconnect", state.LiveSessionID)
	}
	if !state.OpeningDone {
		t.Error("OpeningDone = false after reconnect, want stored true")
	}
	if !state.MustEndBy.Equal(before.MustEndBy) {
		t.Errorf("MustEndBy = %v after reconnect, want %v", state.MustEndBy, before.MustEndBy)
	}
	if ends := ender.Ends(); len(ends) != 0 {
		t.Errorf("EndCall calls = %v, want none on reconnect", ends)
	}
}

func TestLiveShutdownClosesConnectionsSoTwilioReconnects(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))

	c := liveTestConnect(t, rep, id, "session-1")
	liveTestExpectToken(t, liveTestNext(t, c), live.OpeningStatement)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rep.server.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	liveTestWaitClosed(t, c)

	// A connection arriving after shutdown is not served.
	c2, err := liveTestDialRaw(rep, id, liveTestSign(liveTestAuthToken, liveTestRelaySignedURL(id), nil))
	if err != nil {
		return
	}
	t.Cleanup(func() { _ = c2.Close() })
	_ = c2.Send(liveTestSetup("session-2"))
	ctx2, cancel2 := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel2()
	msg, err := c2.Receive(ctx2)
	switch {
	case err == nil:
		t.Errorf("post-shutdown connection received %+v, want closed without messages", msg)
	case errors.Is(err, context.DeadlineExceeded):
		t.Error("post-shutdown connection stayed open, want closed")
	}
}

func TestLiveTesterWordsAndDetailsStayOutOfStoreLogsAndMessages(t *testing.T) {
	st := newLiveTestStore()
	ender := &liveTestEnder{}
	clock := &liveTestClock{t: liveTestStart}
	rep := liveTestStartReplica(t, st, ender, clock, live.Config{})
	id := st.seed(liveTestCall(uuid.New()))
	logs := liveTestCaptureLogs(t)

	c := liveTestConnect(t, rep, id, "session-1")
	liveTestExpectToken(t, liveTestNext(t, c), live.OpeningStatement)
	liveTestFinishOpening(t, st, c, id)

	// The tester speaks; calling may use only the fact that they spoke.
	liveTestSendPrompt(t, c, liveTestWords)
	if err := c.Send(fakes.ConversationRelayMessage{Type: "interrupt"}); err != nil {
		t.Fatalf("send interrupt: %v", err)
	}
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "clientSpeaking", Value: "on"}); err != nil {
		t.Fatalf("send clientSpeaking on: %v", err)
	}
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "clientSpeaking", Value: "off"}); err != nil {
		t.Fatalf("send clientSpeaking off: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	// Run the call to its end so late writes or logs would show up.
	clock.Advance(11 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceCheckPhrase)
	clock.Advance(11 * time.Second)
	liveTestExpectToken(t, liveTestNext(t, c), live.SilenceGoodbyePhrase)
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentSpeaking", Value: "on"}); err != nil {
		t.Fatalf("send agentSpeaking on: %v", err)
	}
	if err := c.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentSpeaking", Value: "off"}); err != nil {
		t.Fatalf("send agentSpeaking off: %v", err)
	}
	liveTestWaitFor(t, "EndCall with reason silence", 3*time.Second, func() bool {
		return len(ender.Ends()) == 1
	})
	liveTestWaitClosed(t, c)

	dump := st.dump()
	logText := logs.String()
	for _, marker := range []string{liveTestWords, "ZX-9182-QQ", liveTestNumber, liveTestName, liveTestLocation} {
		if strings.Contains(dump, marker) {
			t.Errorf("stored state contains %q", marker)
		}
		if strings.Contains(logText, marker) {
			t.Errorf("logs contain %q", marker)
		}
	}
	if strings.Contains(liveTestDigits(dump), strings.TrimPrefix(liveTestNumber, "+")) {
		t.Error("stored state contains the tester's number digits")
	}
	if strings.Contains(liveTestDigits(logText), strings.TrimPrefix(liveTestNumber, "+")) {
		t.Error("logs contain the tester's number digits")
	}
	for _, msg := range c.Received() {
		if strings.Contains(msg.Token, liveTestWords) || strings.Contains(msg.Token, liveTestNumber) {
			t.Errorf("message sent to Twilio contains tester content: %+v", msg)
		}
	}
}

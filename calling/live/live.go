// Package live holds the live half of a call: Twilio ConversationRelay
// WebSocket connections, the opening statement and the silence rule.
package live

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
	"github.com/whale-net/everything/libs/go/logging"
)

// Fixed phrases spoken on every call.
const (
	// OpeningStatement is the first thing heard on every call.
	OpeningStatement = "Hi, this is an AI assistant from whale-net. This call is transcribed. You can hang up at any time."
	// SilenceCheckPhrase is the one phrase a quiet call hears before goodbye.
	SilenceCheckPhrase = "Sorry for the wait. I'm still on the line."
	// SilenceGoodbyePhrase is the goodbye before a silent call is ended.
	SilenceGoodbyePhrase = "I'm ending this call now. You haven't done anything wrong. Goodbye."
)

// HTTP paths calling serves for a live call. Twilio appends calling's own
// call id in dial.CallIDQueryParam, never a number.
const (
	// RelayPath is the WebSocket endpoint Twilio ConversationRelay connects to.
	RelayPath = "/live/conversation-relay"
	// TwimlPath is the endpoint Twilio fetches for a dialled call's TwiML.
	TwimlPath = "/twiml"
)

// Default silence times. Both are configuration.
const (
	// defaultSilenceCheck is how long neither side may speak after the
	// opening statement before the one fixed phrase.
	defaultSilenceCheck = 10 * time.Second
	// defaultSilenceGoodbye is how long after the fixed phrase without the
	// tester speaking before the goodbye and hang-up.
	defaultSilenceGoodbye = 10 * time.Second
)

// Limits on the live connection.
const (
	// setupTimeout is how long Twilio has to send the setup message.
	setupTimeout = 5 * time.Second
	// writeTimeout bounds one outgoing WebSocket message.
	writeTimeout = 5 * time.Second
	// storeTimeout bounds one store call made while serving the connection.
	storeTimeout = 5 * time.Second
	// endCallTimeout bounds one EndCall made when a silent call is ended.
	endCallTimeout = 10 * time.Second
	// maxRelayMessageBytes caps one inbound ConversationRelay message.
	maxRelayMessageBytes = 64 << 10
	// maxTwimlBodyBytes caps the TwiML request form.
	maxTwimlBodyBytes = 16 << 10
	// silencePollInterval is how often the silence deadline is checked
	// against the configured clock.
	silencePollInterval = 20 * time.Millisecond
	// maxCallLength caps any call when a record has no maximum length.
	maxCallLength = 10 * time.Minute
	// loggerName names the package's logger.
	loggerName = "live"
)

// errRelayConfig means the live endpoints have no usable public address.
var errRelayConfig = errors.New("calling/live: missing public address")

// Config is read from the environment at startup.
type Config struct {
	// PublicBaseURL is the address Twilio signs, from configuration.
	PublicBaseURL string
	// RelayURL is the wss address Twilio connects to, as placed in the TwiML.
	// Empty means derived from PublicBaseURL.
	RelayURL string
	// SilenceCheck is how long both sides being quiet after the opening
	// statement earns the one fixed phrase; zero means 10 seconds.
	SilenceCheck time.Duration
	// SilenceGoodbye is how long after the fixed phrase without the tester
	// speaking before the goodbye and hang-up; zero means 10 seconds.
	SilenceGoodbye time.Duration
}

// Store is the part of calling/store that the live half uses.
type Store interface {
	GetTestCall(ctx context.Context, id uuid.UUID) (store.TestCall, error)
	GetLiveState(ctx context.Context, callID uuid.UUID) (store.LiveState, error)
	SetLiveState(ctx context.Context, live store.LiveState) error
}

// Ender ends a call through calling/callend.EndCall.
type Ender interface {
	EndCall(ctx context.Context, callID uuid.UUID, reason string) error
}

// Server holds live connections and serves Twilio's ConversationRelay
// endpoint and the TwiML that points Twilio at it.
type Server struct {
	store   Store
	ender   Ender
	checker *twilio.SignatureChecker
	cfg     Config
	now     func() time.Time

	mu       sync.Mutex
	conns    map[*relayConn]struct{}
	stopping bool
	wg       sync.WaitGroup
}

// NewServer returns a Server. checker is built from the Twilio auth token; a
// nil checker refuses every request. now is the clock; nil means time.Now.
func NewServer(s Store, ender Ender, checker *twilio.SignatureChecker, cfg Config, now func() time.Time) *Server {
	if now == nil {
		now = time.Now
	}
	if checker == nil {
		checker = twilio.NewSignatureChecker("")
	}
	return &Server{
		store:   s,
		ender:   ender,
		checker: checker,
		cfg:     cfg,
		now:     now,
		conns:   make(map[*relayConn]struct{}),
	}
}

// Register mounts the live WebSocket endpoint and the TwiML endpoint on mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+RelayPath, s.ServeRelay)
	mux.HandleFunc("POST "+TwimlPath, s.ServeTwiml)
}

func (s *Server) silenceCheck() time.Duration {
	if s.cfg.SilenceCheck > 0 {
		return s.cfg.SilenceCheck
	}
	return defaultSilenceCheck
}

func (s *Server) silenceGoodbye() time.Duration {
	if s.cfg.SilenceGoodbye > 0 {
		return s.cfg.SilenceGoodbye
	}
	return defaultSilenceGoodbye
}

// verify checks Twilio's signature over the configured public address and the
// given parameters. It reads nothing from the store.
func (s *Server) verify(r *http.Request, params url.Values) bool {
	signature := r.Header.Get(twilio.SignatureHeader)
	if signature == "" {
		return false
	}
	signedURL := twilio.PublicURL(s.cfg.PublicBaseURL, r.URL.Path, r.URL.Query())
	return s.checker.Verify(signedURL, params, signature)
}

// verifyRelay checks the signature of a live connection. Twilio signs the wss
// address exactly as the TwiML gave it, not the https public address, and may
// sign its query either in the address or as parameters alongside it.
func (s *Server) verifyRelay(r *http.Request) bool {
	signature := r.Header.Get(twilio.SignatureHeader)
	callID, err := uuid.Parse(r.URL.Query().Get(dial.CallIDQueryParam))
	if signature == "" || err != nil {
		return false
	}
	signedURL, err := s.relayURL(callID)
	if err != nil {
		return false
	}
	if s.checker.Verify(signedURL, nil, signature) {
		return true
	}
	base, _, _ := strings.Cut(signedURL, "?")
	return s.checker.Verify(base, r.URL.Query(), signature)
}

// relayURL is the wss address Twilio connects to for callID.
func (s *Server) relayURL(callID uuid.UUID) (string, error) {
	raw := s.cfg.RelayURL
	if raw == "" {
		base, err := url.Parse(s.cfg.PublicBaseURL)
		if err != nil || base.Host == "" {
			return "", errRelayConfig
		}
		switch base.Scheme {
		case "https":
			base.Scheme = "wss"
		case "http":
			base.Scheme = "ws"
		}
		base.Path = strings.TrimSuffix(base.Path, "/") + RelayPath
		raw = base.String()
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errRelayConfig
	}
	q := u.Query()
	q.Set(dial.CallIDQueryParam, callID.String())
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// twimlRelay is Twilio's TwiML for one live call. The settings make playback
// uninterruptible, report speech during playback, keep partial prompts off and
// subscribe to who-is-speaking notices. Twilio's recording and transcript
// storage stay off because none of their settings are enabled.
type twimlRelay struct {
	XMLName xml.Name  `xml:"Response"`
	Connect twimlConn `xml:"Connect"`
}

type twimlConn struct {
	Relay twimlConversationRelay `xml:"ConversationRelay"`
}

type twimlConversationRelay struct {
	URL                          string `xml:"url,attr"`
	Interruptible                string `xml:"interruptible,attr"`
	ReportInputDuringAgentSpeech string `xml:"reportInputDuringAgentSpeech,attr"`
	PartialPrompts               string `xml:"partialPrompts,attr"`
	Events                       string `xml:"events,attr"`
	ApplicationReconnect         string `xml:"applicationReconnect,attr"`
}

const twimlXMLHeader = xml.Header

// ServeTwiml answers Twilio's TwiML request for one dialled call with the
// ConversationRelay settings that make the opening statement uninterruptible,
// report speech during playback, keep partial prompts off and report who is
// speaking. The signature is checked before anything is read.
func (s *Server) ServeTwiml(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(twilio.SignatureHeader) == "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTwimlBodyBytes)
	if err := r.ParseForm(); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !s.verify(r, r.PostForm) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	callID, err := uuid.Parse(r.URL.Query().Get(dial.CallIDQueryParam))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if _, err := s.store.GetTestCall(r.Context(), callID); err != nil {
		s.answerStoreError(w, "load call for TwiML", err)
		return
	}
	relayURL, err := s.relayURL(callID)
	if err != nil {
		logging.Get(loggerName).Warn("building relay address failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	body, err := xml.Marshal(twimlRelay{Connect: twimlConn{Relay: twimlConversationRelay{
		URL:                          relayURL,
		Interruptible:                "none",
		ReportInputDuringAgentSpeech: "speech",
		PartialPrompts:               "false",
		Events:                       "speaker-events",
		ApplicationReconnect:         "true",
	}}})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = w.Write([]byte(twimlXMLHeader))
	_, _ = w.Write(body)
}

// answerStoreError writes the reply for a store failure while serving TwiML.
func (s *Server) answerStoreError(w http.ResponseWriter, op string, err error) {
	if errors.Is(err, store.ErrNotFound) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	logging.Get(loggerName).Error(op+" failed", "error", err)
	w.WriteHeader(http.StatusInternalServerError)
}

// relayInbound is the part of a ConversationRelay message calling reads. It
// deliberately has no field for the tester's words, number, name or location:
// what is not declared is dropped on arrival.
type relayInbound struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Value     json.RawMessage `json:"value"`
	SessionID string          `json:"sessionId"`
}

// speakerState reads the on/off value of a who-is-speaking notice.
func speakerState(raw json.RawMessage) (bool, bool) {
	if len(raw) == 0 {
		return false, false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "on", "true", "started", "start":
			return true, true
		case "off", "false", "ended", "stopped", "end", "stop":
			return false, true
		}
		return false, false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b, true
	}
	return false, false
}

// silencePhase is where a live call is in the silence rule.
type silencePhase int

const (
	// phaseWaiting: after the opening statement, waiting for a quiet check time.
	phaseWaiting silencePhase = iota
	// phaseChecked: the one fixed phrase was spoken; the next quiet time ends the call.
	phaseChecked
	// phaseEnding: the goodbye was sent; the call ends once it has played.
	phaseEnding
)

// relayConn is one ConversationRelay connection and the state it shares with
// its silence loop.
type relayConn struct {
	srv    *Server
	ws     *websocket.Conn
	callID uuid.UUID

	writeMu sync.Mutex

	mu            sync.Mutex
	live          store.LiveState
	openingDone   bool
	openingAt     time.Time
	lastTesterAt  time.Time
	lastAgentAt   time.Time
	agentSpeaking bool
	phase         silencePhase
	goodbyeSentAt time.Time
	goodbyePlayed bool
	ended         bool
}

// ServeRelay checks Twilio's signature, upgrades one ConversationRelay
// connection and runs the live call from the stored state. A reconnect
// carries on from the stored state and never repeats the opening statement.
func (s *Server) ServeRelay(w http.ResponseWriter, r *http.Request) {
	// The signature is checked before anything is read from the store and
	// before the connection is accepted.
	if !s.verifyRelay(r) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	callID, err := uuid.Parse(r.URL.Query().Get(dial.CallIDQueryParam))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	call, err := s.store.GetTestCall(r.Context(), callID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		logging.Get(loggerName).Error("load call for live connection failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if call.State == store.CallStateEnded {
		w.WriteHeader(http.StatusGone)
		return
	}

	upgrader := websocket.Upgrader{
		HandshakeTimeout: setupTimeout,
		// Twilio does not send a browser Origin; the signature authenticates.
		CheckOrigin: func(*http.Request) bool { return true },
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn := &relayConn{srv: s, ws: ws, callID: callID}
	if !s.addConn(conn) {
		conn.closeWith(websocket.CloseGoingAway, "shutdown")
		return
	}
	defer s.removeConn(conn)
	defer conn.close()

	ws.SetReadLimit(maxRelayMessageBytes)

	// Setup is the first message; it carries the session id. Number, name and
	// location fields are dropped on arrival.
	_ = ws.SetReadDeadline(time.Now().Add(setupTimeout))
	setup, err := conn.readInbound()
	if err != nil || setup.Type != "setup" {
		return
	}
	_ = ws.SetReadDeadline(time.Time{})

	now := s.now()
	live, first, ok := s.startLiveState(conn, call, setup, now)
	if !ok {
		return
	}
	conn.live = live
	conn.openingDone = live.OpeningDone
	if live.OpeningDone {
		conn.openingAt = live.UpdatedAt
		if conn.openingAt.IsZero() {
			conn.openingAt = now
		}
		conn.lastAgentAt = conn.openingAt
	}

	if first {
		// The opening statement is the first thing calling sends on the
		// connection, and Twilio is told not to let speech interrupt it.
		if err := conn.sendText(OpeningStatement); err != nil {
			return
		}
	}

	loopCtx, stopLoop := context.WithCancel(context.Background())
	defer stopLoop()
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		conn.silenceLoop(loopCtx)
	}()
	conn.readLoop()
	stopLoop()
	<-loopDone
}

// startLiveState loads or creates the stored live state, updates the session
// id and returns whether this is the first connection for the call.
func (s *Server) startLiveState(conn *relayConn, call store.TestCall, setup relayInbound, now time.Time) (store.LiveState, bool, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()

	live, err := s.store.GetLiveState(ctx, conn.callID)
	first := false
	switch {
	case errors.Is(err, store.ErrNotFound):
		first = true
		live = store.LiveState{CallID: conn.callID}
	case err != nil:
		logging.Get(loggerName).Error("read live state failed", "error", err)
		return store.LiveState{}, false, false
	}
	if live.MustEndBy.IsZero() {
		live.MustEndBy = mustEndBy(call, now)
	}
	changed := first
	if setup.SessionID != "" && (live.LiveSessionID == nil || *live.LiveSessionID != setup.SessionID) {
		id := setup.SessionID
		live.LiveSessionID = &id
		changed = true
	}
	if !first && !live.OpeningDone {
		// The statement went out on the first connection and is never repeated,
		// so a reconnected call runs the silence rule from here.
		live.OpeningDone = true
		changed = true
	}
	if changed {
		live.UpdatedAt = now
		if err := s.store.SetLiveState(ctx, live); err != nil {
			logging.Get(loggerName).Error("save live state failed", "error", err)
			return store.LiveState{}, false, false
		}
	}
	return live, first, true
}

// mustEndBy is pick-up plus the call's maximum length, or now plus the hard cap
// when the record has no usable maximum.
func mustEndBy(call store.TestCall, now time.Time) time.Time {
	limit := maxCallLength
	if call.MaxSeconds > 0 {
		limit = time.Duration(call.MaxSeconds) * time.Second
	}
	start := now
	if call.PickedUpAt != nil {
		start = *call.PickedUpAt
	}
	return start.Add(limit)
}

func (s *Server) addConn(c *relayConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return false
	}
	s.conns[c] = struct{}{}
	s.wg.Add(1)
	return true
}

func (s *Server) removeConn(c *relayConn) {
	s.mu.Lock()
	if _, ok := s.conns[c]; ok {
		delete(s.conns, c)
		s.wg.Done()
	}
	s.mu.Unlock()
}

// Shutdown closes every live connection so Twilio reconnects to another
// replica, and waits until connections have closed or ctx is done.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.stopping = true
	conns := make([]*relayConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	for _, c := range conns {
		c.closeWith(websocket.CloseGoingAway, "shutdown")
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// readInbound reads one ConversationRelay message.
func (c *relayConn) readInbound() (relayInbound, error) {
	_, data, err := c.ws.ReadMessage()
	if err != nil {
		return relayInbound{}, err
	}
	var msg relayInbound
	if err := json.Unmarshal(data, &msg); err != nil {
		return relayInbound{}, err
	}
	return msg, nil
}

// readLoop reads Twilio's messages until the connection closes. Only the fact
// that the tester spoke is used; no words are kept.
func (c *relayConn) readLoop() {
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		var msg relayInbound
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		c.handleInbound(msg, c.srv.now())
	}
}

func (c *relayConn) handleInbound(msg relayInbound, now time.Time) {
	switch msg.Type {
	case "prompt", "interrupt":
		c.testerSpoke(now)
	case "info":
		c.handleInfo(msg, now)
	}
}

func (c *relayConn) handleInfo(msg relayInbound, now time.Time) {
	on, ok := speakerState(msg.Value)
	if !ok {
		return
	}
	switch strings.ToLower(strings.TrimSpace(msg.Name)) {
	case "agentspeaking":
		c.agentSpoke(on, now)
	case "clientspeaking":
		c.testerSpoke(now)
	}
}

// testerSpoke records that the tester spoke, without keeping the words, and
// cancels a pending goodbye.
func (c *relayConn) testerSpoke(now time.Time) {
	c.mu.Lock()
	if now.After(c.lastTesterAt) {
		c.lastTesterAt = now
	}
	if c.phase == phaseChecked {
		c.phase = phaseWaiting
	}
	c.mu.Unlock()
}

// agentSpoke records who-is-speaking notices. The first time the agent stops
// speaking is the end of the opening statement.
func (c *relayConn) agentSpoke(on bool, now time.Time) {
	c.mu.Lock()
	c.agentSpeaking = on
	openingFinished := false
	if !on {
		if now.After(c.lastAgentAt) {
			c.lastAgentAt = now
		}
		if !c.openingDone {
			c.openingDone = true
			c.openingAt = now
			c.live.OpeningDone = true
			openingFinished = true
		}
		if c.phase == phaseEnding {
			c.goodbyePlayed = true
		}
	}
	live := c.live
	c.mu.Unlock()

	if openingFinished {
		live.UpdatedAt = now
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if err := c.srv.store.SetLiveState(ctx, live); err != nil {
			logging.Get(loggerName).Warn("saving live state failed", "error", err)
		}
	}
}

// sendText sends one uninterruptible, complete text token to Twilio.
func (c *relayConn) sendText(token string) error {
	msg := struct {
		Type          string `json:"type"`
		Token         string `json:"token"`
		Last          bool   `json:"last"`
		Interruptible bool   `json:"interruptible"`
	}{Type: "text", Token: token, Last: true, Interruptible: false}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return c.ws.WriteJSON(msg)
}

// silenceLoop checks the silence rule against the configured clock.
func (c *relayConn) silenceLoop(ctx context.Context) {
	ticker := time.NewTicker(silencePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if c.tickSilence() {
				return
			}
		}
	}
}

// tickSilence runs one silence-rule check. It returns true when the loop
// should stop.
func (c *relayConn) tickSilence() bool {
	now := c.srv.now()
	c.mu.Lock()
	if c.ended || c.agentSpeaking || !c.openingDone || !now.Before(c.live.MustEndBy) {
		c.mu.Unlock()
		return false
	}
	type action int
	const (
		actionNone action = iota
		actionCheckPhrase
		actionGoodbye
		actionHangUp
	)
	act := actionNone
	switch c.phase {
	case phaseWaiting:
		quiet := c.quietSinceLocked()
		if now.Sub(quiet) >= c.srv.silenceCheck() {
			c.phase = phaseChecked
			c.lastAgentAt = now
			act = actionCheckPhrase
		}
	case phaseChecked:
		start := c.lastAgentAt
		if c.lastTesterAt.After(start) {
			start = c.lastTesterAt
		}
		if now.Sub(start) >= c.srv.silenceGoodbye() {
			c.phase = phaseEnding
			c.lastAgentAt = now
			c.goodbyeSentAt = now
			act = actionGoodbye
		}
	case phaseEnding:
		if c.goodbyePlayed || now.Sub(c.goodbyeSentAt) >= c.srv.silenceGoodbye() {
			c.ended = true
			act = actionHangUp
		}
	}
	c.mu.Unlock()

	switch act {
	case actionCheckPhrase:
		return c.sendText(SilenceCheckPhrase) != nil
	case actionGoodbye:
		return c.sendText(SilenceGoodbyePhrase) != nil
	case actionHangUp:
		c.hangUp()
		return true
	}
	return false
}

func (c *relayConn) quietSinceLocked() time.Time {
	q := c.openingAt
	if c.lastTesterAt.After(q) {
		q = c.lastTesterAt
	}
	if c.lastAgentAt.After(q) {
		q = c.lastAgentAt
	}
	return q
}

// hangUp ends the call through calling/callend with the reason silence.
func (c *relayConn) hangUp() {
	ctx, cancel := context.WithTimeout(context.Background(), endCallTimeout)
	defer cancel()
	if err := c.srv.ender.EndCall(ctx, c.callID, store.ReasonSilence); err != nil {
		logging.Get(loggerName).Warn("ending a silent call failed", "error", err)
	}
	// A normal close ends the call rather than triggering a reconnect.
	c.closeWith(websocket.CloseNormalClosure, "call ended")
}

// closeWith sends a close frame with the given code and closes the socket.
func (c *relayConn) closeWith(code int, reason string) {
	_ = c.ws.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(code, reason),
		time.Now().Add(writeTimeout),
	)
	_ = c.ws.Close()
}

func (c *relayConn) close() {
	_ = c.ws.Close()
}

// Compile-time check that the real store and ender satisfy the interfaces
// this package needs.
var (
	_ Store = (*store.Store)(nil)
	_ Ender = (*callend.Service)(nil)
)

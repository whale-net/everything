// Package live holds the live half of a call: Twilio ConversationRelay
// WebSocket connections, the opening statement and the silence rule. Bodies
// are stubs until the Implementation phase.
package live

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

// ErrNotImplemented marks a method whose body lands in a later phase.
var ErrNotImplemented = errors.New("calling/live: not implemented")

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
	return &Server{store: s, ender: ender, checker: checker, cfg: cfg, now: now}
}

// Register mounts the live WebSocket endpoint and the TwiML endpoint on mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+RelayPath, s.ServeRelay)
	mux.HandleFunc("POST "+TwimlPath, s.ServeTwiml)
}

// ServeTwiml answers Twilio's TwiML request for one dialled call with the
// ConversationRelay settings that make the opening statement uninterruptible,
// report speech during playback, keep partial prompts off and report who is
// speaking. The signature is checked before anything is read.
func (s *Server) ServeTwiml(w http.ResponseWriter, r *http.Request) {
	_, _ = s, r
	w.WriteHeader(http.StatusNotImplemented)
}

// ServeRelay checks Twilio's signature, upgrades one ConversationRelay
// connection and runs the live call from the stored state. A reconnect
// carries on from the stored state and never repeats the opening statement.
func (s *Server) ServeRelay(w http.ResponseWriter, r *http.Request) {
	_, _ = s, r.URL.Query().Get(dial.CallIDQueryParam)
	w.WriteHeader(http.StatusNotImplemented)
}

// Shutdown closes every live connection so Twilio reconnects to another
// replica, and waits until connections have closed or ctx is done.
func (s *Server) Shutdown(ctx context.Context) error {
	_ = ctx
	return ErrNotImplemented
}

// Compile-time check that the real store and ender satisfy the interfaces
// this package needs.
var (
	_ Store = (*store.Store)(nil)
	_ Ender = (*callend.Service)(nil)
)

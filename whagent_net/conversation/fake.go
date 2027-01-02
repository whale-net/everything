package conversation

import (
	"context"
	"fmt"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// fakeSession is one session FakeWhagent holds.
type fakeSession struct {
	id         string
	agentID    string
	onBehalfOf *whagentpb.Subject
	state      whagentpb.SessionState
	capKind    whagentpb.CapKind
	private    bool
	// pendingCap, when set, caps the session just before the next SendTurn,
	// so that send sees a session that ended under it.
	pendingCap whagentpb.CapKind
	turns      int32
	sent       []*whagentpb.SendTurnRequest
}

// snapshot copies the session into the proto the RPCs return.
func (s *fakeSession) snapshot() *whagentpb.Session {
	sess := &whagentpb.Session{
		SessionId:       s.id,
		State:           s.state,
		AgentId:         s.agentID,
		OnBehalfOf:      s.onBehalfOf,
		PrivateSessions: s.private,
	}
	if s.state == whagentpb.SessionState_SESSION_STATE_CAPPED && s.capKind != whagentpb.CapKind_CAP_KIND_UNSPECIFIED {
		kind := s.capKind
		sess.CapKind = &kind
	}
	return sess
}

// FakeWhagent is an in-memory whagent-net SessionService for host tests. It
// implements StartSession, GetSession and SendTurn; any other RPC reaches the
// nil embedded client and panics. New sessions are private unless
// SetPrivateSessions says otherwise.
type FakeWhagent struct {
	whagentpb.SessionServiceClient

	mu         sync.Mutex
	privateNew bool
	sessions   map[string]*fakeSession
	order      []string
	calls      map[string]int
	failures   map[string]error
	starts     []*whagentpb.StartSessionRequest
}

// NewFakeWhagent returns an empty FakeWhagent whose new sessions are private.
func NewFakeWhagent() *FakeWhagent {
	return &FakeWhagent{
		privateNew: true,
		sessions:   make(map[string]*fakeSession),
		calls:      make(map[string]int),
		failures:   make(map[string]error),
	}
}

// SetPrivateSessions sets private_sessions for sessions started after this call.
func (f *FakeWhagent) SetPrivateSessions(private bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.privateNew = private
}

// SetSessionPrivate sets private_sessions on an existing session; unknown ids are ignored.
func (f *FakeWhagent) SetSessionPrivate(sessionID string, private bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[sessionID]; ok {
		s.private = private
	}
}

// EndSession moves a session to state, clearing any cap kind.
func (f *FakeWhagent) EndSession(sessionID string, state whagentpb.SessionState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[sessionID]; ok {
		s.state = state
		s.capKind = whagentpb.CapKind_CAP_KIND_UNSPECIFIED
	}
}

// CapSession caps a session with kind; unknown ids are ignored.
func (f *FakeWhagent) CapSession(sessionID string, kind whagentpb.CapKind) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[sessionID]; ok {
		s.state = whagentpb.SessionState_SESSION_STATE_CAPPED
		s.capKind = kind
	}
}

// CapOnNextSend caps a session with kind just before its next SendTurn, which
// then fails with FailedPrecondition as a send to an ended session does.
func (f *FakeWhagent) CapOnNextSend(sessionID string, kind whagentpb.CapKind) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[sessionID]; ok {
		s.pendingCap = kind
	}
}

// FailRPC makes every call to method return err until it is called again with
// nil. method is the RPC name, such as "SendTurn".
func (f *FakeWhagent) FailRPC(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, method)
		return
	}
	f.failures[method] = err
}

// Calls counts calls to method, including failed ones.
func (f *FakeWhagent) Calls(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// Sessions returns the ids of started sessions, oldest first.
func (f *FakeWhagent) Sessions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.order...)
}

// StartRequests returns every StartSession request, oldest first.
func (f *FakeWhagent) StartRequests() []*whagentpb.StartSessionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*whagentpb.StartSessionRequest(nil), f.starts...)
}

// SentTurns returns the SendTurn requests accepted on sessionID, oldest first.
func (f *FakeWhagent) SentTurns(sessionID string) []*whagentpb.SendTurnRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[sessionID]; ok {
		return append([]*whagentpb.SendTurnRequest(nil), s.sent...)
	}
	return nil
}

// enter counts a call to method and returns the error FailRPC set for it.
// The caller holds f.mu.
func (f *FakeWhagent) enter(method string) error {
	f.calls[method]++
	return f.failures[method]
}

// StartSession starts a running session on behalf of the request's subject.
func (f *FakeWhagent) StartSession(_ context.Context, req *whagentpb.StartSessionRequest, _ ...grpc.CallOption) (*whagentpb.StartSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, req)
	if err := f.enter("StartSession"); err != nil {
		return nil, err
	}
	s := &fakeSession{
		id:         fmt.Sprintf("fake-session-%d", len(f.order)+1),
		agentID:    req.GetAgentId(),
		onBehalfOf: req.GetOnBehalfOf(),
		state:      whagentpb.SessionState_SESSION_STATE_RUNNING,
		private:    f.privateNew,
	}
	f.sessions[s.id] = s
	f.order = append(f.order, s.id)
	return &whagentpb.StartSessionResponse{Session: s.snapshot()}, nil
}

// GetSession returns a session's current state; NotFound for an unknown id.
func (f *FakeWhagent) GetSession(_ context.Context, req *whagentpb.GetSessionRequest, _ ...grpc.CallOption) (*whagentpb.GetSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("GetSession"); err != nil {
		return nil, err
	}
	s, ok := f.sessions[req.GetSessionId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	return &whagentpb.GetSessionResponse{Session: s.snapshot()}, nil
}

// SendTurn records a turn on a running session. A session that has ended, or
// that CapOnNextSend capped, gets FailedPrecondition and no turn.
func (f *FakeWhagent) SendTurn(_ context.Context, req *whagentpb.SendTurnRequest, _ ...grpc.CallOption) (*whagentpb.SendTurnResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter("SendTurn"); err != nil {
		return nil, err
	}
	s, ok := f.sessions[req.GetSessionId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	if s.pendingCap != whagentpb.CapKind_CAP_KIND_UNSPECIFIED {
		s.state = whagentpb.SessionState_SESSION_STATE_CAPPED
		s.capKind = s.pendingCap
		s.pendingCap = whagentpb.CapKind_CAP_KIND_UNSPECIFIED
	}
	if isEndedState(s.state) {
		return nil, status.Errorf(codes.FailedPrecondition, "session %s is already ended", s.id)
	}
	s.sent = append(s.sent, req)
	s.turns++
	return &whagentpb.SendTurnResponse{Session: s.snapshot(), Turn: s.turns}, nil
}

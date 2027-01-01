package setuphelp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

type fakeWhagentSession struct {
	id      string
	state   whagentpb.SessionState
	subject *whagentpb.Subject
	turn    int32
	events  []*whagentpb.TranscriptEvent
	nextSeq int64
}

// fakeWhagent is a hand-rolled stateful whagentpb.SessionServiceClient. Only
// the four RPCs setuphelp uses are implemented; any other call reaches the
// embedded nil interface and panics.
type fakeWhagent struct {
	whagentpb.SessionServiceClient

	mu     sync.Mutex
	calls  []string
	starts []*whagentpb.StartSessionRequest

	sessions map[string]*fakeWhagentSession
	nextID   int

	startErr          error
	sendTurnErr       error
	notFoundOnce      bool
	getSessionErr     error
	readTranscriptErr error
	transcriptPage    int

	sendInputs []string
}

func newFakeWhagent() *fakeWhagent {
	return &fakeWhagent{sessions: make(map[string]*fakeWhagentSession)}
}

func (f *fakeWhagent) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeWhagent) setStartErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startErr = err
}

func (f *fakeWhagent) setSendTurnErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendTurnErr = err
}

func (f *fakeWhagent) setGetSessionErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getSessionErr = err
}

func (f *fakeWhagent) setReadTranscriptErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readTranscriptErr = err
}

func (f *fakeWhagent) setNotFoundOnce() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notFoundOnce = true
}

func (f *fakeWhagent) setTranscriptPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transcriptPage = n
}

func (f *fakeWhagent) setSessionState(id string, state whagentpb.SessionState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sess := f.sessions[id]; sess != nil {
		sess.state = state
	}
}

func (f *fakeWhagent) deleteSession(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, id)
}

func (f *fakeWhagent) appendEvent(id string, ev *whagentpb.TranscriptEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sess := f.sessions[id]
	if sess == nil {
		return
	}
	ev.Seq = sess.nextSeq
	sess.nextSeq++
	sess.events = append(sess.events, ev)
}

func (f *fakeWhagent) sessionIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.sessions))
	for id := range f.sessions {
		out = append(out, id)
	}
	return out
}

func (f *fakeWhagent) inputs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sendInputs...)
}

func (f *fakeWhagent) startsFor() []*whagentpb.StartSessionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*whagentpb.StartSessionRequest(nil), f.starts...)
}

func (f *fakeWhagent) StartSession(ctx context.Context, in *whagentpb.StartSessionRequest, _ ...grpc.CallOption) (*whagentpb.StartSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "StartSession")
	f.starts = append(f.starts, in)
	if f.startErr != nil {
		return nil, f.startErr
	}
	f.nextID++
	id := fmt.Sprintf("whagent-session-%d", f.nextID)
	sess := &fakeWhagentSession{
		id:      id,
		state:   whagentpb.SessionState_SESSION_STATE_AWAITING_INPUT,
		subject: in.GetOnBehalfOf(),
	}
	f.sessions[id] = sess
	return &whagentpb.StartSessionResponse{Session: &whagentpb.Session{
		SessionId:  id,
		State:      sess.state,
		AgentId:    in.GetAgentId(),
		OnBehalfOf: in.GetOnBehalfOf(),
	}}, nil
}

func (f *fakeWhagent) SendTurn(ctx context.Context, in *whagentpb.SendTurnRequest, _ ...grpc.CallOption) (*whagentpb.SendTurnResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "SendTurn")
	f.sendInputs = append(f.sendInputs, in.GetInput())
	if f.notFoundOnce {
		f.notFoundOnce = false
		return nil, status.Error(codes.NotFound, "session disappeared")
	}
	if f.sendTurnErr != nil {
		return nil, f.sendTurnErr
	}
	sess := f.sessions[in.GetSessionId()]
	if sess == nil {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	sess.turn++
	sess.events = append(sess.events,
		&whagentpb.TranscriptEvent{
			Seq:     sess.nextSeq,
			Turn:    sess.turn,
			Type:    "user_message",
			Payload: mustPayload(map[string]string{"role": "user", "content": in.GetInput()}),
		},
		&whagentpb.TranscriptEvent{
			Seq:     sess.nextSeq + 1,
			Turn:    sess.turn,
			Type:    "assistant_message",
			Payload: mustPayload(map[string]string{"role": "assistant", "content": "reply: " + in.GetInput()}),
		},
	)
	sess.nextSeq += 2
	sess.state = whagentpb.SessionState_SESSION_STATE_AWAITING_INPUT
	return &whagentpb.SendTurnResponse{
		Session: &whagentpb.Session{SessionId: sess.id, State: sess.state},
		Turn:    sess.turn,
	}, nil
}

func (f *fakeWhagent) GetSession(ctx context.Context, in *whagentpb.GetSessionRequest, _ ...grpc.CallOption) (*whagentpb.GetSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "GetSession")
	if f.getSessionErr != nil {
		return nil, f.getSessionErr
	}
	sess := f.sessions[in.GetSessionId()]
	if sess == nil {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	return &whagentpb.GetSessionResponse{Session: &whagentpb.Session{
		SessionId:  sess.id,
		State:      sess.state,
		OnBehalfOf: sess.subject,
	}}, nil
}

func (f *fakeWhagent) ReadTranscript(ctx context.Context, in *whagentpb.ReadTranscriptRequest, _ ...grpc.CallOption) (*whagentpb.ReadTranscriptResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "ReadTranscript")
	if f.readTranscriptErr != nil {
		return nil, f.readTranscriptErr
	}
	sess := f.sessions[in.GetSessionId()]
	if sess == nil {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	var out []*whagentpb.TranscriptEvent
	for _, ev := range sess.events {
		if ev.GetSeq() < in.GetFromSeq() {
			continue
		}
		out = append(out, ev)
		if f.transcriptPage > 0 && len(out) >= f.transcriptPage {
			break
		}
	}
	next := in.GetFromSeq()
	if len(out) > 0 {
		next = out[len(out)-1].GetSeq() + 1
	}
	return &whagentpb.ReadTranscriptResponse{Events: out, NextFromSeq: next}, nil
}

func mustPayload(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

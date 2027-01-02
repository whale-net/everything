package fakes

import (
	"context"
	"fmt"
	"net"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// WhagentNet is a fake whagent-net SessionService that records every start
// and stop it receives.
type WhagentNet struct {
	whagentpb.UnimplementedSessionServiceServer

	listener net.Listener
	server   *grpc.Server

	mu           sync.Mutex
	started      []*whagentpb.StartSessionRequest
	stopped      []*whagentpb.StopSessionRequest
	private      bool
	refuseStarts bool
	nextID       int
}

// NewWhagentNet starts a fake gRPC server on a free local port. Agents are
// private until SetSessionsPrivate says otherwise. The caller must call Close.
func NewWhagentNet() (*WhagentNet, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	w := &WhagentNet{listener: l, server: grpc.NewServer(), private: true}
	whagentpb.RegisterSessionServiceServer(w.server, w)
	go func() { _ = w.server.Serve(l) }()
	return w, nil
}

// Addr is the host:port to give calling's gRPC client.
func (w *WhagentNet) Addr() string { return w.listener.Addr().String() }

// SetSessionsPrivate sets the privacy flag that GetAgent reports.
func (w *WhagentNet) SetSessionsPrivate(private bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.private = private
}

// RefuseStarts, when on, makes every later StartSession fail with
// PERMISSION_DENIED.
func (w *WhagentNet) RefuseStarts(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.refuseStarts = on
}

// Started returns a copy of every start request received so far.
func (w *WhagentNet) Started() []*whagentpb.StartSessionRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*whagentpb.StartSessionRequest(nil), w.started...)
}

// Stopped returns a copy of every stop request received so far.
func (w *WhagentNet) Stopped() []*whagentpb.StopSessionRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*whagentpb.StopSessionRequest(nil), w.stopped...)
}

// Close stops the server.
func (w *WhagentNet) Close() { w.server.Stop() }

// GetAgent reports the agent with the configured privacy flag.
func (w *WhagentNet) GetAgent(_ context.Context, req *whagentpb.GetAgentRequest) (*whagentpb.GetAgentResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return &whagentpb.GetAgentResponse{Current: &whagentpb.AgentDefinition{
		AgentId:         req.GetAgentId(),
		PrivateSessions: w.private,
	}}, nil
}

// StartSession records the start and returns a running session, or refuses.
func (w *WhagentNet) StartSession(_ context.Context, req *whagentpb.StartSessionRequest) (*whagentpb.StartSessionResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.started = append(w.started, req)
	if w.refuseStarts {
		return nil, status.Error(codes.PermissionDenied, "refused")
	}
	w.nextID++
	return &whagentpb.StartSessionResponse{Session: &whagentpb.Session{
		SessionId:  fmt.Sprintf("ws-%04d", w.nextID),
		State:      whagentpb.SessionState_SESSION_STATE_RUNNING,
		AgentId:    req.GetAgentId(),
		OnBehalfOf: req.GetOnBehalfOf(),
	}}, nil
}

// StopSession records the stop and returns the stopped session.
func (w *WhagentNet) StopSession(_ context.Context, req *whagentpb.StopSessionRequest) (*whagentpb.StopSessionResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = append(w.stopped, req)
	return &whagentpb.StopSessionResponse{Session: &whagentpb.Session{
		SessionId: req.GetSessionId(),
		State:     whagentpb.SessionState_SESSION_STATE_STOPPED,
	}}, nil
}

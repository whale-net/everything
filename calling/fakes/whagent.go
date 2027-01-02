package fakes

import (
	"net"
	"sync"

	"google.golang.org/grpc"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// WhagentNet is a fake whagent-net SessionService that records every start
// and stop it receives.
type WhagentNet struct {
	whagentpb.UnimplementedSessionServiceServer

	listener net.Listener
	server   *grpc.Server

	mu      sync.Mutex
	started []*whagentpb.StartSessionRequest
	stopped []*whagentpb.StopSessionRequest
}

// NewWhagentNet starts a fake gRPC server on a free local port. The caller
// must call Close.
func NewWhagentNet() (*WhagentNet, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	w := &WhagentNet{listener: l, server: grpc.NewServer()}
	whagentpb.RegisterSessionServiceServer(w.server, w)
	go func() { _ = w.server.Serve(l) }()
	return w, nil
}

// Addr is the host:port to give calling's gRPC client.
func (w *WhagentNet) Addr() string { return w.listener.Addr().String() }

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

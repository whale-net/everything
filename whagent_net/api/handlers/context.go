package handlers

import (
	"context"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetContext is the read-only Context API's single RPC: it serves explicit
// ordered ID lists and single-head parent chains off the shared
// session.CachingContextStore wired onto SessionServer. Any authenticated
// caller may read any session, matching GetSession/ReadTranscript.
func (s *SessionServer) GetContext(ctx context.Context, req *pb.GetContextRequest) (*pb.GetContextResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetContext not implemented")
}

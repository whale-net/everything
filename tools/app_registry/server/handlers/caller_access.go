package handlers

import (
	"context"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetCallerAccess reports the caller's recognised roles and, per
// non-archived environment, whether Promote's role check would pass.
func (s *EnvironmentServer) GetCallerAccess(ctx context.Context, req *pb.GetCallerAccessRequest) (*pb.GetCallerAccessResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetCallerAccess is not implemented yet")
}

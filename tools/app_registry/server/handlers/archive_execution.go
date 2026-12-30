package handlers

import (
	"context"

	"go.temporal.io/sdk/client"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
)

// WithTemporalClient configures the Temporal client used to check active
// archive runs and start archive execution workflows (FR-10, FR-15).
func WithTemporalClient(c client.Client) ArtifactServerOption {
	return func(s *ArtifactServer) { s.temporal = c }
}

// ExecuteArchivePlan starts the approved archive deletion execution for a
// plan selection. Scaffold placeholder: implementation adds the Temporal
// active-run lockout check and workflow start.
func (s *ArtifactServer) ExecuteArchivePlan(ctx context.Context, req *pb.ExecuteArchivePlanRequest) (*pb.ExecuteArchivePlanResponse, error) {
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return nil, err
	}
	if req.ArchivePlanId == "" {
		return nil, status.Error(codes.InvalidArgument, "archive_plan_id is required")
	}
	return nil, status.Error(codes.Unimplemented, "ExecuteArchivePlan not implemented")
}

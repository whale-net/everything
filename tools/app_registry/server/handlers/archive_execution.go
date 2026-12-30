package handlers

import (
	"context"
	"errors"
	"log/slog"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	temporallib "github.com/whale-net/everything/libs/go/temporal"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/worker/archive"
)

// WithTemporalClient configures the Temporal client used to check active
// archive runs and start archive execution workflows (FR-10, FR-15).
func WithTemporalClient(c client.Client) ArtifactServerOption {
	return func(s *ArtifactServer) { s.temporal = c }
}

// ExecuteArchivePlan starts the approved archive deletion execution for a
// plan selection. The fixed execution workflow id acts as the run lockout:
// an active run reported by Temporal rejects new requests with AlreadyExists
// (FR-10, FR-15).
func (s *ArtifactServer) ExecuteArchivePlan(ctx context.Context, req *pb.ExecuteArchivePlanRequest) (*pb.ExecuteArchivePlanResponse, error) {
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return nil, err
	}
	if req.ArchivePlanId == "" {
		return nil, status.Error(codes.InvalidArgument, "archive_plan_id is required")
	}
	if s.temporal == nil {
		return nil, status.Error(codes.Unavailable, "archive execution requires a Temporal client")
	}

	active, err := temporallib.CheckActiveRun(ctx, s.temporal, archive.ExecutionWorkflowID, "")
	if err != nil {
		archiveLog.Error("failed to check active archive run",
			slog.String("archive_plan_id", req.ArchivePlanId),
			slog.String("error", err.Error()),
		)
		return nil, status.Errorf(codes.Unavailable, "check active archive run: %v", err)
	}
	if active.Active {
		return nil, status.Errorf(codes.AlreadyExists,
			"archive execution is already running (workflow %s, run %s)",
			archive.ExecutionWorkflowID, archiveActiveRunID(active))
	}

	input := archive.ExecutionWorkflowInput{
		ArchivePlanID:       req.ArchivePlanId,
		ArchiveCandidateIDs: req.GetArchiveCandidateIds(),
		TriggeredBy:         actorFromCtx(ctx),
	}
	run, err := s.temporal.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        archive.ExecutionWorkflowID,
		TaskQueue: archive.TaskQueue,
	}, archive.ArchiveExecutionWorkflow, input)
	if err != nil {
		var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &alreadyStarted) {
			return nil, status.Errorf(codes.AlreadyExists,
				"archive execution is already running (workflow %s)", archive.ExecutionWorkflowID)
		}
		archiveLog.Error("failed to start archive execution workflow",
			slog.String("archive_plan_id", req.ArchivePlanId),
			slog.String("error", err.Error()),
		)
		return nil, status.Errorf(codes.Internal, "start archive execution workflow: %v", err)
	}

	workflowID := archive.ExecutionWorkflowID
	if run != nil && run.GetID() != "" {
		workflowID = run.GetID()
	}
	archiveLog.Info("archive execution started",
		slog.String("archive_plan_id", req.ArchivePlanId),
		slog.String("workflow_id", workflowID),
		slog.Int("candidate_count", len(req.GetArchiveCandidateIds())),
		slog.String("actor", input.TriggeredBy),
	)
	return &pb.ExecuteArchivePlanResponse{TemporalWorkflowId: workflowID}, nil
}

func archiveActiveRunID(active temporallib.ActiveRunStatus) string {
	if active.Run == nil {
		return ""
	}
	return active.Run.RunID
}

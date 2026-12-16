package handlers

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/githubactions"
)

// GitHubActionsReader is the read-only GitHub Actions surface the failure-log
// read needs; *githubactions.Client satisfies it, tests supply a fake.
type GitHubActionsReader interface {
	RunJobs(ctx context.Context, runID int64) ([]githubactions.Job, error)
	JobLog(ctx context.Context, jobID int64) (string, error)
}

var _ GitHubActionsReader = (*githubactions.Client)(nil)

// ReleaseServerOption configures optional ReleaseServer dependencies.
type ReleaseServerOption func(*ReleaseServer)

// WithGitHubActions sets the client GetReleaseFailureLogs reads runs and logs
// through. Without it every failed build reports the credential as missing.
func WithGitHubActions(gh GitHubActionsReader) ReleaseServerOption {
	return func(s *ReleaseServer) { s.github = gh }
}

// failureLogTailLines is how many trailing lines of the failing step's log
// are returned.
const failureLogTailLines = 200

// GetReleaseFailureLogs returns, per failed build of a release run, the
// failing job, step and log tail, or the reason the log is unavailable.
// Unauthenticated, same as GetRelease.
func (s *ReleaseServer) GetReleaseFailureLogs(ctx context.Context, req *pb.GetReleaseFailureLogsRequest) (*pb.GetReleaseFailureLogsResponse, error) {
	if req.GetReleaseRunId() == "" {
		return nil, status.Error(codes.InvalidArgument, "release_run_id is required")
	}
	return nil, status.Error(codes.Unimplemented, "GetReleaseFailureLogs is not implemented yet")
}

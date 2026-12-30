package handlers

import (
	"testing"

	"github.com/stretchr/testify/mock"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/mocks"
	"google.golang.org/grpc/codes"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	"github.com/whale-net/everything/tools/app_registry/worker/archive"
)

func archiveDescribeResponse(status enumspb.WorkflowExecutionStatus, runID string) *workflowservice.DescribeWorkflowExecutionResponse {
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Execution: &commonpb.WorkflowExecution{
				WorkflowId: archive.ExecutionWorkflowID,
				RunId:      runID,
			},
			Type:      &commonpb.WorkflowType{Name: "ArchiveExecutionWorkflow"},
			TaskQueue: archive.TaskQueue,
			Status:    status,
		},
	}
}

// TestExecuteArchivePlan_RejectsWhenTemporalReportsActiveRun proves the
// server-side run lockout: an active execution workflow in Temporal rejects
// new archive execution requests with AlreadyExists and never starts a second
// workflow (FR-15).
func TestExecuteArchivePlan_RejectsWhenTemporalReportsActiveRun(t *testing.T) {
	tc := &mocks.Client{}
	tc.On("DescribeWorkflowExecution", mock.Anything, archive.ExecutionWorkflowID, "").
		Return(archiveDescribeResponse(enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, "run-active"), nil)

	srv := NewArtifactServer(fake.New(), WithTemporalClient(tc))
	_, err := srv.ExecuteArchivePlan(ctxWithRoles(auth.RoleAdmin), &pb.ExecuteArchivePlanRequest{
		ArchivePlanId:       "plan-1",
		ArchiveCandidateIds: []string{"cand-1"},
	})
	requireCode(t, err, codes.AlreadyExists, "ExecuteArchivePlan while a run is active")
	tc.AssertNotCalled(t, "ExecuteWorkflow", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

// TestExecuteArchivePlan_StartsWorkflowWhenNoActiveRun proves the non-locked
// path still starts the execution workflow when Temporal reports no active
// run.
func TestExecuteArchivePlan_StartsWorkflowWhenNoActiveRun(t *testing.T) {
	tc := &mocks.Client{}
	tc.On("DescribeWorkflowExecution", mock.Anything, archive.ExecutionWorkflowID, "").
		Return(nil, serviceerror.NewNotFound("workflow execution not found"))
	run := &mocks.WorkflowRun{}
	run.On("GetID").Return(archive.ExecutionWorkflowID)
	tc.On("ExecuteWorkflow", mock.Anything, mock.MatchedBy(func(opts client.StartWorkflowOptions) bool {
		return opts.ID == archive.ExecutionWorkflowID && opts.TaskQueue == archive.TaskQueue
	}), mock.Anything, mock.Anything).Return(run, nil)

	srv := NewArtifactServer(fake.New(), WithTemporalClient(tc))
	resp, err := srv.ExecuteArchivePlan(ctxWithRoles(auth.RoleAdmin), &pb.ExecuteArchivePlanRequest{
		ArchivePlanId: "plan-1",
	})
	if err != nil {
		t.Fatalf("ExecuteArchivePlan: %v", err)
	}
	if resp.TemporalWorkflowId != archive.ExecutionWorkflowID {
		t.Fatalf("TemporalWorkflowId = %q, want %q", resp.TemporalWorkflowId, archive.ExecutionWorkflowID)
	}
	tc.AssertExpectations(t)
}

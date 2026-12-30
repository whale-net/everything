package temporal

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

type activeRunFakeDescriber struct {
	resp *workflowservice.DescribeWorkflowExecutionResponse
	err  error

	gotWorkflowID string
	gotRunID      string
}

func (f *activeRunFakeDescriber) DescribeWorkflowExecution(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	f.gotWorkflowID = workflowID
	f.gotRunID = runID
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func activeRunTestResponse(status enumspb.WorkflowExecutionStatus) *workflowservice.DescribeWorkflowExecutionResponse {
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Execution: &commonpb.WorkflowExecution{
				WorkflowId: "wf-1",
				RunId:      "run-1",
			},
			Type:      &commonpb.WorkflowType{Name: "MyWorkflow"},
			TaskQueue: "my-queue",
			Status:    status,
		},
	}
}

func TestCheckActiveRun_Running(t *testing.T) {
	fake := &activeRunFakeDescriber{resp: activeRunTestResponse(enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING)}

	status, err := CheckActiveRun(context.Background(), fake, "wf-1", "run-1")
	require.NoError(t, err)
	require.True(t, status.Active)
	require.NotNil(t, status.Run)
	require.Equal(t, "wf-1", status.Run.WorkflowID)
	require.Equal(t, "run-1", status.Run.RunID)
	require.Equal(t, "MyWorkflow", status.Run.WorkflowType)
	require.Equal(t, "my-queue", status.Run.TaskQueue)
	require.Equal(t, enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, status.Run.Status)
	require.Equal(t, "wf-1", fake.gotWorkflowID)
	require.Equal(t, "run-1", fake.gotRunID)
}

func TestCheckActiveRun_CompletedIsInactiveWithMetadata(t *testing.T) {
	fake := &activeRunFakeDescriber{resp: activeRunTestResponse(enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED)}

	status, err := CheckActiveRun(context.Background(), fake, "wf-1", "run-1")
	require.NoError(t, err)
	require.False(t, status.Active)
	require.NotNil(t, status.Run)
	require.Equal(t, enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED, status.Run.Status)
}

func TestCheckActiveRun_NotFoundIsInactive(t *testing.T) {
	fake := &activeRunFakeDescriber{err: serviceerror.NewNotFound("missing")}

	status, err := CheckActiveRun(context.Background(), fake, "wf-1", "run-1")
	require.NoError(t, err)
	require.False(t, status.Active)
	require.Nil(t, status.Run)
}

func TestCheckActiveRun_ErrorPropagates(t *testing.T) {
	fake := &activeRunFakeDescriber{err: errors.New("frontend unavailable")}

	_, err := CheckActiveRun(context.Background(), fake, "wf-1", "run-1")
	require.Error(t, err)
}

func TestCheckActiveRun_RequiresWorkflowID(t *testing.T) {
	_, err := CheckActiveRun(context.Background(), &activeRunFakeDescriber{}, "", "")
	require.Error(t, err)
}

func TestCheckActiveScheduleRun_Active(t *testing.T) {
	handle := &fakeScheduleHandle{
		current: client.ScheduleDescription{
			Info: client.ScheduleInfo{
				RunningWorkflows: []client.ScheduleWorkflowExecution{
					{WorkflowID: "wf-sched-1", FirstExecutionRunID: "run-sched-1"},
				},
			},
		},
	}
	schedules := &fakeScheduleClient{handle: handle}

	status, err := CheckActiveScheduleRun(context.Background(), schedules, "sched-1")
	require.NoError(t, err)
	require.True(t, status.Active)
	require.NotNil(t, status.Run)
	require.Equal(t, "wf-sched-1", status.Run.WorkflowID)
	require.Equal(t, "run-sched-1", status.Run.RunID)
	require.Equal(t, "sched-1", status.Run.ScheduleID)
}

func TestCheckActiveScheduleRun_Idle(t *testing.T) {
	handle := &fakeScheduleHandle{}
	schedules := &fakeScheduleClient{handle: handle}

	status, err := CheckActiveScheduleRun(context.Background(), schedules, "sched-1")
	require.NoError(t, err)
	require.False(t, status.Active)
	require.Nil(t, status.Run)
}

func TestCheckActiveScheduleRun_NotFoundIsInactive(t *testing.T) {
	handle := &fakeScheduleHandle{describeErr: serviceerror.NewNotFound("missing")}
	schedules := &fakeScheduleClient{handle: handle}

	status, err := CheckActiveScheduleRun(context.Background(), schedules, "sched-1")
	require.NoError(t, err)
	require.False(t, status.Active)
	require.Nil(t, status.Run)
}

func TestCheckActiveScheduleRun_RequiresScheduleID(t *testing.T) {
	_, err := CheckActiveScheduleRun(context.Background(), &fakeScheduleClient{}, "")
	require.Error(t, err)
}

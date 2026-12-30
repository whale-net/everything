package temporal

import (
	"context"
	"errors"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

// WorkflowExecutionDescriber is the narrow slice of client.Client needed to
// query a workflow execution's current state.
type WorkflowExecutionDescriber interface {
	DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
}

// ActiveRunInfo describes a currently-active workflow run for display.
type ActiveRunInfo struct {
	WorkflowID   string
	RunID        string
	WorkflowType string
	TaskQueue    string
	Status       enumspb.WorkflowExecutionStatus
	StartTime    time.Time
	ScheduleID   string
}

// ActiveRunStatus reports whether a run is currently active.
type ActiveRunStatus struct {
	Active bool
	Run    *ActiveRunInfo
}

// CheckActiveRun queries Temporal directly to report whether the given
// workflow run is currently running.
func CheckActiveRun(ctx context.Context, describer WorkflowExecutionDescriber, workflowID, runID string) (ActiveRunStatus, error) {
	return ActiveRunStatus{}, errors.New("not implemented")
}

// CheckActiveScheduleRun queries Temporal directly to report whether the
// given schedule currently has a running workflow.
func CheckActiveScheduleRun(ctx context.Context, schedules client.ScheduleClient, scheduleID string) (ActiveRunStatus, error) {
	return ActiveRunStatus{}, errors.New("not implemented")
}

package temporal

import (
	"context"
	"errors"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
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
// workflow run is currently running. A run that Temporal reports as
// NotFound is reported as inactive rather than as an error.
func CheckActiveRun(ctx context.Context, describer WorkflowExecutionDescriber, workflowID, runID string) (ActiveRunStatus, error) {
	if describer == nil {
		return ActiveRunStatus{}, errors.New("temporal: CheckActiveRun requires a describer")
	}
	if workflowID == "" {
		return ActiveRunStatus{}, errors.New("temporal: CheckActiveRun requires a workflowID")
	}

	resp, err := describer.DescribeWorkflowExecution(ctx, workflowID, runID)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return ActiveRunStatus{Active: false}, nil
		}
		return ActiveRunStatus{}, fmt.Errorf("describe workflow %q: %w", workflowID, err)
	}

	info := resp.GetWorkflowExecutionInfo()
	if info == nil {
		return ActiveRunStatus{Active: false}, nil
	}

	execution := info.GetExecution()
	run := &ActiveRunInfo{
		WorkflowID:   execution.GetWorkflowId(),
		RunID:        execution.GetRunId(),
		WorkflowType: info.GetType().GetName(),
		TaskQueue:    info.GetTaskQueue(),
		Status:       info.GetStatus(),
		StartTime:    info.GetStartTime().AsTime(),
	}
	if run.WorkflowID == "" {
		run.WorkflowID = workflowID
	}
	if run.RunID == "" {
		run.RunID = runID
	}

	return ActiveRunStatus{
		Active: run.Status == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		Run:    run,
	}, nil
}

// CheckActiveScheduleRun queries Temporal directly to report whether the
// given schedule currently has a running workflow. A schedule that Temporal
// reports as NotFound is reported as inactive rather than as an error.
func CheckActiveScheduleRun(ctx context.Context, schedules client.ScheduleClient, scheduleID string) (ActiveRunStatus, error) {
	if schedules == nil {
		return ActiveRunStatus{}, errors.New("temporal: CheckActiveScheduleRun requires a schedule client")
	}
	if scheduleID == "" {
		return ActiveRunStatus{}, errors.New("temporal: CheckActiveScheduleRun requires a scheduleID")
	}

	description, err := schedules.GetHandle(ctx, scheduleID).Describe(ctx)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return ActiveRunStatus{Active: false}, nil
		}
		return ActiveRunStatus{}, fmt.Errorf("describe schedule %q: %w", scheduleID, err)
	}

	running := description.Info.RunningWorkflows
	if len(running) == 0 {
		return ActiveRunStatus{Active: false}, nil
	}

	first := running[0]
	return ActiveRunStatus{
		Active: true,
		Run: &ActiveRunInfo{
			WorkflowID: first.WorkflowID,
			RunID:      first.FirstExecutionRunID,
			ScheduleID: scheduleID,
		},
	}, nil
}

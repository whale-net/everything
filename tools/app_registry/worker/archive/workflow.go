// Package archive implements the pure Temporal workflows for daily archive
// retention evaluation and human-approved per-resource deletion fan-out
// (FR-9, FR-10, FR-11).
package archive

import (
	"context"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	sdktemporal "go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	temporallib "github.com/whale-net/everything/libs/go/temporal"
	"github.com/whale-net/everything/tools/app_registry/retention"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/worker/archivedelete"
	"github.com/whale-net/everything/tools/app_registry/worker/writeback"
)

// TaskQueue is the Temporal task queue archive workflows and activities run
// on, shared with the existing app-registry worker workflows.
const TaskQueue = writeback.TaskQueue

// Stable workflow and schedule identifiers. Temporal is the single source of
// truth for active-run lockout (FR-15), so these IDs are shared with server
// handlers and the admin UI.
const (
	EvaluationScheduleID    = "app-registry-archive-evaluation"
	EvaluationWorkflowID    = "app-registry-archive-evaluation"
	ExecutionWorkflowID     = "app-registry-archive-execution"
	ExecutionChildIDPrefix  = "app-registry-archive-resource"
	DefaultMaxConcurrency   = 4
	DefaultScheduleInterval = 24 * time.Hour
)

// Activity names dispatched by the archive workflows. Activities are
// addressed by string name so the Activities interface, not a concrete
// implementation, is the workflow boundary.
const (
	ActivityLoadRetentionSnapshot       = "LoadRetentionSnapshot"
	ActivityRecordArchivePlan           = "RecordArchivePlan"
	ActivityCreateArchiveRun            = "CreateArchiveRun"
	ActivityRevalidateArchiveCandidate  = "RevalidateArchiveCandidate"
	ActivityDeleteArchiveCandidate      = "DeleteArchiveCandidate"
	ActivityRecordArchiveRunItemOutcome = "RecordArchiveRunItemOutcome"
	ActivityCompleteArchiveRun          = "CompleteArchiveRun"
)

// EvaluationWorkflowInput is the input for one retention evaluation run. A
// manual or backfill run uses the same workflow with a non-schedule trigger
// kind and an optional historical evaluation time.
type EvaluationWorkflowInput struct {
	TriggerKind     repository.ArchivePlanTrigger
	TriggeredBy     string
	Now             time.Time
	RetentionConfig retention.Config
}

// EvaluationWorkflowResult identifies the accumulated candidate plan created
// by an evaluation run. Evaluation never mutates artifact state or deletes
// backing storage (FR-9).
type EvaluationWorkflowResult struct {
	Plan           repository.ArchivePlan
	CandidateCount int32
}

// RecordArchivePlanResult is RecordArchivePlan's output.
type RecordArchivePlanResult struct {
	PlanID         string
	CandidateCount int32
}

// ExecutionWorkflowInput is the human-approved selection a parent execution
// workflow fans out (FR-10). Empty ArchiveCandidateIDs means every candidate
// on the plan was approved.
type ExecutionWorkflowInput struct {
	ArchivePlanID       string
	ArchiveCandidateIDs []string
	TriggeredBy         string
	MaxConcurrency      int
}

// ArchiveRunWorkItem pairs a persisted run item with the candidate snapshot
// its child workflow re-validates and deletes.
type ArchiveRunWorkItem struct {
	Item      repository.ArchiveRunItem
	Candidate repository.ArchiveCandidate
}

// CreateArchiveRunResult is CreateArchiveRun's output.
type CreateArchiveRunResult struct {
	RunID string
	Items []ArchiveRunWorkItem
}

// ExecutionWorkflowResult is the terminal per-item outcome collection of an
// archive execution run.
type ExecutionWorkflowResult struct {
	ArchiveRunID string
	Status       repository.ArchiveRunStatus
	Outcomes     []ResourceWorkflowResult
}

// ResourceWorkflowInput is one per-resource child workflow's input.
type ResourceWorkflowInput struct {
	ArchiveRunID     string
	ArchiveRunItemID string
	Candidate        repository.ArchiveCandidate
}

// ResourceWorkflowResult is one child workflow's terminal outcome.
type ResourceWorkflowResult struct {
	ArchiveRunItemID string
	ArtifactID       string
	Status           repository.ArchiveRunItemStatus
	Reason           string
}

// RevalidationResult reports whether a candidate is still eligible for
// deletion immediately before deleting it (FR-3, FR-8).
type RevalidationResult struct {
	Skip   bool
	Reason string
}

// RecordItemOutcomeInput is RecordArchiveRunItemOutcome's input.
type RecordItemOutcomeInput struct {
	ArchiveRunID     string
	ArchiveRunItemID string
	ArtifactID       string
	Status           repository.ArchiveRunItemStatus
	Reason           string
}

// CompleteArchiveRunInput is CompleteArchiveRun's input.
type CompleteArchiveRunInput struct {
	ArchiveRunID string
	Status       repository.ArchiveRunStatus
}

// ArchiveActivities is the activity boundary archive workflows dispatch to.
type ArchiveActivities interface {
	LoadRetentionSnapshot(ctx context.Context, in EvaluationWorkflowInput) (*retention.Snapshot, error)
	RecordArchivePlan(ctx context.Context, in EvaluationWorkflowInput, result *retention.Result) (*RecordArchivePlanResult, error)
	CreateArchiveRun(ctx context.Context, in ExecutionWorkflowInput) (*CreateArchiveRunResult, error)
	RevalidateArchiveCandidate(ctx context.Context, candidate repository.ArchiveCandidate) (RevalidationResult, error)
	DeleteArchiveCandidate(ctx context.Context, candidate repository.ArchiveCandidate) (archivedelete.DeleteResult, error)
	RecordArchiveRunItemOutcome(ctx context.Context, in RecordItemOutcomeInput) error
	CompleteArchiveRun(ctx context.Context, in CompleteArchiveRunInput) (*repository.ArchiveRun, error)
}

func evaluationActivityOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Minute,
		RetryPolicy: &sdktemporal.RetryPolicy{
			MaximumAttempts: 3,
		},
	}
}

func resourceActivityOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &sdktemporal.RetryPolicy{
			MaximumAttempts: 3,
		},
	}
}

// ArchiveEvaluationWorkflow loads a read-only retention snapshot, evaluates
// the policy in-memory, and persists the resulting candidate plan for human
// inspection. It never deletes backing storage (FR-9).
func ArchiveEvaluationWorkflow(ctx workflow.Context, in EvaluationWorkflowInput) (*EvaluationWorkflowResult, error) {
	actCtx := workflow.WithActivityOptions(ctx, evaluationActivityOptions())

	var snapshot retention.Snapshot
	if err := workflow.ExecuteActivity(actCtx, ActivityLoadRetentionSnapshot, in).Get(actCtx, &snapshot); err != nil {
		return nil, err
	}

	evaluated, err := retention.Evaluate(in.RetentionConfig, snapshot)
	if err != nil {
		return nil, fmt.Errorf("evaluate retention policy: %w", err)
	}

	var recorded RecordArchivePlanResult
	if err := workflow.ExecuteActivity(actCtx, ActivityRecordArchivePlan, in, evaluated).Get(actCtx, &recorded); err != nil {
		return nil, err
	}

	return &EvaluationWorkflowResult{
		Plan: repository.ArchivePlan{
			ArchivePlanID:  recorded.PlanID,
			CandidateCount: recorded.CandidateCount,
		},
		CandidateCount: recorded.CandidateCount,
	}, nil
}

// ArchiveExecutionWorkflow persists an execution run for the approved
// selection, fans out one deterministic child workflow per resource using the
// shared helper with bounded concurrency and at-most-once semantics, and
// records the terminal run status (FR-10, FR-11).
func ArchiveExecutionWorkflow(ctx workflow.Context, in ExecutionWorkflowInput) (*ExecutionWorkflowResult, error) {
	actCtx := workflow.WithActivityOptions(ctx, evaluationActivityOptions())

	var created CreateArchiveRunResult
	if err := workflow.ExecuteActivity(actCtx, ActivityCreateArchiveRun, in).Get(actCtx, &created); err != nil {
		return nil, err
	}

	items := make([]temporallib.ChildWorkflowFanOutItem, 0, len(created.Items))
	for _, work := range created.Items {
		items = append(items, temporallib.ChildWorkflowFanOutItem{
			Key: work.Item.ArtifactID,
			Args: []interface{}{ResourceWorkflowInput{
				ArchiveRunID:     created.RunID,
				ArchiveRunItemID: work.Item.ArchiveRunItemID,
				Candidate:        work.Candidate,
			}},
		})
	}

	maxConcurrency := in.MaxConcurrency
	if maxConcurrency <= 0 {
		maxConcurrency = DefaultMaxConcurrency
	}

	outcomes, err := temporallib.FanOutChildWorkflows(ctx, temporallib.ChildWorkflowFanOutOptions{
		Workflow:              ArchiveResourceWorkflow,
		WorkflowIDPrefix:      ExecutionChildIDPrefix + "-" + created.RunID,
		MaxConcurrency:        maxConcurrency,
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		ChildWorkflowOptions: workflow.ChildWorkflowOptions{
			WorkflowExecutionTimeout: 10 * time.Minute,
		},
	}, items)
	if err != nil {
		_, _ = completeRun(actCtx, created.RunID, repository.ArchiveRunStatusFailed)
		return nil, err
	}

	results := make([]ResourceWorkflowResult, 0, len(outcomes))
	var succeeded, failed, skipped int32
	for i, outcome := range outcomes {
		work := created.Items[i]
		result := decodeResourceWorkflowResult(outcome, work)
		if outcome.Err != nil {
			result.Status = repository.ArchiveRunItemStatusFailed
			result.Reason = outcome.Err.Error()
			_ = workflow.ExecuteActivity(actCtx, ActivityRecordArchiveRunItemOutcome, RecordItemOutcomeInput{
				ArchiveRunID:     created.RunID,
				ArchiveRunItemID: work.Item.ArchiveRunItemID,
				ArtifactID:       work.Item.ArtifactID,
				Status:           result.Status,
				Reason:           result.Reason,
			}).Get(actCtx, nil)
		}
		switch result.Status {
		case repository.ArchiveRunItemStatusSucceeded:
			succeeded++
		case repository.ArchiveRunItemStatusSkipped:
			skipped++
		default:
			failed++
		}
		results = append(results, result)
	}

	status := repository.ArchiveRunStatusSucceeded
	switch {
	case failed == 0:
		status = repository.ArchiveRunStatusSucceeded
	case succeeded == 0 && skipped == 0:
		status = repository.ArchiveRunStatusFailed
	default:
		status = repository.ArchiveRunStatusPartialFailure
	}
	if _, err := completeRun(actCtx, created.RunID, status); err != nil {
		return nil, err
	}

	return &ExecutionWorkflowResult{
		ArchiveRunID: created.RunID,
		Status:       status,
		Outcomes:     results,
	}, nil
}

func completeRun(actCtx workflow.Context, runID string, status repository.ArchiveRunStatus) (*repository.ArchiveRun, error) {
	var run repository.ArchiveRun
	if err := workflow.ExecuteActivity(actCtx, ActivityCompleteArchiveRun, CompleteArchiveRunInput{
		ArchiveRunID: runID,
		Status:       status,
	}).Get(actCtx, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

func decodeResourceWorkflowResult(outcome temporallib.ChildWorkflowFanOutOutcome, work ArchiveRunWorkItem) ResourceWorkflowResult {
	result := ResourceWorkflowResult{
		ArchiveRunItemID: work.Item.ArchiveRunItemID,
		ArtifactID:       work.Item.ArtifactID,
		Status:           repository.ArchiveRunItemStatusFailed,
	}
	if outcome.Result == nil {
		return result
	}
	if typed, ok := outcome.Result.(ResourceWorkflowResult); ok {
		return typed
	}
	if typed, ok := outcome.Result.(*ResourceWorkflowResult); ok && typed != nil {
		return *typed
	}
	if fields, ok := outcome.Result.(map[string]interface{}); ok {
		if v, ok := fields["Status"].(string); ok && v != "" {
			result.Status = repository.ArchiveRunItemStatus(v)
		}
		if v, ok := fields["Reason"].(string); ok {
			result.Reason = v
		}
		if v, ok := fields["ArchiveRunItemID"].(string); ok && v != "" {
			result.ArchiveRunItemID = v
		}
		if v, ok := fields["ArtifactID"].(string); ok && v != "" {
			result.ArtifactID = v
		}
	}
	return result
}

// ArchiveResourceWorkflow re-validates a single candidate immediately before
// deletion, deletes its backing object, and records the per-item outcome.
// Protection skips are clean terminal results; deletion failures are recorded
// without stopping sibling children (FR-3, FR-8, FR-11).
func ArchiveResourceWorkflow(ctx workflow.Context, in ResourceWorkflowInput) (ResourceWorkflowResult, error) {
	actCtx := workflow.WithActivityOptions(ctx, resourceActivityOptions())

	var protection RevalidationResult
	if err := workflow.ExecuteActivity(actCtx, ActivityRevalidateArchiveCandidate, in.Candidate).Get(actCtx, &protection); err != nil {
		return recordResourceOutcome(actCtx, in, repository.ArchiveRunItemStatusFailed, fmt.Sprintf("revalidate candidate: %v", err))
	}
	if protection.Skip {
		return recordResourceOutcome(actCtx, in, repository.ArchiveRunItemStatusSkipped, protection.Reason)
	}

	var deleted archivedelete.DeleteResult
	if err := workflow.ExecuteActivity(actCtx, ActivityDeleteArchiveCandidate, in.Candidate).Get(actCtx, &deleted); err != nil {
		return recordResourceOutcome(actCtx, in, repository.ArchiveRunItemStatusFailed, err.Error())
	}
	if deleted.Status == archivedelete.OutcomeSkipped {
		return recordResourceOutcome(actCtx, in, repository.ArchiveRunItemStatusSkipped, deleted.SkipReason)
	}
	return recordResourceOutcome(actCtx, in, repository.ArchiveRunItemStatusSucceeded, "")
}

func recordResourceOutcome(actCtx workflow.Context, in ResourceWorkflowInput, status repository.ArchiveRunItemStatus, reason string) (ResourceWorkflowResult, error) {
	result := ResourceWorkflowResult{
		ArchiveRunItemID: in.ArchiveRunItemID,
		ArtifactID:       in.Candidate.ArtifactID,
		Status:           status,
		Reason:           reason,
	}
	recordCtx := workflow.WithActivityOptions(actCtx, evaluationActivityOptions())
	if err := workflow.ExecuteActivity(recordCtx, ActivityRecordArchiveRunItemOutcome, RecordItemOutcomeInput{
		ArchiveRunID:     in.ArchiveRunID,
		ArchiveRunItemID: in.ArchiveRunItemID,
		ArtifactID:       in.Candidate.ArtifactID,
		Status:           status,
		Reason:           reason,
	}).Get(recordCtx, nil); err != nil {
		result.Status = repository.ArchiveRunItemStatusFailed
		result.Reason = fmt.Sprintf("record outcome: %v", err)
		return result, err
	}
	return result, nil
}

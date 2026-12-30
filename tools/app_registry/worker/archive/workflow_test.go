package archive

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/tools/app_registry/retention"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/worker/archivedelete"
)

func registerArchiveActivityStubs(env *testsuite.TestWorkflowEnvironment) {
	env.RegisterActivityWithOptions(func(context.Context, EvaluationWorkflowInput) (*retention.Snapshot, error) {
		return &retention.Snapshot{}, nil
	}, activity.RegisterOptions{Name: ActivityLoadRetentionSnapshot})
	env.RegisterActivityWithOptions(func(context.Context, EvaluationWorkflowInput, *retention.Result) (*RecordArchivePlanResult, error) {
		return &RecordArchivePlanResult{}, nil
	}, activity.RegisterOptions{Name: ActivityRecordArchivePlan})
	env.RegisterActivityWithOptions(func(context.Context, ExecutionWorkflowInput) (*CreateArchiveRunResult, error) {
		return &CreateArchiveRunResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCreateArchiveRun})
	env.RegisterActivityWithOptions(func(context.Context, repository.ArchiveCandidate) (RevalidationResult, error) {
		return RevalidationResult{}, nil
	}, activity.RegisterOptions{Name: ActivityRevalidateArchiveCandidate})
	env.RegisterActivityWithOptions(func(context.Context, repository.ArchiveCandidate) (archivedelete.DeleteResult, error) {
		return archivedelete.DeleteResult{}, nil
	}, activity.RegisterOptions{Name: ActivityDeleteArchiveCandidate})
	env.RegisterActivityWithOptions(func(context.Context, RecordItemOutcomeInput) error {
		return nil
	}, activity.RegisterOptions{Name: ActivityRecordArchiveRunItemOutcome})
	env.RegisterActivityWithOptions(func(context.Context, CompleteArchiveRunInput) (*repository.ArchiveRun, error) {
		return &repository.ArchiveRun{}, nil
	}, activity.RegisterOptions{Name: ActivityCompleteArchiveRun})
}

func archiveWorkItems(ids ...string) []ArchiveRunWorkItem {
	items := make([]ArchiveRunWorkItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, ArchiveRunWorkItem{
			Item: repository.ArchiveRunItem{
				ArchiveRunItemID: "item-" + id,
				ArtifactID:       id,
				StorageBackend:   repository.StorageBackendGHCR,
			},
			Candidate: repository.ArchiveCandidate{
				ArchiveCandidateID: "cand-" + id,
				ArtifactID:         id,
				StorageBackend:     repository.StorageBackendGHCR,
				TargetReference:    "ghcr.io/acme/app:" + id,
			},
		})
	}
	return items
}

// TestArchiveEvaluationWorkflow_RecordsPlanWithoutDeleting proves the daily
// evaluation only loads a snapshot, evaluates in-memory, and records the
// candidate plan -- it never invokes a deletion activity (FR-9).
func TestArchiveEvaluationWorkflow_RecordsPlanWithoutDeleting(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerArchiveActivityStubs(env)

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	in := EvaluationWorkflowInput{
		TriggerKind:     repository.ArchivePlanTriggerSchedule,
		TriggeredBy:     "temporal-schedule",
		Now:             now,
		RetentionConfig: retention.DefaultConfig(),
	}
	snapshot := &retention.Snapshot{Now: now}

	var order []string
	env.OnActivity(ActivityLoadRetentionSnapshot, mock.Anything, in).
		Return(snapshot, nil).Once().
		Run(func(mock.Arguments) { order = append(order, ActivityLoadRetentionSnapshot) })
	env.OnActivity(ActivityRecordArchivePlan, mock.Anything, in, mock.MatchedBy(func(r *retention.Result) bool {
		return r != nil && len(r.Candidates) == 0 && r.Plan.Status == repository.ArchivePlanStatusAccumulated
	})).Return(&RecordArchivePlanResult{PlanID: "plan-1", CandidateCount: 0}, nil).Once().
		Run(func(mock.Arguments) { order = append(order, ActivityRecordArchivePlan) })

	deleted := false
	env.OnActivity(ActivityDeleteArchiveCandidate, mock.Anything, mock.Anything).
		Return(archivedelete.DeleteResult{}, nil).Maybe().
		Run(func(mock.Arguments) { deleted = true })

	env.ExecuteWorkflow(ArchiveEvaluationWorkflow, in)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)

	var got EvaluationWorkflowResult
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, "plan-1", got.Plan.ArchivePlanID)
	require.Equal(t, int32(0), got.CandidateCount)
	require.Equal(t, []string{ActivityLoadRetentionSnapshot, ActivityRecordArchivePlan}, order)
	require.False(t, deleted, "evaluation must never delete backing artifacts")
}

// TestRegisterEvaluationSchedule_OverlapPrevention proves the daily schedule
// is created with SKIP overlap prevention and the evaluation workflow action.
func TestRegisterEvaluationSchedule_OverlapPrevention(t *testing.T) {
	schedules := &scopeFakeScheduleClient{handle: &scopeFakeScheduleHandle{describeErr: &serviceerror.NotFound{}}}
	in := EvaluationWorkflowInput{TriggerKind: repository.ArchivePlanTriggerSchedule}

	err := RegisterEvaluationSchedule(context.Background(), schedules, in, EvaluationScheduleConfig{})
	require.NoError(t, err)
	require.Len(t, schedules.createCalls, 1)

	opts := schedules.createCalls[0]
	require.Equal(t, EvaluationScheduleID, opts.ID)
	require.Equal(t, enumspb.SCHEDULE_OVERLAP_POLICY_SKIP, opts.Overlap)
	require.Len(t, opts.Spec.Intervals, 1)
	require.Equal(t, DefaultScheduleInterval, opts.Spec.Intervals[0].Every)
	action, ok := opts.Action.(*client.ScheduleWorkflowAction)
	require.True(t, ok, "schedule action must be a workflow action")
	require.NotNil(t, action.Workflow)
	require.Len(t, action.Args, 1)
	scheduledInput, ok := action.Args[0].(EvaluationWorkflowInput)
	require.True(t, ok, "schedule action must carry EvaluationWorkflowInput")
	require.Equal(t, repository.ArchivePlanTriggerSchedule, scheduledInput.TriggerKind)
	require.Equal(t, retention.DefaultConfig(), scheduledInput.RetentionConfig)

	// Re-registering against an existing schedule must patch its overlap and
	// interval instead of leaving the old policy in place.
	existing := &client.ScheduleDescription{Schedule: client.Schedule{
		Spec:   &client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Hour}}},
		Action: &client.ScheduleWorkflowAction{Workflow: ArchiveEvaluationWorkflow},
		Policy: &client.SchedulePolicies{Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE},
	}}
	schedules = &scopeFakeScheduleClient{handle: &scopeFakeScheduleHandle{id: EvaluationScheduleID, current: *existing}}
	err = RegisterEvaluationSchedule(context.Background(), schedules, in, EvaluationScheduleConfig{})
	require.NoError(t, err)
	require.Len(t, schedules.createCalls, 0)
	require.Equal(t, 1, schedules.handle.updateCalls)
	require.NotNil(t, schedules.handle.applied)
	require.Equal(t, enumspb.SCHEDULE_OVERLAP_POLICY_SKIP, schedules.handle.applied.Policy.Overlap)
	require.Equal(t, DefaultScheduleInterval, schedules.handle.applied.Spec.Intervals[0].Every)
}

// scopeFakeScheduleClient and scopeFakeScheduleHandle are minimal fakes for
// the parts of client.ScheduleClient that RegisterEvaluationSchedule uses.
type scopeFakeScheduleClient struct {
	client.ScheduleClient

	createCalls []client.ScheduleOptions
	handle      *scopeFakeScheduleHandle
}

func (f *scopeFakeScheduleClient) Create(_ context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
	f.createCalls = append(f.createCalls, options)
	return f.handle, nil
}

func (f *scopeFakeScheduleClient) GetHandle(_ context.Context, scheduleID string) client.ScheduleHandle {
	if f.handle == nil {
		f.handle = &scopeFakeScheduleHandle{id: scheduleID}
	}
	return f.handle
}

type scopeFakeScheduleHandle struct {
	client.ScheduleHandle

	id          string
	current     client.ScheduleDescription
	describeErr error
	updateCalls int
	applied     *client.Schedule
}

func (h *scopeFakeScheduleHandle) Describe(_ context.Context) (*client.ScheduleDescription, error) {
	if h.describeErr != nil {
		return nil, h.describeErr
	}
	return &h.current, nil
}

func (h *scopeFakeScheduleHandle) Update(_ context.Context, options client.ScheduleUpdateOptions) error {
	h.updateCalls++
	result, err := options.DoUpdate(client.ScheduleUpdateInput{Description: h.current})
	if err != nil {
		return err
	}
	h.applied = result.Schedule
	return nil
}

// TestArchiveExecutionWorkflow_FanOutBoundedConcurrency proves the parent
// workflow fans out one child per approved item with bounded concurrency and
// reports a succeeded run when every child archives cleanly (FR-10).
func TestArchiveExecutionWorkflow_FanOutBoundedConcurrency(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerArchiveActivityStubs(env)
	env.RegisterWorkflow(ArchiveResourceWorkflow)

	in := ExecutionWorkflowInput{ArchivePlanID: "plan-1", MaxConcurrency: 2}
	items := archiveWorkItems("a1", "a2", "a3", "a4", "a5")

	env.OnActivity(ActivityCreateArchiveRun, mock.Anything, in).
		Return(&CreateArchiveRunResult{RunID: "run-1", Items: items}, nil).Once()

	var mu sync.Mutex
	active, maxActive := 0, 0
	env.OnActivity(ActivityRevalidateArchiveCandidate, mock.Anything, mock.Anything).
		Return(RevalidationResult{}, nil).
		Run(func(mock.Arguments) {
			mu.Lock()
			active++
			if active > maxActive {
				maxActive = active
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
		})
	env.OnActivity(ActivityDeleteArchiveCandidate, mock.Anything, mock.Anything).
		Return(archivedelete.DeleteResult{Status: archivedelete.OutcomeDeleted}, nil)
	env.OnActivity(ActivityRecordArchiveRunItemOutcome, mock.Anything, mock.Anything).Return(nil)
	env.OnActivity(ActivityCompleteArchiveRun, mock.Anything, mock.MatchedBy(func(arg CompleteArchiveRunInput) bool {
		return arg.ArchiveRunID == "run-1" && arg.Status == repository.ArchiveRunStatusSucceeded
	})).Return(&repository.ArchiveRun{ArchiveRunID: "run-1", Status: repository.ArchiveRunStatusSucceeded}, nil).Once()

	env.ExecuteWorkflow(ArchiveExecutionWorkflow, in)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)

	var got ExecutionWorkflowResult
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, repository.ArchiveRunStatusSucceeded, got.Status)
	require.Len(t, got.Outcomes, 5)
	for _, outcome := range got.Outcomes {
		require.Equal(t, repository.ArchiveRunItemStatusSucceeded, outcome.Status)
	}
	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, maxActive, 1)
	require.LessOrEqual(t, maxActive, 2, "at most MaxConcurrency children may be active at once")
}

// TestArchiveExecutionWorkflow_PartialFailureContinuesAndRecordsReasons
// proves a protected item is skipped without deletion, a deletion failure
// does not stop sibling items, and the parent records the failure reason and
// partial-failure run status (FR-3, FR-8, FR-11).
func TestArchiveExecutionWorkflow_PartialFailureContinuesAndRecordsReasons(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerArchiveActivityStubs(env)
	env.RegisterWorkflow(ArchiveResourceWorkflow)

	in := ExecutionWorkflowInput{ArchivePlanID: "plan-1", MaxConcurrency: 2}
	items := archiveWorkItems("a1", "a2", "a3", "a4")

	env.OnActivity(ActivityCreateArchiveRun, mock.Anything, in).
		Return(&CreateArchiveRunResult{RunID: "run-1", Items: items}, nil).Once()

	env.OnActivity(ActivityRevalidateArchiveCandidate, mock.Anything,
		mock.MatchedBy(func(c repository.ArchiveCandidate) bool { return c.ArtifactID == "a2" })).
		Return(RevalidationResult{Skip: true, Reason: "artifact is preserved"}, nil)
	env.OnActivity(ActivityRevalidateArchiveCandidate, mock.Anything,
		mock.MatchedBy(func(c repository.ArchiveCandidate) bool { return c.ArtifactID != "a2" })).
		Return(RevalidationResult{}, nil)

	var mu sync.Mutex
	var deleted []string
	env.OnActivity(ActivityDeleteArchiveCandidate, mock.Anything,
		mock.MatchedBy(func(c repository.ArchiveCandidate) bool { return c.ArtifactID != "a3" })).
		Return(archivedelete.DeleteResult{Status: archivedelete.OutcomeDeleted}, nil).
		Run(func(args mock.Arguments) {
			c := args.Get(1).(repository.ArchiveCandidate)
			mu.Lock()
			deleted = append(deleted, c.ArtifactID)
			mu.Unlock()
		})
	env.OnActivity(ActivityDeleteArchiveCandidate, mock.Anything,
		mock.MatchedBy(func(c repository.ArchiveCandidate) bool { return c.ArtifactID == "a3" })).
		Return(archivedelete.DeleteResult{}, errors.New("storage unavailable"))

	var recorded []RecordItemOutcomeInput
	env.OnActivity(ActivityRecordArchiveRunItemOutcome, mock.Anything, mock.Anything).
		Return(nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			recorded = append(recorded, args.Get(1).(RecordItemOutcomeInput))
			mu.Unlock()
		})
	env.OnActivity(ActivityCompleteArchiveRun, mock.Anything, mock.MatchedBy(func(arg CompleteArchiveRunInput) bool {
		return arg.ArchiveRunID == "run-1" && arg.Status == repository.ArchiveRunStatusPartialFailure
	})).Return(&repository.ArchiveRun{ArchiveRunID: "run-1", Status: repository.ArchiveRunStatusPartialFailure}, nil).Once()

	env.ExecuteWorkflow(ArchiveExecutionWorkflow, in)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)

	var got ExecutionWorkflowResult
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, repository.ArchiveRunStatusPartialFailure, got.Status)
	require.Len(t, got.Outcomes, 4)

	byArtifact := map[string]ResourceWorkflowResult{}
	for _, o := range got.Outcomes {
		byArtifact[o.ArtifactID] = o
	}
	require.Equal(t, repository.ArchiveRunItemStatusSucceeded, byArtifact["a1"].Status)
	require.Equal(t, repository.ArchiveRunItemStatusSkipped, byArtifact["a2"].Status)
	require.Equal(t, "artifact is preserved", byArtifact["a2"].Reason)
	require.Equal(t, repository.ArchiveRunItemStatusFailed, byArtifact["a3"].Status)
	require.Contains(t, byArtifact["a3"].Reason, "storage unavailable")
	require.Equal(t, repository.ArchiveRunItemStatusSucceeded, byArtifact["a4"].Status)

	mu.Lock()
	defer mu.Unlock()
	require.NotContains(t, deleted, "a2", "protected item must never be handed to deletion")
	require.ElementsMatch(t, []string{"a1", "a4"}, deleted)

	var failedRecord *RecordItemOutcomeInput
	for i := range recorded {
		if recorded[i].ArtifactID == "a3" {
			failedRecord = &recorded[i]
		}
	}
	require.NotNil(t, failedRecord, "failure outcome must be recorded")
	require.Equal(t, repository.ArchiveRunItemStatusFailed, failedRecord.Status)
	require.Contains(t, failedRecord.Reason, "storage unavailable")
}

// TestArchiveResourceWorkflow_RetrySkipsAlreadyArchived proves a retry of a
// previously archived item re-validates to a clean skip and never calls the
// delete activity again (FR-11).
func TestArchiveResourceWorkflow_RetrySkipsAlreadyArchived(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerArchiveActivityStubs(env)

	candidate := repository.ArchiveCandidate{
		ArchiveCandidateID: "cand-a1",
		ArtifactID:         "a1",
		StorageBackend:     repository.StorageBackendGHCR,
	}
	in := ResourceWorkflowInput{ArchiveRunID: "run-1", ArchiveRunItemID: "item-a1", Candidate: candidate}

	env.OnActivity(ActivityRevalidateArchiveCandidate, mock.Anything, candidate).
		Return(RevalidationResult{Skip: true, Reason: "artifact is already archived"}, nil).Once()
	deleted := false
	env.OnActivity(ActivityDeleteArchiveCandidate, mock.Anything, mock.Anything).
		Return(archivedelete.DeleteResult{}, nil).Maybe().
		Run(func(mock.Arguments) { deleted = true })
	var recorded RecordItemOutcomeInput
	env.OnActivity(ActivityRecordArchiveRunItemOutcome, mock.Anything, mock.Anything).
		Return(nil).Once().
		Run(func(args mock.Arguments) { recorded = args.Get(1).(RecordItemOutcomeInput) })

	env.ExecuteWorkflow(ArchiveResourceWorkflow, in)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)

	var got ResourceWorkflowResult
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, repository.ArchiveRunItemStatusSkipped, got.Status)
	require.Equal(t, "artifact is already archived", got.Reason)
	require.False(t, deleted, "already-archived retry must not delete again")
	require.Equal(t, repository.ArchiveRunItemStatusSkipped, recorded.Status)
	require.Equal(t, "artifact is already archived", recorded.Reason)
}

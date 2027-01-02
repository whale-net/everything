package main

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

// activityInFlight appends a scheduled and started ActivityTask with no
// completion: the activity a worker was running when it died. Replay never
// re-runs the activity body, so only the command shape matters here.
func (b *historyFixtureBuilder) activityInFlight(name string) {
	scheduledID := b.nextEventID()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   scheduledID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{
			ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId:   strconv.FormatInt(scheduledID, 10),
				ActivityType: &commonpb.ActivityType{Name: name},
				TaskQueue:    &taskqueuepb.TaskQueue{Name: TaskQueue},
			},
		},
	})
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{
			ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: scheduledID},
		},
	})
}

// activityWithPayloads is activity() for a result already encoded as
// Payloads, so a fixture can carry the exact bytes an older worker recorded
// rather than whatever the current struct would encode to.
func (b *historyFixtureBuilder) activityWithPayloads(name string, resultPayloads *commonpb.Payloads) {
	scheduledID := b.nextEventID()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   scheduledID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{
			ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId:   strconv.FormatInt(scheduledID, 10),
				ActivityType: &commonpb.ActivityType{Name: name},
				TaskQueue:    &taskqueuepb.TaskQueue{Name: TaskQueue},
			},
		},
	})
	startedID := b.nextEventID()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   startedID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{
			ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: scheduledID},
		},
	})
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{
			ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
				ScheduledEventId: scheduledID,
				StartedEventId:   startedID,
				Result:           resultPayloads,
			},
		},
	})
}

// preUsageRecordingCallModelPayloads encodes result as a CallModel activity
// result written before UsageRecorded existed: the same JSON with that key
// absent. Decoding it must leave UsageRecorded false, so the turn commits
// add its cost exactly as they did before on-arrival recording.
func preUsageRecordingCallModelPayloads(t *testing.T, result CallModelResult) *commonpb.Payloads {
	t.Helper()
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	delete(fields, "UsageRecorded")

	payloads, err := converter.GetDefaultDataConverter().ToPayloads(fields)
	require.NoError(t, err)

	var decoded CallModelResult
	require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(payloads, &decoded))
	require.False(t, decoded.UsageRecorded, "a result without the key must decode as unrecorded")
	return payloads
}

// turnInFlightAfterToolIterationHistory records one turn up to its second
// model call, which was scheduled and started when the worker died. The
// first model call's result is firstCall, so the caller picks its encoding.
// The prefix mirrors TestSessionWorkflow_ReplayRecordedHistory_WithToolLoop
// (markers included), minus that fixture's completed tail.
func turnInFlightAfterToolIterationHistory(t *testing.T, firstCall *commonpb.Payloads) *historypb.History {
	t.Helper()
	dc := converter.GetDefaultDataConverter()
	sessionID := testSessionID()

	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: sessionID})
	require.NoError(t, err)
	signalPayload, err := dc.ToPayloads(SendTurnSignal{Input: "hello"})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)

	completedID := b.decision()
	b.marker("session-workflow-status-transitions", 1, completedID)
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.signal(SignalSendTurn, signalPayload)
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	completedID = b.decision()
	b.marker("session-workflow-cap-enforcement", 1, completedID)
	b.activity(ActivityResolveAgentDefinition, ResolveAgentDefinitionResult{Model: "replay-model"})

	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})

	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	b.decision()
	b.activityWithPayloads(ActivityCallModel, firstCall)

	completedID = b.decision()
	b.marker("session-workflow-tool-loop", 1, completedID)
	b.activity(ActivityDispatchTool, DispatchToolResult{Result: tools.Result{
		ToolCallID: "call-1", Name: "search", Content: "3 results found", IsError: false,
	}})

	b.decision()
	b.activity(ActivityCommitToolLoopIteration, CommitToolLoopIterationResult{
		PromptTokens: 12, CompletionTokens: 4, CostUSD: 0.01,
	})

	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.02})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New(), uuid.New()}})

	// The loop's second model call: scheduled and started, never completed.
	b.decision()
	b.activityInFlight(ActivityCallModel)

	return b.build()
}

// replaySessionWorkflowHistory replays h against the current SessionWorkflow
// code and fails the test on any non-determinism error.
func replaySessionWorkflowHistory(t *testing.T, h *historypb.History, why string) {
	t.Helper()
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, h), why)
}

// TestSessionWorkflow_ReplayRecordedHistory_TurnInFlightBeforeUsageRecording_NoNonDeterminismError
// is the pre-change durability guard for model_call_usage: a turn in flight
// when the on-arrival recording shipped, whose first model response was
// recorded by the older worker (no UsageRecorded in its result), must still
// replay against the current SessionWorkflow code.
func TestSessionWorkflow_ReplayRecordedHistory_TurnInFlightBeforeUsageRecording_NoNonDeterminismError(t *testing.T) {
	firstCall := preUsageRecordingCallModelPayloads(t, CallModelResult{Response: llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: `{"query":"hello"}`}},
	}})

	replaySessionWorkflowHistory(t, turnInFlightAfterToolIterationHistory(t, firstCall),
		"the current SessionWorkflow code must replay a turn in flight recorded before model_call_usage existed (NFR1/FR4)")
}

// TestSessionWorkflow_ReplayRecordedHistory_TurnInFlightUsageRecorded_NoNonDeterminismError
// is the forward counterpart: the same in-flight turn, but with the first
// response already recorded on arrival (UsageRecorded true), must replay
// too. Recording changes what the commits add, not which activities run.
func TestSessionWorkflow_ReplayRecordedHistory_TurnInFlightUsageRecorded_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	firstCall, err := dc.ToPayloads(CallModelResult{
		Response: llm.Response{
			Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
			ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: `{"query":"hello"}`}},
		},
		UsageRecorded: true,
	})
	require.NoError(t, err)

	replaySessionWorkflowHistory(t, turnInFlightAfterToolIterationHistory(t, firstCall),
		"the current SessionWorkflow code must replay a turn in flight whose response was recorded on arrival without a non-determinism error")
}

// A started CallModel can complete with usage after Temporal receives the cancellation request.
func TestRunTurn_ReplayStopWaitsForUnrecordedModelCharge(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	input, err := dc.ToPayloads(SessionWorkflowInput{SessionID: testSessionID()})
	require.NoError(t, err)
	charged := session.TurnUsage{Model: "replay-model", CostUSD: 0.02, PromptTokens: 3}
	result, err := dc.ToPayloads(CallModelResult{UnrecordedUsage: &charged, Failure: "context canceled"})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("StopUsageReplay", TaskQueue, input)
	b.marker(stoppedTurnUsageChangeID, 1, b.decision())
	b.activity(ActivityResolveAgentDefinition, ResolveAgentDefinitionResult{Model: charged.Model})
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{})
	b.decision()
	b.activityInFlight(ActivityCallModel)
	scheduled, started := b.events[len(b.events)-2].EventId, b.events[len(b.events)-1].EventId
	b.signal(SignalStop, nil)
	cancelDecision := b.decision()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_CANCEL_REQUESTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCancelRequestedEventAttributes{
			ActivityTaskCancelRequestedEventAttributes: &historypb.ActivityTaskCancelRequestedEventAttributes{
				ScheduledEventId: scheduled, WorkflowTaskCompletedEventId: cancelDecision,
			},
		},
	})
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{
			ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
				ScheduledEventId: scheduled, StartedEventId: started, Result: result,
			},
		},
	})
	b.workflowCompleted()

	var outcome turnOutcome
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context, in SessionWorkflowInput) error {
		ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)
		var err error
		outcome, err = runTurn(ctx, workflow.GetSignalChannel(ctx, SignalStop), in.SessionID, 1, SendTurnSignal{}, workflow.GetLogger(ctx))
		return err
	}, workflow.RegisterOptions{Name: "StopUsageReplay"})
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, b.build()))
	require.True(t, outcome.stopped)
	require.NotNil(t, outcome.stoppedUsage)
	require.Equal(t, &charged, outcome.stoppedUsage.UnrecordedUsage)
}

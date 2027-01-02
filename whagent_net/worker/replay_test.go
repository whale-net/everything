// Durability/NFR1 guard (issue #2114's Testing phase): replay a recorded
// workflow history against the current SessionWorkflow code via
// worker.WorkflowReplayer and assert it replays without a non-determinism
// error. This is the test workflow.go's package doc comment (NFR1
// section) points at as the standing check that
// workflow.GetVersion-gated edits stay compatible with a run whose
// history predates them -- part of this package's normal `bazel test`
// set, not a one-off debugging tool.
//
// The fixture below is a hand-built *historypb.History for one real
// SessionWorkflow run (one full turn, then back to blocking on the next
// signal) using only public go.temporal.io/api types -- there is no
// live-Temporal-server dependency here (see historyFixtureBuilder's doc
// comment for why, and for the precedent this reimplements from the
// Temporal Go SDK's own replay tests).
//
// To add a history, write a Test func that calls newHistoryFixtureBuilder() and
// its started/marker/signal/activity/timer helpers in the order the run emitted
// events, then replays build() via worker.NewWorkflowReplayer. Fixtures pin the
// event shape of a past run: add a new one rather than editing an existing one.
package main

import (
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

// Marker event field names for a workflow.GetVersion call, mirroring the
// Temporal Go SDK's own (unexported) versionMarkerName/
// versionMarkerChangeIDName/versionMarkerDataName constants
// (internal/internal_command_state_machine.go). These are part of the
// wire history schema every SDK version agrees on, not SDK-internal-only
// naming -- the SDK's own replay tests
// (internal/internal_worker_test.go's createTestEventVersionMarker) hard-
// code the same values; there is no public constant to import instead.
const (
	replayVersionMarkerName              = "Version"
	replayVersionMarkerChangeID          = "change-id"
	replayVersionMarkerData              = "version"
	replayVersionMarkerSearchAttrUpdated = "version-search-attribute-updated"
)

// historyFixtureBuilder builds a *historypb.History one real Temporal
// workflow task at a time, auto-numbering event IDs so the fixture below
// reads as "what happened, in order" instead of requiring hand-counted
// event IDs. Modeled on the Temporal Go SDK's own replay test fixtures
// (internal/internal_worker_test.go's createTestEvent* helpers and
// createHistoryForGetVersionTests), reimplemented here with only public
// go.temporal.io/api types since the SDK's own helpers are unexported and
// this package has no other way to construct a *historypb.History without
// a live Temporal server (which this repo has no test dependency on --
// see worker/BUILD.bazel; this fixture is what makes the durability
// guard a fast, hermetic `bazel test` rather than something that needs
// Docker/a running Temporal cluster).
type historyFixtureBuilder struct {
	events []*historypb.HistoryEvent
	nextID int64
}

func newHistoryFixtureBuilder() *historyFixtureBuilder {
	return &historyFixtureBuilder{nextID: 1}
}

func (b *historyFixtureBuilder) nextEventID() int64 {
	id := b.nextID
	b.nextID++
	return id
}

func (b *historyFixtureBuilder) started(workflowType, taskQueue string, input *commonpb.Payloads) {
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{
			WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
				WorkflowType: &commonpb.WorkflowType{Name: workflowType},
				TaskQueue:    &taskqueuepb.TaskQueue{Name: taskQueue},
				Input:        input,
			},
		},
	})
}

// decision appends one full WorkflowTaskScheduled/Started/Completed
// triple -- one replayed workflow task whose commands are all resolved by
// the events that follow (activity/marker calls below) -- and returns the
// WorkflowTaskCompleted event's ID.
func (b *historyFixtureBuilder) decision() int64 {
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:    b.nextEventID(),
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
	})
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED,
	})
	completedID := b.nextEventID()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:    completedID,
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{}},
	})
	return completedID
}

// openDecision appends a WorkflowTaskScheduled/Started pair with no
// matching Completed event -- the "currently in-progress, not yet
// recorded" decision every open (still-running) workflow's history tail
// legitimately ends with. Left deliberately dangling: whatever the
// replayed workflow code does from here (for SessionWorkflow: nothing --
// it is back to blocking on its signal channel) is the *next* decision,
// not yet reflected in any history event, so nothing needs to match it.
// Mirrors the Temporal Go SDK's own
// TestReplayWorkflowHistory_IncompleteWorkflowExecution and is what makes
// this fixture an honest snapshot of a long-lived, still-open session
// (FR4) rather than a synthetic "completed" run SessionWorkflow would
// never actually produce mid-session.
func (b *historyFixtureBuilder) openDecision() {
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:    b.nextEventID(),
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
	})
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED,
	})
}

// marker appends a workflow.GetVersion Marker event for changeID/version,
// attributed to the workflow task that recorded it (workflowTaskCompletedID).
// Deliberately not paired with an UpsertWorkflowSearchAttributes event --
// this marker's optional "version-search-attribute-updated" detail is set
// to false specifically so the SDK's own event-ID prediction
// (internal_command_state_machine.go's
// incrementNextCommandEventIDIfVersionMarker, which reorders and consumes
// GetVersion marker events before predicting where the next *real*
// command will land in history) skips exactly one slot for this marker,
// not two. The Temporal Go SDK's replay matcher
// (internal/internal_task_handlers.go's skipDeterministicCheckForEvent)
// separately always skips a versionMarkerName MarkerRecorded event when
// comparing replayed commands against history regardless -- GetVersion
// never re-emits a marker command on replay once the changeID is already
// resolved from history, so there is nothing for this event to match
// against either way; the only thing that actually needs to line up is
// the event-ID bookkeeping above.
func (b *historyFixtureBuilder) marker(changeID string, version int, workflowTaskCompletedID int64) {
	dc := converter.GetDefaultDataConverter()
	changeIDPayload, err := dc.ToPayloads(changeID)
	if err != nil {
		panic(err)
	}
	versionPayload, err := dc.ToPayloads(version)
	if err != nil {
		panic(err)
	}
	searchAttrUpdatedPayload, err := dc.ToPayloads(false)
	if err != nil {
		panic(err)
	}
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{
			MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
				MarkerName: replayVersionMarkerName,
				Details: map[string]*commonpb.Payloads{
					replayVersionMarkerChangeID:          changeIDPayload,
					replayVersionMarkerData:              versionPayload,
					replayVersionMarkerSearchAttrUpdated: searchAttrUpdatedPayload,
				},
				WorkflowTaskCompletedEventId: workflowTaskCompletedID,
			},
		},
	})
}

func (b *historyFixtureBuilder) signal(name string, payload *commonpb.Payloads) {
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionSignaledEventAttributes{
			WorkflowExecutionSignaledEventAttributes: &historypb.WorkflowExecutionSignaledEventAttributes{
				SignalName: name,
				Input:      payload,
				Identity:   "test-identity",
			},
		},
	})
}

// activity appends one full ActivityTaskScheduled/Started/Completed
// triple, encoding result via the default data converter so the replayed
// workflow code decodes it exactly as production code would (the
// replayed workflow never re-executes activity bodies -- only their
// recorded Result payload matters). ActivityId is the scheduled event's
// own ID as a string, the same scheme the Temporal Go SDK's own replay
// fixtures use (internal/internal_worker_test.go) and how a real server
// assigns an unset activity ID -- SessionWorkflow's activity calls never
// set one explicitly (workflow.go), so this must match for
// isCommandMatchEvent's SCHEDULE_ACTIVITY_TASK comparison to succeed.
func (b *historyFixtureBuilder) activity(name string, result interface{}) {
	dc := converter.GetDefaultDataConverter()
	resultPayloads, err := dc.ToPayloads(result)
	if err != nil {
		panic(err)
	}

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

func (b *historyFixtureBuilder) build() *historypb.History {
	return &historypb.History{Events: b.events}
}

// TestSessionWorkflow_ReplayRecordedHistory_NoNonDeterminismError is
// issue #2114's durability/NFR1 guard: a history recorded through one
// full turn (current agent definition resolved, context built, model
// called, turn committed, session back to awaiting_input) and left open
// -- exactly the shape a real long-lived session's history has mid-run --
// must replay against the CURRENT SessionWorkflow code with no
// non-determinism error. This is what actually proves FR4 ("a session
// resumes exactly where it left off... across a worker restart or a
// deploy that changes the workflow's own code") and what NFR1's
// workflow.GetVersion discipline (workflow.go's package doc comment)
// exists to keep true as this file changes in later tasks.
func TestSessionWorkflow_ReplayRecordedHistory_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	sessionID := testSessionID()

	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: sessionID})
	require.NoError(t, err)
	signalPayload, err := dc.ToPayloads(SendTurnSignal{Input: "hello"})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)

	// Decision: SessionWorkflow's very first act, before ever blocking on a
	// signal -- writes awaiting_input (workflow.go's updateSessionStatus at
	// the top of the function). This is also where the NFR1 versioning
	// marker for "session-workflow-status-transitions" is first recorded on
	// a real run.
	completedID := b.decision()
	b.marker("session-workflow-status-transitions", 1, completedID)
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	// A SendTurn signal arrives while the workflow is blocked awaiting
	// input -- turn 1 begins, session status -> running.
	b.signal(SignalSendTurn, signalPayload)
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	// The turn's four per-turn activities (ARCHITECTURE.md "Session
	// workflow"), each its own workflow task cycle.
	b.decision()
	b.activity(ActivityResolveAgentDefinition, ResolveAgentDefinitionResult{Model: "replay-model"})
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "hi there"}}})
	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	// The turn finishes -- session status -> awaiting_input again.
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	// The workflow is now back to blocking on its signal channel, open and
	// idle -- exactly the state a real long-lived session sits in between
	// turns (FR4). See openDecision's doc comment for why this tail is
	// deliberately left without a matching WorkflowTaskCompleted event.
	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a recorded run's history without a non-determinism error (NFR1/FR4)")
}

// TestSessionWorkflow_ReplayRecordedHistory_HostContextTurn_NoNonDeterminismError
// replays a turn whose SendTurn signal carries host context (the field
// processTurn now passes to BuildContext). A history recorded with it must
// replay against the current code: the signal payload round-trips through
// SendTurnSignal's UnmarshalJSON, and the turn's activity sequence is the
// same as without host context.
func TestSessionWorkflow_ReplayRecordedHistory_HostContextTurn_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	sessionID := testSessionID()

	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: sessionID})
	require.NoError(t, err)
	signalPayload, err := dc.ToPayloads(SendTurnSignal{Input: "hello", HostContext: "page: /orders/42"})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)

	completedID := b.decision()
	b.marker("session-workflow-status-transitions", 1, completedID)
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.signal(SignalSendTurn, signalPayload)
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.decision()
	b.activity(ActivityResolveAgentDefinition, ResolveAgentDefinitionResult{Model: "replay-model"})
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New(), uuid.New()}})
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "hi there"}}})
	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})
	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "a recorded turn carrying host context must replay without a non-determinism error")
}

// TestSessionWorkflow_ReplayRecordedHistory_WithCapEnforcementAndToolDispatch_NoNonDeterminismError
// is issue #2121's own NFR1 guard, complementing the test above rather
// than replacing it: that fixture proves a history recorded BEFORE
// "session-workflow-cap-enforcement"/"session-workflow-tool-dispatch"
// existed (no markers for either) still replays under the current code
// (both gates fall back to workflow.DefaultVersion, per GetVersion's
// documented behavior for a changeID absent from history at its call
// site) -- the backward direction NFR1 exists for. This fixture proves
// the forward direction: a history recorded WITH both gates already at
// version 1 -- the shape every session started after this task's deploy
// actually has, including a real FR8/FR2 tool-call/tool-result round
// trip -- also replays cleanly against the current code. Marker
// placement mirrors workflow.go's actual call sites exactly:
// "session-workflow-cap-enforcement" is recorded on the very first
// decision of processTurn (attached to the same WorkflowTaskCompleted as
// ActivityResolveAgentDefinition's scheduling, since workflow.GetVersion
// itself never yields); "session-workflow-tool-dispatch" is recorded
// immediately after BuildContext's activity completes, ahead of
// ActivityListToolDefinitions -- see workflow.go's processTurn for the
// exact sequence this fixture reproduces.
func TestSessionWorkflow_ReplayRecordedHistory_WithCapEnforcementAndToolDispatch_NoNonDeterminismError(t *testing.T) {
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

	// processTurn's first act: workflow.GetVersion("session-workflow-cap-
	// enforcement", ...) never yields, so its marker is recorded on the
	// SAME decision that schedules ActivityResolveAgentDefinition.
	completedID = b.decision()
	b.marker("session-workflow-cap-enforcement", 1, completedID)
	b.activity(ActivityResolveAgentDefinition, ResolveAgentDefinitionResult{Model: "replay-model"})

	// evaluateCaps' "before" half (turn-1 usage) -- not capped, so
	// processTurn continues.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.01})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})

	// workflow.GetVersion("session-workflow-tool-dispatch", ...) is called
	// right after BuildContext's Get() returns -- same "never yields"
	// reasoning, so its marker is recorded on the decision that schedules
	// ActivityListToolDefinitions.
	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	// The model responds with one tool call -- FR8's round trip.
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: `{"query":"hello"}`}},
	}})

	// processTurn's per-tool-call dispatch loop -- one ActivityDispatchTool
	// per entry of the model's ToolCalls (workflow.go).
	b.decision()
	b.activity(ActivityDispatchTool, DispatchToolResult{Result: tools.Result{
		ToolCallID: "call-1", Name: "search", Content: "3 results found", IsError: false,
	}})

	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	// evaluateCaps' "after" half -- still not capped.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.02})

	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a FRESH (post-#2121) history -- cap-enforcement and tool-dispatch both already at version 1, including a real tool-call/tool-result round trip -- without a non-determinism error (NFR1)")
}

// TestSessionWorkflow_ReplayRecordedHistory_WithToolLoop_NoNonDeterminismError
// is "add the inner tool loop"'s own NFR1 guard, complementing the two
// fixtures above the same way #2121's complemented #2114's: this one proves
// the FORWARD direction for "session-workflow-tool-loop" -- a history
// recorded WITH that gate already at version 1, one non-final loop
// iteration (a tool call dispatched and its intermediate assistant message
// committed via ActivityCommitToolLoopIteration, a cost-cap re-check via a
// second ActivitySumCost read, then context rebuilt and the model called
// again) followed by a final, tool-call-free response that commits the
// turn -- also replays cleanly against the current code. Marker placement
// mirrors workflow.go's actual call site: "session-workflow-tool-loop" is
// recorded immediately after the turn's first CallModel activity completes
// (GetVersion never yields), so its marker lands on the same
// WorkflowTaskCompleted that schedules the first ActivityDispatchTool call
// of the loop this fixture then walks through.
func TestSessionWorkflow_ReplayRecordedHistory_WithToolLoop_NoNonDeterminismError(t *testing.T) {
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

	// evaluateCaps' "before" half.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})

	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	// The turn's first model call requests a tool call -- this is what
	// makes the loop run at all.
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: `{"query":"hello"}`}},
	}})

	// "session-workflow-tool-loop"'s marker lands here, on the decision that
	// schedules the loop's first ActivityDispatchTool call (GetVersion never
	// yields -- this doc comment's own reasoning above).
	completedID = b.decision()
	b.marker("session-workflow-tool-loop", 1, completedID)
	b.activity(ActivityDispatchTool, DispatchToolResult{Result: tools.Result{
		ToolCallID: "call-1", Name: "search", Content: "3 results found", IsError: false,
	}})

	// This non-final iteration's own commit -- ActivityCommitToolLoopIteration,
	// never ActivityCommitTurn (that only ever runs once, for the turn's
	// FINAL response, below).
	b.decision()
	b.activity(ActivityCommitToolLoopIteration, CommitToolLoopIterationResult{
		PromptTokens: 12, CompletionTokens: 4, CostUSD: 0.01,
	})

	// The loop's own cost-cap re-check reads SumCost once, lazily, the
	// first time any iteration commits (workflow.go's baseCostReady).
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.02})

	// Context rebuilt so the next CallModel sees this iteration's own
	// message and tool result.
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New(), uuid.New()}})

	// The loop's second model call carries no more tool calls -- this ends
	// the loop and makes this the turn's final response.
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "3 results found, here they are"},
	}})

	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	// evaluateCaps' "after" half -- still not capped.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.05})

	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a FRESH (post-\"add the inner tool loop\") history -- session-workflow-tool-loop already at version 1, including a real multi-model-call loop iteration -- without a non-determinism error (NFR1)")
}

// TestSessionWorkflow_ReplayRecordedHistory_WithSearchModeBudgeting_NoNonDeterminismError
// is issue #2673's (FR10) own NFR1 guard: a history recorded WITH
// "session-workflow-tool-search-loading" already at version 1 at its NEW
// call site -- ahead of ActivityBuildContext rather than immediately
// before ActivityListToolDefinitions inside the toolVersion>=1 block, as
// it sat before this task (workflow.go's processTurn doc comment) --
// still replays cleanly against the current code. This is the forward
// direction for the marker-relocation this task's own reasoning argues is
// safe (no history predates it, since #2669 and #2673 are the same
// deploy); this fixture exercises the actual reordered activity sequence
// -- ActivityUnlockedTools, then ActivityListToolDefinitions, then
// ActivityBuildContext -- a search-mode turn now takes. Complements the
// three existing fixtures above, none of which ever record this changeID
// at all: those already prove the backward direction (a history that
// predates this changeID entirely, bulk-ordered: ActivityBuildContext
// then ActivityListToolDefinitions, still replays under the current code,
// which calls workflow.GetVersion for this changeID at the new,
// earlier call site regardless of mode -- see this file's package doc
// comment).
func TestSessionWorkflow_ReplayRecordedHistory_WithSearchModeBudgeting_NoNonDeterminismError(t *testing.T) {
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
	b.activity(ActivityResolveAgentDefinition, compactResolveResult("replay-model", session.AgentDefinition{ToolLoadingMode: session.ToolLoadingModeSearch}))

	// evaluateCaps' "before" half.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	// "session-workflow-tool-search-loading"'s marker now lands here, on
	// the decision that schedules ActivityUnlockedTools -- its new call
	// site, ahead of ActivityBuildContext, per this task's reordering.
	completedID = b.decision()
	b.marker("session-workflow-tool-search-loading", 1, completedID)
	b.activity(ActivityUnlockedTools, UnlockedToolsResult{ToolNames: []string{"search_things"}})

	b.decision()
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	// BuildContext now runs AFTER Tools are resolved, budgeted by
	// fitToBudget (budget.go) against the Tools scheduled above.
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})

	// "session-workflow-tool-dispatch"'s marker is still recorded
	// unconditionally right after BuildContext completes (workflow.go),
	// even for a search-mode turn -- it just never schedules
	// ActivityListToolDefinitions a second time (searchMode is true), so
	// this decision goes straight to CallModel.
	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search_things", Arguments: `{"query":"hello"}`}},
	}})

	// processTurn's per-tool-call dispatch loop -- one ActivityDispatchTool
	// per entry of the model's ToolCalls (workflow.go).
	b.decision()
	b.activity(ActivityDispatchTool, DispatchToolResult{Result: tools.Result{
		ToolCallID: "call-1", Name: "search_things", Content: "3 results found", IsError: false,
	}})

	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	// evaluateCaps' "after" half -- still not capped.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.01})

	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a search-mode history recorded with FR10's reordering (session-workflow-tool-search-loading already at version 1, at its new call site ahead of BuildContext) without a non-determinism error (NFR1)")
}

// TestSessionWorkflow_ReplayRecordedHistory_WithSearchToolsCall_NoNonDeterminismError
// is issue #2674's (root plan #2602's milestone closeout) own NFR1 guard,
// closing a gap none of the four search-mode fixtures above cover: none of
// them ever actually route a model-requested call through
// dispatchToolCall's ActivitySearchTools branch (workflow.go) --
// TestSessionWorkflow_ReplayRecordedHistory_WithSearchModeBudgeting_
// NoNonDeterminismError's own model response calls an ALREADY-unlocked
// ordinary tool (search_things) by name, so it only ever schedules
// ActivityDispatchTool. This fixture's turn 1 has the model call the
// reserved search_tools name itself: the SAME "session-workflow-tool-
// search-loading" change ID the fixture above already exercises at
// ActivityUnlockedTools' call site ALSO governs dispatchToolCall's routing
// decision here, so the recorded history schedules ActivitySearchTools,
// never ActivityDispatchTool, for that call -- exactly as issue #2671
// implemented. The turn then loops ("add the inner tool loop",
// "session-workflow-tool-loop" marker) into a second model call that
// dispatches the newly-unlocked domain tool (an ordinary
// ActivityDispatchTool call) before finishing -- covering the loop's own
// reuse of the SAME toolDefs.Tools/toolUnlocked resolved once ahead of the
// turn's first CallModel (workflow.go's "Every DispatchToolInput below"
// doc comment), never re-resolved mid-turn. ActivitySumCost's lazy,
// once-per-turn read (baseCostReady, workflow.go) is recorded only after
// the loop's FIRST iteration, never its second -- getting that placement
// wrong is exactly the kind of extra/missing command this replay guard
// would catch.
func TestSessionWorkflow_ReplayRecordedHistory_WithSearchToolsCall_NoNonDeterminismError(t *testing.T) {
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
	b.activity(ActivityResolveAgentDefinition, compactResolveResult("replay-model", session.AgentDefinition{ToolLoadingMode: session.ToolLoadingModeSearch}))

	// evaluateCaps' "before" half.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	// "session-workflow-tool-search-loading"'s marker, at its FR10 call
	// site ahead of ActivityBuildContext -- no unlock yet, so turn 1's
	// Tools is exactly search_tools (FR3).
	completedID = b.decision()
	b.marker("session-workflow-tool-search-loading", 1, completedID)
	b.activity(ActivityUnlockedTools, UnlockedToolsResult{})

	b.decision()
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})

	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: tools.SearchToolsName, Arguments: `{"query":"hello"}`}},
	}})

	// "session-workflow-tool-loop"'s marker lands here, on the decision
	// that schedules the loop's first tool-dispatch activity -- for a
	// search-mode search_tools call, dispatchToolCall routes that to
	// ActivitySearchTools, never ActivityDispatchTool.
	completedID = b.decision()
	b.marker("session-workflow-tool-loop", 1, completedID)
	b.activity(ActivitySearchTools, SearchToolsResult{Matched: []string{"search_things"}})

	// This non-final iteration's own commit.
	b.decision()
	b.activity(ActivityCommitToolLoopIteration, CommitToolLoopIterationResult{
		PromptTokens: 8, CompletionTokens: 3, CostUSD: 0.01,
	})

	// The loop's own cost-cap re-check reads SumCost once, lazily, the
	// first time any iteration commits (workflow.go's baseCostReady) --
	// never again for this turn's later iterations.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.01})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New(), uuid.New()}})

	// The loop's second model call dispatches the now-unlocked domain tool
	// by name -- an ordinary ActivityDispatchTool call, proving this turn's
	// loop reuses the SAME toolDefs.Tools/toolUnlocked resolved ahead of
	// the turn's first CallModel rather than re-listing mid-turn.
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant, Content: ""},
		ToolCalls: []llm.ToolCall{{ID: "call-2", Name: "search_things", Arguments: `{}`}},
	}})

	b.decision()
	b.activity(ActivityDispatchTool, DispatchToolResult{Result: tools.Result{
		ToolCallID: "call-2", Name: "search_things", Content: "3 results found", IsError: false,
	}})

	// This second non-final iteration's own commit -- baseCostReady is
	// already true by now, so NO further ActivitySumCost is scheduled here.
	b.decision()
	b.activity(ActivityCommitToolLoopIteration, CommitToolLoopIterationResult{
		PromptTokens: 8, CompletionTokens: 3, CostUSD: 0.01,
	})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}})

	// The loop's third model call carries no more tool calls -- this ends
	// the loop and makes this the turn's final response.
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "done"},
	}})

	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	// evaluateCaps' "after" half -- still not capped.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.03})

	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a search-mode history whose model itself calls search_tools -- ActivitySearchTools scheduled via dispatchToolCall's routing, then a loop iteration that dispatches the newly-unlocked tool -- without a non-determinism error (NFR1)")

	// TestSessionWorkflow_ReplayRecordedHistory_NoNonDeterminismError, this
	// file's very first fixture, predates every change ID this file
	// records markers for (including "session-workflow-tool-search-
	// loading" this test's own fixture exercises) -- it is this file's
	// standing "pre-change-ID fixture", run in the same `go test` process
	// as every fixture below it, including this one, so a single `bazel
	// test //whagent_net/worker:worker_test` run is what actually confirms
	// both directions together (issue #2674's Testing phase: "confirm both
	// it and the existing pre-change-ID fixture replay without a
	// non-determinism error").
}

// TestSessionWorkflow_ReplayRecordedHistory_WithContextChainRefs_NoNonDeterminismError
// is the forward NFR1 guard for "session-workflow-context-chain": a history
// recorded WITH that gate at version 1 -- BuildContext returns a compact
// ContextHeadID instead of an EventIDs list and the workflow threads it into
// CallModel/CommitTurn -- replays cleanly against the current code.
func TestSessionWorkflow_ReplayRecordedHistory_WithContextChainRefs_NoNonDeterminismError(t *testing.T) {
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
	b.marker("session-workflow-status-change-event", 1, completedID)
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.signal(SignalSendTurn, signalPayload)
	b.decision()
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	completedID = b.decision()
	b.marker("session-workflow-context-chain", 1, completedID)
	b.marker("session-workflow-cap-enforcement", 1, completedID)
	b.marker("session-workflow-turn-cap-after-final", 1, completedID)
	b.activity(ActivityResolveAgentDefinition, compactResolveResult("replay-model", session.AgentDefinition{MaxTurns: 10, MaxCostUSD: 100}))

	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{ContextHeadID: uuid.New()})

	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "hi there"},
	}})

	completedID = b.decision()
	b.marker("session-workflow-tool-loop", 1, completedID)
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.02})

	b.decision()
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a history recorded with context-chain version 1 without a non-determinism error (NFR1)")
}

// TestSessionWorkflow_ReplayRecordedHistory_LegacyDefinitionVersionInResult_NoNonDeterminismError
// replays a history recorded before AgentDefinition.Version was removed:
// the ResolveAgentDefinition result JSON still carries "Version" (and no
// ValidFrom/ValidTo). The decoder must drop the unknown field and replay.
func TestSessionWorkflow_ReplayRecordedHistory_LegacyDefinitionVersionInResult_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()

	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: testSessionID()})
	require.NoError(t, err)
	signalPayload, err := dc.ToPayloads(SendTurnSignal{Input: "hello"})
	require.NoError(t, err)

	legacyResult := map[string]any{
		"Definition": map[string]any{
			"ID":        uuid.New().String(),
			"AgentID":   "legacy-agent",
			"Version":   3,
			"MaxTurns":  10,
			"ToolSet":   []any{},
			"CreatedAt": "2026-01-01T00:00:00Z",
		},
		"Model":    "replay-model",
		"Provider": nil,
	}

	// The legacy payload must decode into the current result type.
	legacyPayloads, err := dc.ToPayloads(legacyResult)
	require.NoError(t, err)
	var decoded ResolveAgentDefinitionResult
	require.NoError(t, dc.FromPayloads(legacyPayloads, &decoded))
	require.Equal(t, "legacy-agent", decoded.AgentID)
	require.Equal(t, "replay-model", decoded.Model)
	require.Equal(t, 10, decoded.MaxTurns, "the legacy Definition payload's effective scalars must decode into the compact result")

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)
	completedID := b.decision()
	b.marker("session-workflow-status-transitions", 1, completedID)
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})
	b.signal(SignalSendTurn, signalPayload)
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})
	b.decision()
	b.activity(ActivityResolveAgentDefinition, legacyResult)
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "hi there"}}})
	b.decision()
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})
	b.openDecision()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, b.build()))
}

// TestSessionWorkflow_ReplayRecordedHistory_SingleTurnDone_NoNonDeterminismError
// is the forward NFR1 guard for "session-workflow-turn-cap-after-final" and
// "session-workflow-status-change-event": a history recorded WITH both gates
// at version 1 for a single-turn (max_turns = 1) session -- status_change
// events committed around every status write, one turn whose final response
// evaluates caps after CommitTurn, and a done completion -- replays cleanly
// against the current code. Markers follow workflow.go's call sites: the
// cap-enforcement and turn-cap-after-final gates are both read at the top of
// processTurn, so they share the decision that schedules ResolveAgentDefinition.
func TestSessionWorkflow_ReplayRecordedHistory_SingleTurnDone_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	sessionID := testSessionID()

	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: sessionID})
	require.NoError(t, err)
	signalPayload, err := dc.ToPayloads(SendTurnSignal{Input: "hello"})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)

	// Pre-loop awaiting_input: status-transitions and status-change-event
	// gates both read before the first activity yields.
	completedID := b.decision()
	b.marker("session-workflow-status-transitions", 1, completedID)
	b.marker("session-workflow-status-change-event", 1, completedID)
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.signal(SignalSendTurn, signalPayload)
	b.decision()
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	completedID = b.decision()
	b.marker("session-workflow-cap-enforcement", 1, completedID)
	b.marker("session-workflow-turn-cap-after-final", 1, completedID)
	b.activity(ActivityResolveAgentDefinition, compactResolveResult("replay-model", session.AgentDefinition{MaxTurns: 1, MaxCostUSD: 100}))

	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})

	completedID = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, completedID)
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})

	// A single final response, no tool calls: the tool-loop gate is read
	// after this CallModel, so its marker lands on the decision scheduling
	// CommitTurn.
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "hi there"},
	}})

	completedID = b.decision()
	b.marker("session-workflow-tool-loop", 1, completedID)
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})

	// evaluateFinalCaps: cost first (not capped), then max_turns = 1 -> done.
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0.02})

	b.decision()
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	// The workflow returns after the done write; its final workflow task
	// completes the execution.
	b.decision()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{
			WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{},
		},
	})

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)

	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "the current SessionWorkflow code must replay a FRESH single-turn history -- turn-cap-after-final and status-change-event at version 1 -- without a non-determinism error (NFR1)")
}

// timerStarted appends a TimerStarted event attributed to workflowTaskCompletedID
// and returns its TimerId and event ID. The SDK names a timer by the event ID
// of the command it predicts for it, so the TimerId equals that event ID.
func (b *historyFixtureBuilder) timerStarted(workflowTaskCompletedID int64) (string, int64) {
	id := b.nextEventID()
	timerID := strconv.FormatInt(id, 10)
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   id,
		EventType: enumspb.EVENT_TYPE_TIMER_STARTED,
		Attributes: &historypb.HistoryEvent_TimerStartedEventAttributes{
			TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{
				TimerId:                      timerID,
				WorkflowTaskCompletedEventId: workflowTaskCompletedID,
			},
		},
	})
	return timerID, id
}

func (b *historyFixtureBuilder) timerFired(timerID string, startedID int64) {
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_TIMER_FIRED,
		Attributes: &historypb.HistoryEvent_TimerFiredEventAttributes{
			TimerFiredEventAttributes: &historypb.TimerFiredEventAttributes{TimerId: timerID, StartedEventId: startedID},
		},
	})
}

func (b *historyFixtureBuilder) timerCanceled(timerID string, startedID, workflowTaskCompletedID int64) {
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_TIMER_CANCELED,
		Attributes: &historypb.HistoryEvent_TimerCanceledEventAttributes{
			TimerCanceledEventAttributes: &historypb.TimerCanceledEventAttributes{
				TimerId:                      timerID,
				StartedEventId:               startedID,
				WorkflowTaskCompletedEventId: workflowTaskCompletedID,
				Identity:                     "test-identity",
			},
		},
	})
}

// statusWriteAfterDecision is updateSessionStatus's commit-then-write pair for
// a status_change, for a workflow task that has already been recorded.
func (b *historyFixtureBuilder) statusWriteAfterDecision() {
	b.activity(ActivityCommitTerminalEvent, CommitTerminalEventResult{})
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})
}

// statusWrite is statusWriteAfterDecision preceded by its own workflow task.
func (b *historyFixtureBuilder) statusWrite() {
	b.decision()
	b.statusWriteAfterDecision()
}

// workflowCompleted appends a final workflow task and the execution's
// completion event.
func (b *historyFixtureBuilder) workflowCompleted() {
	b.decision()
	b.events = append(b.events, &historypb.HistoryEvent{
		EventId:   b.nextEventID(),
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{
			WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{},
		},
	})
}

// idleClockPrefix records the first run's idle gate: ResolveIdleTimeout at
// the top of SessionWorkflow, then the initial awaiting_input write.
func (b *historyFixtureBuilder) idleClockPrefix(timeout time.Duration) {
	c := b.decision()
	b.marker("session-workflow-idle-expiry", 1, c)
	b.activity(ActivityResolveIdleTimeout, ResolveIdleTimeoutResult{EffectiveTimeout: timeout})

	c = b.decision()
	b.marker("session-workflow-status-transitions", 1, c)
	b.marker("session-workflow-status-change-event", 1, c)
	b.statusWriteAfterDecision()
}

// TestSessionWorkflow_ReplayRecordedHistory_IdleExpiry_NoNonDeterminismError
// replays a fresh run that never receives a turn: the idle clock starts on
// entering awaiting_input and fires, so the run writes expired (with its
// status_change event) and completes. The gate is recorded at version 1, as on
// every run started after the idle expiry change.
func TestSessionWorkflow_ReplayRecordedHistory_IdleExpiry_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: testSessionID()})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)
	b.idleClockPrefix(time.Minute)

	c := b.decision()
	timerID, startedID := b.timerStarted(c)
	b.timerFired(timerID, startedID)

	b.statusWrite() // expired, with its status_change event
	b.workflowCompleted()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)
	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "a run whose idle clock fires must replay without a non-determinism error")
}

// TestSessionWorkflow_ReplayRecordedHistory_TurnRearmsIdleClock_ThenExpires_NoNonDeterminismError
// replays a run through one turn: the first clock is cancelled when the turn
// starts, a fresh full-timeout clock is armed once the turn completes, and
// that clock later fires and expires the session.
func TestSessionWorkflow_ReplayRecordedHistory_TurnRearmsIdleClock_ThenExpires_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: testSessionID()})
	require.NoError(t, err)
	signalPayload, err := dc.ToPayloads(SendTurnSignal{Input: "hello"})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)
	b.idleClockPrefix(time.Minute)

	c := b.decision()
	firstTimerID, firstStartedID := b.timerStarted(c)

	// SendTurn cancels the first clock in the same task that starts the turn.
	b.signal(SignalSendTurn, signalPayload)
	c = b.decision()
	b.timerCanceled(firstTimerID, firstStartedID, c)
	b.statusWriteAfterDecision() // running

	// processTurn, as in the single-turn fixture, with a non-final response.
	c = b.decision()
	b.marker("session-workflow-cap-enforcement", 1, c)
	b.marker("session-workflow-turn-cap-after-final", 1, c)
	b.activity(ActivityResolveAgentDefinition, compactResolveResult("replay-model", session.AgentDefinition{MaxCostUSD: 100}))
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})
	b.decision()
	b.activity(ActivityBuildContext, BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}})
	c = b.decision()
	b.marker("session-workflow-tool-dispatch", 1, c)
	b.activity(ActivityListToolDefinitions, ListToolDefinitionsResult{})
	b.decision()
	b.activity(ActivityCallModel, CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "hi there"}}})
	c = b.decision()
	b.marker("session-workflow-tool-loop", 1, c)
	b.activity(ActivityCommitTurn, CommitTurnResult{Done: false})
	b.decision()
	b.activity(ActivitySumCost, SumCostResult{CostUSD: 0})

	// Turn complete: awaiting_input again, then the clock is re-armed in full.
	b.statusWrite()
	c = b.decision()
	rearmedTimerID, rearmedStartedID := b.timerStarted(c)
	b.timerFired(rearmedTimerID, rearmedStartedID)

	b.statusWrite() // expired
	b.workflowCompleted()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)
	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "a turn that re-arms the idle clock and then expires must replay without a non-determinism error")
}

// TestSessionWorkflow_ReplayRecordedHistory_PreChangeAwaitingInput_ArmIdleTimerSweep_NoNonDeterminismError
// replays a history recorded by pre-change code: the run parked in
// awaiting_input with no idle gate. The one-time sweep signal arms the clock
// with its timeout from arrival, a repeat sweep leaves that clock unchanged,
// and the clock's firing expires the session.
func TestSessionWorkflow_ReplayRecordedHistory_PreChangeAwaitingInput_ArmIdleTimerSweep_NoNonDeterminismError(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	startInput, err := dc.ToPayloads(SessionWorkflowInput{SessionID: testSessionID()})
	require.NoError(t, err)
	armPayload, err := dc.ToPayloads(ArmIdleTimerSignal{EffectiveTimeout: time.Minute})
	require.NoError(t, err)
	rearmPayload, err := dc.ToPayloads(ArmIdleTimerSignal{EffectiveTimeout: 10 * time.Minute})
	require.NoError(t, err)

	b := newHistoryFixtureBuilder()
	b.started("SessionWorkflow", TaskQueue, startInput)

	// Pre-change awaiting_input: status-transitions only, no status_change
	// event, and no ResolveIdleTimeout (no idle-expiry marker).
	c := b.decision()
	b.marker("session-workflow-status-transitions", 1, c)
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{})

	b.signal(SignalArmIdleTimer, armPayload)
	c = b.decision()
	timerID, startedID := b.timerStarted(c)

	// A repeat sweep while the clock is armed adds no command.
	b.signal(SignalArmIdleTimer, rearmPayload)
	b.decision()

	b.timerFired(timerID, startedID)
	b.decision()
	b.activity(ActivityUpdateSessionStatus, UpdateSessionStatusResult{}) // expired, pre-change: no status_change event
	b.workflowCompleted()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SessionWorkflow)
	err = replayer.ReplayWorkflowHistory(nil, b.build())
	require.NoError(t, err, "a pre-change awaiting_input history must replay with the sweep's clock armed and expire without a non-determinism error")
}

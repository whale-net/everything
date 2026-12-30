package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// registerActivityStubs registers a placeholder function under each
// activity name SessionWorkflow dispatches by string (the Activity* name
// constants in activities.go) -- mirrors
// audience_score_system/worker/sync/workflow_test.go's
// registerActivityStubs: testsuite's OnActivity(name, ...) requires the
// name to already be a registered activity (with a matching signature)
// before it can be mocked; the bodies here are never reached, OnActivity's
// mock intercepts the call first.
func registerActivityStubs(env *testsuite.TestWorkflowEnvironment) {
	env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveAgentDefinitionResult, error) {
		return ResolveAgentDefinitionResult{}, nil
	}, activity.RegisterOptions{Name: ActivityResolveAgentDefinition})
	env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveIdleTimeoutResult, error) {
		return ResolveIdleTimeoutResult{EffectiveTimeout: session.DefaultIdleTimeout}, nil
	}, activity.RegisterOptions{Name: ActivityResolveIdleTimeout})
	env.RegisterActivityWithOptions(func(ctx context.Context, in BuildContextInput) (BuildContextResult, error) {
		return BuildContextResult{}, nil
	}, activity.RegisterOptions{Name: ActivityBuildContext})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
		return CallModelResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCallModel})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTurnInput) (CommitTurnResult, error) {
		return CommitTurnResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCommitTurn})
	env.RegisterActivityWithOptions(func(ctx context.Context, in UpdateSessionStatusInput) (UpdateSessionStatusResult, error) {
		return UpdateSessionStatusResult{}, nil
	}, activity.RegisterOptions{Name: ActivityUpdateSessionStatus})
	// SumCost/CommitTerminalEvent (issue #2119): processTurn's cap checks
	// (evaluateCaps) call SumCost before and after every turn regardless
	// of whether either cap is ever tripped, so every test using this
	// helper needs it registered even if it never mocks a non-zero cost.
	env.RegisterActivityWithOptions(func(ctx context.Context, in SumCostInput) (SumCostResult, error) {
		return SumCostResult{}, nil
	}, activity.RegisterOptions{Name: ActivitySumCost})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTerminalEventInput) (CommitTerminalEventResult, error) {
		return CommitTerminalEventResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCommitTerminalEvent})
	// ListToolDefinitions/DispatchTool (issue #2121): processTurn calls
	// ListToolDefinitions ahead of CallModel on every turn (gated behind
	// "session-workflow-tool-dispatch", which every fresh test-environment
	// workflow execution takes -- see workflow.go's NFR1 doc comment), so
	// every test using this helper needs it registered even when it never
	// mocks any tool calls; DispatchTool is only invoked when
	// ActivityCallModel's result carries ToolCalls, but is registered here
	// too so any test that does exercise tool calls can rely on this
	// helper alone.
	env.RegisterActivityWithOptions(func(ctx context.Context, in ListToolDefinitionsInput) (ListToolDefinitionsResult, error) {
		return ListToolDefinitionsResult{}, nil
	}, activity.RegisterOptions{Name: ActivityListToolDefinitions})
	env.RegisterActivityWithOptions(func(ctx context.Context, in DispatchToolInput) (DispatchToolResult, error) {
		return DispatchToolResult{}, nil
	}, activity.RegisterOptions{Name: ActivityDispatchTool})
	// CommitToolLoopIteration ("add the inner tool loop") is only ever
	// invoked when a turn's inner loop actually runs a non-final iteration,
	// but is registered here too so any test that exercises it can rely on
	// this helper alone, the same reasoning ListToolDefinitions/DispatchTool
	// above already follow.
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
		return CommitToolLoopIterationResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCommitToolLoopIteration})
	// UnlockedTools (M4, root plan #2602) is only ever invoked for a
	// search-mode agent definition (workflow.go's processTurn), but
	// registered here too so any test can rely on this helper alone
	// regardless of which mode it exercises.
	env.RegisterActivityWithOptions(func(ctx context.Context, in UnlockedToolsInput) (UnlockedToolsResult, error) {
		return UnlockedToolsResult{}, nil
	}, activity.RegisterOptions{Name: ActivityUnlockedTools})
	// SearchTools (issue #2671) is only ever invoked when a search-mode
	// turn's model requests search_tools (workflow.go's dispatchToolCall),
	// but registered here too so any test can rely on this helper alone,
	// the same reasoning ListToolDefinitions/DispatchTool above already
	// follow.
	env.RegisterActivityWithOptions(func(ctx context.Context, in SearchToolsInput) (SearchToolsResult, error) {
		return SearchToolsResult{}, nil
	}, activity.RegisterOptions{Name: ActivitySearchTools})
	env.RegisterActivityWithOptions(func(ctx context.Context, in RunPythonInput) (RunPythonResult, error) {
		return RunPythonResult{}, nil
	}, activity.RegisterOptions{Name: ActivityRunPython})
}

func testSessionID() uuid.UUID {
	return uuid.MustParse("22222222-2222-2222-2222-222222222222")
}

// statusTracker records every UpdateSessionStatus call's status, in order
// -- a small thread-safe helper shared by the tests below, since
// testsuite's mocked activity handlers can run from a different goroutine
// than the test's own assertions.
type statusTracker struct {
	mu       sync.Mutex
	statuses []session.Status
}

func (s *statusTracker) record(status session.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses = append(s.statuses, status)
}

func (s *statusTracker) snapshot() []session.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]session.Status, len(s.statuses))
	copy(out, s.statuses)
	return out
}

// mockHappyPathActivities wires ResolveAgentDefinition/BuildContext/
// CallModel/CommitTurn/UpdateSessionStatus to always succeed instantly,
// tracking UpdateSessionStatus's status sequence into tracker and
// CommitTurn's turn sequence into commits. Shared setup for the tests
// below that only care about the workflow's control flow, not any one
// activity's specific behavior.
func mockHappyPathActivities(env *testsuite.TestWorkflowEnvironment, tracker *statusTracker, commits *[]int, commitsMu *sync.Mutex) {
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(UpdateSessionStatusInput)
			tracker.record(in.Status)
		})
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{Model: "test-model"}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil)
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(CommitTurnInput)
			commitsMu.Lock()
			*commits = append(*commits, in.Turn)
			commitsMu.Unlock()
		})
	// SumCost stays at the default cap (100 turns / $1, caps.go) with 0
	// cost reported -- neither cap ever trips on this happy path, so
	// CommitTerminalEvent (mocked via registerActivityStubs) is never
	// actually invoked here.
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)
}

// TestSessionWorkflow_BlocksThenProcessesTurn_DoesNotCompleteBetweenTurns
// proves the shape of the durable loop (issue #2114's Testing phase,
// first bullet): the workflow starts, blocks in `awaiting_input`,
// processes exactly one signalled turn, and returns to `awaiting_input`
// -- it does not complete once the turn is done, since a signal-per-turn
// session only ever ends via Stop. testsuite's TestWorkflowEnvironment
// always fast-forwards its virtual clock to the furthest pending event
// (there is no "settle and stay open forever" state to observe directly),
// so a later Stop -- delivered only after the turn has already finished
// and the workflow has looped back to awaiting_input -- is what actually
// proves the workflow did not complete on its own between turns: if it
// had, that Stop signal would never reach a still-running execution and
// the tracked status sequence would never reach `stopped`.
func TestSessionWorkflow_BlocksThenProcessesTurn_DoesNotCompleteBetweenTurns(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	tracker := &statusTracker{}
	var commits []int
	var commitsMu sync.Mutex
	mockHappyPathActivities(env, tracker, &commits, &commitsMu)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t,
		[]session.Status{session.StatusAwaitingInput, session.StatusRunning, session.StatusAwaitingInput, session.StatusStopped},
		tracker.snapshot(),
		"the session must return to awaiting_input once the turn finishes (not stay running or jump to done) and must keep waiting there -- only the later Stop signal ends the run, proving the workflow did not complete on its own between turns",
	)
	require.Equal(t, []int{1}, commits)
}

// TestSessionWorkflow_TwoSequentialTurns_OrderedNoDuplication proves two
// turns signalled in sequence each commit their own turn, in order, with
// no duplication (issue #2114's Testing phase, second bullet). A Stop
// after both turns ends the run cleanly so the full call sequence can be
// asserted deterministically once the workflow settles.
func TestSessionWorkflow_TwoSequentialTurns_OrderedNoDuplication(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	tracker := &statusTracker{}
	var commits []int
	var commitsMu sync.Mutex
	mockHappyPathActivities(env, tracker, &commits, &commitsMu)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn two"})
	}, 2*time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 3*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []int{1, 2}, commits, "each signalled turn must commit exactly once, in order, with no duplication")
	require.Equal(t,
		[]session.Status{
			session.StatusAwaitingInput,                        // initial
			session.StatusRunning, session.StatusAwaitingInput, // turn 1
			session.StatusRunning, session.StatusAwaitingInput, // turn 2
			session.StatusStopped, // Stop between turns
		},
		tracker.snapshot(),
	)
}

// TestSessionWorkflow_StopDuringInFlightActivity_CancelsAndEndsStopped
// proves FR1's emergency-brake semantics (issue #2114's Testing phase,
// "cancellation" bullet): a Stop that arrives while CallModel is in
// flight cancels it rather than waiting for it to finish, and the session
// ends `stopped` with whatever had already committed (nothing from the
// cancelled turn) still present -- CommitTurn is never reached, since the
// model call that would have fed it never completed.
func TestSessionWorkflow_StopDuringInFlightActivity_CancelsAndEndsStopped(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveAgentDefinitionResult, error) {
		return ResolveAgentDefinitionResult{}, nil
	}, activity.RegisterOptions{Name: ActivityResolveAgentDefinition})
	env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveIdleTimeoutResult, error) {
		return ResolveIdleTimeoutResult{EffectiveTimeout: session.DefaultIdleTimeout}, nil
	}, activity.RegisterOptions{Name: ActivityResolveIdleTimeout})
	env.RegisterActivityWithOptions(func(ctx context.Context, in BuildContextInput) (BuildContextResult, error) {
		return BuildContextResult{}, nil
	}, activity.RegisterOptions{Name: ActivityBuildContext})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTurnInput) (CommitTurnResult, error) {
		return CommitTurnResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCommitTurn})
	env.RegisterActivityWithOptions(func(ctx context.Context, in UpdateSessionStatusInput) (UpdateSessionStatusResult, error) {
		return UpdateSessionStatusResult{}, nil
	}, activity.RegisterOptions{Name: ActivityUpdateSessionStatus})
	env.RegisterActivityWithOptions(func(ctx context.Context, in SumCostInput) (SumCostResult, error) {
		return SumCostResult{}, nil
	}, activity.RegisterOptions{Name: ActivitySumCost})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTerminalEventInput) (CommitTerminalEventResult, error) {
		return CommitTerminalEventResult{}, nil
	}, activity.RegisterOptions{Name: ActivityCommitTerminalEvent})
	// CallModel is a REAL registered activity (not an OnActivity mock) that
	// blocks until its context is cancelled -- this is what lets the test
	// prove actual cancellation propagation (FR1: "cancelled, not allowed
	// to run to completion"), rather than merely a mocked delay expiring on
	// its own. Every RegisterActivityWithOptions call must precede any
	// OnActivity mock (testsuite panics otherwise), so this is grouped with
	// the other real registrations above rather than declared next to its
	// own explanatory comment further down.
	callModelStarted := make(chan struct{})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
		close(callModelStarted)
		<-ctx.Done()
		return CallModelResult{}, ctx.Err()
	}, activity.RegisterOptions{Name: ActivityCallModel})

	tracker := &statusTracker{}
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(UpdateSessionStatusInput)
			tracker.record(in.Status)
		})
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{Model: "test-model"}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
	var commitCalled bool
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{}, nil).
		Run(func(args mock.Arguments) { commitCalled = true })
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.False(t, commitCalled, "CommitTurn must never run -- the in-flight CallModel was cancelled, not allowed to complete")
	statuses := tracker.snapshot()
	require.NotEmpty(t, statuses)
	require.Equal(t, session.StatusStopped, statuses[len(statuses)-1], "the session must end stopped, not awaiting_input or done")
	require.Contains(t, statuses, session.StatusRunning, "the turn must have actually started (running) before the stop cancelled it")
}

// TestSessionWorkflow_DefinitionChangedBetweenTurns_PickedUpFreshOnSecondTurn
// proves the agent definition is resolved fresh every turn, never cached
// in workflow state (issue #2114's Testing phase, last bullet): turn 1
// and turn 2 each get ResolveAgentDefinition's own return value, even
// though the model differs between the two calls -- exactly what would
// break if a future edit started caching turn 1's ResolveAgentDefinition
// result in a workflow-level variable and reusing it. Red/green
// discipline (issue body): temporarily caching resolved.Model across
// turns in processTurn (workflow.go) turns this test red -- turn 2's
// observed model stays "model-v1" instead of "model-v2" -- and reverting
// that cache turns it green again; this was exercised by hand while
// writing this test (not left in the tree).
func TestSessionWorkflow_DefinitionChangedBetweenTurns_PickedUpFreshOnSecondTurn(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	tracker := &statusTracker{}
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(UpdateSessionStatusInput)
			tracker.record(in.Status)
		})
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	// ResolveAgentDefinition returns a different model on each call --
	// simulating the definition drifting between turn 1 and turn 2 (a
	// reassignment landing mid-session).
	var resolveCalls int
	var resolveMu sync.Mutex
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(func(ctx context.Context, sessionID uuid.UUID) (ResolveAgentDefinitionResult, error) {
			resolveMu.Lock()
			resolveCalls++
			n := resolveCalls
			resolveMu.Unlock()
			if n == 1 {
				return ResolveAgentDefinitionResult{Model: "model-v1"}, nil
			}
			return ResolveAgentDefinitionResult{Model: "model-v2"}, nil
		})

	var models []string
	var modelsMu sync.Mutex
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(CallModelInput)
			modelsMu.Lock()
			models = append(models, in.Model)
			modelsMu.Unlock()
		})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn two"})
	}, 2*time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 3*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []string{"model-v1", "model-v2"}, models,
		"turn 2 must observe the drifted definition -- ResolveAgentDefinition must run fresh every turn, never cached in workflow state")
}

// TestSessionWorkflow_SearchMode_ExecutesUnlockedToolsBeforeSearchModeListToolDefinitions
// is this task's workflow-level guard (root plan #2602, FR6/FR7): a
// search-mode agent definition causes processTurn to execute
// ActivityUnlockedTools, then ActivityListToolDefinitions with
// Mode == session.ToolLoadingModeSearch and Unlocked set to whatever
// ActivityUnlockedTools returned.
func TestSessionWorkflow_SearchMode_ExecutesUnlockedToolsBeforeSearchModeListToolDefinitions(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	// Wired individually, not via mockHappyPathActivities, so this test's own
	// ResolveAgentDefinition expectation (the search-mode Definition below)
	// is the only one registered -- mockHappyPathActivities' own unconditional
	// mock.Anything expectation would otherwise take precedence (testify
	// matches On() expectations in registration order).
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil)
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{
			Model:      "test-model",
			Definition: session.AgentDefinition{ToolLoadingMode: session.ToolLoadingModeSearch},
		}, nil)

	var unlockedToolsCalled bool
	env.OnActivity(ActivityUnlockedTools, mock.Anything, mock.Anything).
		Return(UnlockedToolsResult{ToolNames: []string{"a", "b"}}, nil).
		Run(func(args mock.Arguments) { unlockedToolsCalled = true })

	var listIn ListToolDefinitionsInput
	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil).
		Run(func(args mock.Arguments) { listIn = args.Get(1).(ListToolDefinitionsInput) })

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.True(t, unlockedToolsCalled, "a search-mode definition must execute ActivityUnlockedTools")
	require.Equal(t, session.ToolLoadingModeSearch, listIn.Mode)
	require.Equal(t, []string{"a", "b"}, listIn.Unlocked)
}

// TestSessionWorkflow_BulkMode_NeverExecutesUnlockedTools_ListsWithZeroModeAndNoUnlocked
// is the complementary guard: a bulk-mode (and, separately, an unset-mode)
// agent definition never executes ActivityUnlockedTools at all -- a bulk
// session must not gain a per-turn activity call it does not have today --
// and ActivityListToolDefinitions is called with a zero-valued Mode and no
// Unlocked names.
func TestSessionWorkflow_BulkMode_NeverExecutesUnlockedTools_ListsWithZeroModeAndNoUnlocked(t *testing.T) {
	for _, mode := range []session.ToolLoadingMode{session.ToolLoadingModeBulk, ""} {
		t.Run(string(mode), func(t *testing.T) {
			ts := testsuite.WorkflowTestSuite{}
			env := ts.NewTestWorkflowEnvironment()
			registerActivityStubs(env)

			// See the search-mode test above for why these are wired
			// individually rather than via mockHappyPathActivities.
			env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
				Return(UpdateSessionStatusResult{}, nil)
			env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
				Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
			env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
				Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil)
			env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
				Return(CommitTurnResult{Done: false}, nil)
			env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
				Return(SumCostResult{CostUSD: 0}, nil)

			env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
				Return(ResolveAgentDefinitionResult{
					Model:      "test-model",
					Definition: session.AgentDefinition{ToolLoadingMode: mode},
				}, nil)

			var unlockedToolsCalled bool
			env.OnActivity(ActivityUnlockedTools, mock.Anything, mock.Anything).
				Return(UnlockedToolsResult{}, nil).
				Run(func(args mock.Arguments) { unlockedToolsCalled = true })

			var listIn ListToolDefinitionsInput
			env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
				Return(ListToolDefinitionsResult{}, nil).
				Run(func(args mock.Arguments) { listIn = args.Get(1).(ListToolDefinitionsInput) })

			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
			}, time.Second)
			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(SignalStop, struct{}{})
			}, 2*time.Second)

			env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())
			require.False(t, unlockedToolsCalled, "a bulk/unset-mode definition must never execute ActivityUnlockedTools")
			require.Equal(t, session.ToolLoadingMode(""), listIn.Mode, "a bulk/unset-mode definition must call ListToolDefinitions with a zero-valued Mode")
			require.Empty(t, listIn.Unlocked)
		})
	}
}

// orderTracker records the name of each activity call, in the order
// mocked activities observe them -- a small thread-safe helper for the
// FR10 (issue #2673) ordering tests below, since testsuite's mocked
// activity handlers can run from a different goroutine than the test's
// own assertions (mirrors statusTracker above).
type orderTracker struct {
	mu    sync.Mutex
	order []string
}

func (o *orderTracker) record(name string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.order = append(o.order, name)
}

func (o *orderTracker) snapshot() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]string, len(o.order))
	copy(out, o.order)
	return out
}

// TestSessionWorkflow_SearchMode_ActivityOrderIsUnlockedToolsThenListToolDefinitionsThenBuildContext
// is FR10's (issue #2673) own workflow-ordering guard, complementing
// TestSessionWorkflow_SearchMode_ExecutesUnlockedToolsBeforeSearchModeListToolDefinitions
// above (which only proves UnlockedTools precedes ListToolDefinitions):
// this proves the full three-activity order a search-mode turn must
// execute so BuildContext can charge the turn's resolved tools against
// fitToBudget (budget.go) -- ActivityUnlockedTools, then
// ActivityListToolDefinitions, then ActivityBuildContext -- the reordering
// workflow.go's processTurn doc comment describes under the
// "session-workflow-tool-search-loading" change ID. The real
// ActivityListToolDefinitions persists its resolved list to a
// turn_tool_defs row (ListToolDefinitionsResult's doc comment,
// activities.go) rather than returning it to the workflow, so this test
// (which mocks every activity and never touches Postgres) can only assert
// the ORDER, not that BuildContext actually saw the tools -- see
// context_integration_test.go / search_mode_e2e_integration_test.go for
// coverage of the real read-after-write behavior.
func TestSessionWorkflow_SearchMode_ActivityOrderIsUnlockedToolsThenListToolDefinitionsThenBuildContext(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	order := &orderTracker{}
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil)
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{
			Model:      "test-model",
			Definition: session.AgentDefinition{ToolLoadingMode: session.ToolLoadingModeSearch},
		}, nil)
	env.OnActivity(ActivityUnlockedTools, mock.Anything, mock.Anything).
		Return(UnlockedToolsResult{ToolNames: []string{"a"}}, nil).
		Run(func(args mock.Arguments) { order.record(ActivityUnlockedTools) })
	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil).
		Run(func(args mock.Arguments) { order.record(ActivityListToolDefinitions) })
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil).
		Run(func(args mock.Arguments) { order.record(ActivityBuildContext) })
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil)
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t,
		[]string{ActivityUnlockedTools, ActivityListToolDefinitions, ActivityBuildContext},
		order.snapshot(),
		"a search-mode turn must resolve Tools (UnlockedTools -> ListToolDefinitions) BEFORE BuildContext, not after",
	)
}

// TestSessionWorkflow_BulkMode_ActivityOrderIsBuildContextThenListToolDefinitions
// is the complementary guard: a bulk-mode turn's order is untouched by
// FR10's reordering -- ActivityBuildContext still runs before
// ActivityListToolDefinitions, exactly as before issue #2673.
func TestSessionWorkflow_BulkMode_ActivityOrderIsBuildContextThenListToolDefinitions(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	order := &orderTracker{}
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil)
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{
			Model:      "test-model",
			Definition: session.AgentDefinition{ToolLoadingMode: session.ToolLoadingModeBulk},
		}, nil)
	env.OnActivity(ActivityUnlockedTools, mock.Anything, mock.Anything).
		Return(UnlockedToolsResult{}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil).
		Run(func(args mock.Arguments) { order.record(ActivityBuildContext) })
	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil).
		Run(func(args mock.Arguments) { order.record(ActivityListToolDefinitions) })
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil)
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t,
		[]string{ActivityBuildContext, ActivityListToolDefinitions},
		order.snapshot(),
		"a bulk-mode turn's order must stay BuildContext -> ListToolDefinitions, exactly as before FR10's reordering",
	)
}

// TestSessionWorkflow_ContextChainRefs_ThreadsCompactIDsNotEventLists proves
// FR6/NFR1 under a fresh workflow execution (context-chain version 1): the
// activity inputs/outputs thread the compact ContextHeadID and DefinitionID
// instead of the EventIDs list or the full AgentDefinition.
func TestSessionWorkflow_ContextChainRefs_ThreadsCompactIDsNotEventLists(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	defID := uuid.New()
	headID := uuid.New()
	prompt := "agent prompt"

	var mu sync.Mutex
	var buildIn BuildContextInput
	var callIn CallModelInput
	var commitIn CommitTurnInput

	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{
			Model: "test-model",
			Definition: session.AgentDefinition{
				ID:           defID,
				AgentID:      "agent-1",
				SystemPrompt: &prompt,
			},
		}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{ContextHeadID: headID}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			buildIn = args.Get(1).(BuildContextInput)
		})
	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil)
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			callIn = args.Get(1).(CallModelInput)
		})
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			commitIn = args.Get(1).(CommitTurnInput)
		})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "hello"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, buildIn.ContextChainVersion, 1)
	require.Equal(t, defID, buildIn.DefinitionID, "BuildContext must receive the bounded definition lookup ID")
	require.Equal(t, session.AgentDefinition{}, buildIn.Definition, "BuildContext must not receive the full AgentDefinition under version 1")
	require.Equal(t, headID, callIn.ContextHeadID, "CallModel must receive the compact context head ID")
	require.Nil(t, callIn.EventIDs, "CallModel must not receive EventIDs under version 1")
	require.Equal(t, defID, callIn.DefinitionID, "CallModel must receive the bounded definition lookup ID")
	require.Nil(t, callIn.SystemPrompt, "CallModel must not carry the full system prompt under version 1")
	require.Equal(t, headID, commitIn.ContextHeadID, "CommitTurn must receive the compact context head ID")
	require.Nil(t, commitIn.EventIDs, "CommitTurn must not receive EventIDs under version 1")
}

// TestSessionWorkflow_ContextChainRefs_PerTurnPayloadSizeStaysConstant proves
// NFR1 under context-chain version 1: across several turns the serialized
// activity inputs the workflow records in history stay compact and constant
// instead of growing with the prior transcript or the agent definition.
func TestSessionWorkflow_ContextChainRefs_PerTurnPayloadSizeStaysConstant(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	defID := uuid.New()
	// Large enough that leaking the full system prompt into a per-turn
	// activity input would dwarf any compact-reference payload.
	prompt := strings.Repeat("system prompt text ", 300)
	const turns = 3

	var mu sync.Mutex
	buildInputs := make(map[int]BuildContextInput)
	callInputs := make(map[int]CallModelInput)
	commitInputs := make(map[int]CommitTurnInput)

	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{
			Model: "test-model",
			Definition: session.AgentDefinition{
				ID:           defID,
				AgentID:      "agent-1",
				SystemPrompt: &prompt,
			},
		}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in BuildContextInput) (BuildContextResult, error) {
			mu.Lock()
			buildInputs[in.Turn] = in
			mu.Unlock()
			return BuildContextResult{ContextHeadID: uuid.New()}, nil
		})
	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil)
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CallModelInput) (CallModelResult, error) {
			mu.Lock()
			callInputs[in.Turn] = in
			mu.Unlock()
			return CallModelResult{Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}}, nil
		})
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CommitTurnInput) (CommitTurnResult, error) {
			mu.Lock()
			commitInputs[in.Turn] = in
			mu.Unlock()
			return CommitTurnResult{Done: false}, nil
		})

	for i := 0; i < turns; i++ {
		turn := i + 1
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: fmt.Sprintf("turn %d", turn)})
		}, time.Duration(turn)*time.Second)
	}
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, time.Duration(turns+1)*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	dc := converter.GetDefaultDataConverter()
	payloadSize := func(v any) int {
		payloads, err := dc.ToPayloads(v)
		require.NoError(t, err)
		total := 0
		for _, p := range payloads.Payloads {
			total += len(p.GetData())
		}
		return total
	}

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, buildInputs, turns)
	require.Len(t, callInputs, turns)
	require.Len(t, commitInputs, turns)

	var firstCallSize, firstCommitSize, firstBuildSize int
	for turn := 1; turn <= turns; turn++ {
		buildIn := buildInputs[turn]
		callIn := callInputs[turn]
		commitIn := commitInputs[turn]

		require.GreaterOrEqual(t, buildIn.ContextChainVersion, 1)
		require.Equal(t, defID, buildIn.DefinitionID)
		require.Equal(t, session.AgentDefinition{}, buildIn.Definition)
		require.Nil(t, callIn.EventIDs)
		require.Nil(t, callIn.SystemPrompt)
		require.Nil(t, commitIn.EventIDs)

		buildSize := payloadSize(buildIn)
		callSize := payloadSize(callIn)
		commitSize := payloadSize(commitIn)
		if turn == 1 {
			firstBuildSize, firstCallSize, firstCommitSize = buildSize, callSize, commitSize
		}
		// The turn int (and its string form) can add a byte at a digit
		// boundary; anything beyond that means a per-turn payload grew.
		require.LessOrEqual(t, buildSize, firstBuildSize+4, "turn %d BuildContextInput must not grow with the transcript", turn)
		require.LessOrEqual(t, callSize, firstCallSize+4, "turn %d CallModelInput must not grow with the transcript", turn)
		require.LessOrEqual(t, commitSize, firstCommitSize+4, "turn %d CommitTurnInput must not grow with the transcript", turn)
		require.Less(t, callSize, 1024, "turn %d CallModelInput must carry compact references, not the full system prompt", turn)
		require.Less(t, commitSize, 1024, "turn %d CommitTurnInput must carry compact references", turn)
	}
}

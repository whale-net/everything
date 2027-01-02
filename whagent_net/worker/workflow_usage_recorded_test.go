package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// runUsageRecordedToolLoopTurn runs one turn with a two-iteration tool loop
// (three model responses). Each response reports usage recorded on arrival
// when recorded is true. Each non-final iteration commits a cost of 0.01.
// It returns the final CommitTurn input and every SumCost ExcludeTurn read.
func runUsageRecordedToolLoopTurn(t *testing.T, recorded bool) (CommitTurnInput, []int) {
	t.Helper()
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(compactResolveResult("test-model", session.AgentDefinition{}), nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)

	calls := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(func(context.Context, CallModelInput) (CallModelResult, error) {
			calls++
			resp := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}
			if calls <= 2 {
				resp.ToolCalls = []llm.ToolCall{{ID: "call-1", Name: "lookup", Arguments: "{}"}}
			}
			return CallModelResult{Response: resp, UsageRecorded: recorded}, nil
		})

	var excludeTurns []int
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in SumCostInput) (SumCostResult, error) {
			excludeTurns = append(excludeTurns, in.ExcludeTurn)
			return SumCostResult{}, nil
		})

	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(CommitToolLoopIterationResult{CostUSD: 0.01}, nil)

	var final CommitTurnInput
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CommitTurnInput) (CommitTurnResult, error) {
			final = in
			return CommitTurnResult{}, nil
		})

	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "go"}) }, time.Second)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalStop, struct{}{}) }, 2*time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return final, excludeTurns
}

// TestSessionWorkflow_ToolLoop_UsageRecordedOnArrival_FinalCommitAddsNothingTwice
// proves the double-count guard: when every response was recorded on
// arrival, the turn's final commit is handed no prior cost to add (its
// turn_usage row already holds it), and the in-loop cap read excludes this
// turn so its cost is not counted once from turn_usage and again from the
// tally.
func TestSessionWorkflow_ToolLoop_UsageRecordedOnArrival_FinalCommitAddsNothingTwice(t *testing.T) {
	final, excludeTurns := runUsageRecordedToolLoopTurn(t, true)

	assert.True(t, final.UsageRecorded, "the final response was recorded on arrival")
	assert.Equal(t, 0.0, final.PriorCostUSD, "recorded iterations must not be added again by the final commit")
	assert.Equal(t, int64(0), int64(final.PriorPromptTokens))
	assert.Contains(t, excludeTurns, 1, "the in-loop cap read must exclude the running turn")
}

// TestSessionWorkflow_ToolLoop_UsageNotRecorded_FinalCommitCarriesEarlierIterations
// is the fallback: when no response was recorded on arrival (the write
// failed), the final commit carries the two earlier iterations' cost, so
// the turn still counts each response exactly once.
func TestSessionWorkflow_ToolLoop_UsageNotRecorded_FinalCommitCarriesEarlierIterations(t *testing.T) {
	final, excludeTurns := runUsageRecordedToolLoopTurn(t, false)

	assert.False(t, final.UsageRecorded)
	assert.InDelta(t, 0.02, final.PriorCostUSD, 0.0000001, "two unrecorded iterations at 0.01 each")
	assert.Contains(t, excludeTurns, 1, "the in-loop cap read still excludes the running turn")
}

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

// Runs a turn with one tool-loop iteration and returns the search limit each
// of the two commit activities was given.
func searchLimitsPerCommit(t *testing.T, def session.AgentDefinition) []int {
	t.Helper()
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{Model: "test-model", Definition: def}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)

	calls := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(func(context.Context, CallModelInput) (CallModelResult, error) {
			calls++
			resp := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}
			if calls == 1 {
				resp.ToolCalls = []llm.ToolCall{{ID: "call-1", Name: "lookup", Arguments: "{}"}}
			}
			return CallModelResult{Response: resp}, nil
		})

	var got []int
	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
			got = append(got, in.WebSearchMaxSearches)
			return CommitToolLoopIterationResult{}, nil
		})
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CommitTurnInput) (CommitTurnResult, error) {
			got = append(got, in.WebSearchMaxSearches)
			return CommitTurnResult{}, nil
		})

	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "go"}) }, time.Second)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalStop, struct{}{}) }, 2*time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return got
}

func TestSessionWorkflow_WebSearch_BothCommitsCarryTheSearchLimit(t *testing.T) {
	assert.Equal(t, []int{4, 4}, searchLimitsPerCommit(t, session.AgentDefinition{WebSearch: true, WebSearchMaxSearches: 4}))
}

func TestSessionWorkflow_WebSearchOff_CommitsCarryNoSearchLimit(t *testing.T) {
	assert.Equal(t, []int{0, 0}, searchLimitsPerCommit(t, session.AgentDefinition{WebSearchMaxSearches: 4}))
}

// Each loop iteration's search count reaches the final commit's Prior* fields.
func TestSessionWorkflow_WebSearchCount_AccumulatesIntoFinalCommit(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{Model: "test-model", Definition: session.AgentDefinition{WebSearch: true}}, nil)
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
			return CallModelResult{Response: resp}, nil
		})

	iterations := 0
	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(func(context.Context, CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
			iterations++
			// Only the first is incomplete: the flag must stick.
			return CommitToolLoopIterationResult{WebSearchRequests: 2, WebSearchCountIncomplete: iterations == 1}, nil
		})
	var final CommitTurnInput
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CommitTurnInput) (CommitTurnResult, error) {
			final = in
			return CommitTurnResult{}, nil
		})

	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "go"}) }, time.Second)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalStop, struct{}{}) }, 2*time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.NoError(t, env.GetWorkflowError())
	assert.Equal(t, int64(4), final.PriorWebSearchRequests)
	assert.True(t, final.PriorWebSearchCountIncomplete)
}

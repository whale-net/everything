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

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// Runs one turn with a single tool-loop iteration and returns each
// CallModel call's search setting.
func webSearchSettingsPerCall(t *testing.T, def session.AgentDefinition) []*llm.WebSearchOptions {
	t.Helper()
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	registerActivityStubs(env)

	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(ResolveAgentDefinitionResult{Model: "test-model", Definition: def}, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)

	var got []*llm.WebSearchOptions
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CallModelInput) (CallModelResult, error) {
			got = append(got, in.WebSearch)
			resp := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}
			if len(got) == 1 {
				resp.ToolCalls = []llm.ToolCall{{ID: "call-1", Name: "lookup", Arguments: "{}"}}
			}
			return CallModelResult{Response: resp}, nil
		})

	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "go"}) }, time.Second)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(SignalStop, struct{}{}) }, 2*time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return got
}

func TestSessionWorkflow_WebSearch_BothCallModelSitesCarryTheSetting(t *testing.T) {
	got := webSearchSettingsPerCall(t, session.AgentDefinition{WebSearch: true, WebSearchMaxSearches: 4})
	want := &llm.WebSearchOptions{MaxSearches: 4}
	assert.Equal(t, []*llm.WebSearchOptions{want, want}, got)
}

func TestSessionWorkflow_WebSearchOff_CallModelCarriesNone(t *testing.T) {
	got := webSearchSettingsPerCall(t, session.AgentDefinition{WebSearchMaxSearches: 4})
	assert.Equal(t, []*llm.WebSearchOptions{nil, nil}, got)
}

func TestMessagePayload_SourcesStoredButNotReplayedOrCharged(t *testing.T) {
	msg := llm.Message{
		Role:      llm.RoleAssistant,
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "lookup", Arguments: "{}"}},
		Sources:   []llm.Source{{URL: "https://a.example", Title: "A"}},
	}
	payload, err := marshalMessagePayload(msg)
	require.NoError(t, err)
	assert.Contains(t, string(payload), `"sources":[{"url":"https://a.example","title":"A"}]`)

	msg.Sources = nil
	bare, err := marshalMessagePayload(msg)
	require.NoError(t, err)
	assert.NotContains(t, string(bare), "sources")

	ev := events.Event{Type: assistantMessageEventType(0), Payload: payload}
	replayed, err := eventsToMessages([]events.Event{ev})
	require.NoError(t, err)
	require.Len(t, replayed, 1)
	assert.Nil(t, replayed[0].Sources)
	assert.Equal(t, eventCharge(events.Event{Type: ev.Type, Payload: bare}), eventCharge(ev))
}

//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func loadWICanary(t *testing.T) string {
	t.Helper()
	path, err := runfiles.Rlocation("_main/whagent_net/conformance/testdata/response_cases.json")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var fixture struct {
		Canary string `json:"canary"`
	}
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.NotEmpty(t, fixture.Canary)
	return fixture.Canary
}

// TestResponseContractConformanceIntegration_RealEnginePersistenceAndReconnect
// drives the real SessionWorkflow, real Activities.CallModel and real
// enforceResponseContract loop against a real Postgres store, with a scripted
// HTTP provider (deterministic responses + call counter). It proves the
// attempt/correction loop commits real progress and outcomes, reconnect reads
// identical typed events without rerunning, and rejected candidate canaries
// never reach transcript history or logs.
func TestResponseContractConformanceIntegration_RealEnginePersistenceAndReconnect(t *testing.T) {
	canary := loadWICanary(t)
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)

	schema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:       whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
		EnumValues: []string{"ok", "retry"},
	}}
	def := savedDefinition(t, ctx, store, session.AgentDefinition{
		AgentID:          "response-contract-integration-agent",
		Model:            stringPtrForWI("test-model"),
		MaxTurns:         10,
		MaxCostUSD:       5,
		ResponseSettings: &whagentpb.ResponseSettings{Schema: schema, AttemptLimit: int32PtrForWI(3)},
	})
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))

	// Scripted provider: turn 1 invalid then valid; turn 2 three invalids
	// exhausting the limit. Invalid candidates carry the real canary.
	providerContents := []string{
		`not-json-` + canary,
		`"ok"`,
		`not-json-a-` + canary,
		`not-json-b`,
		`not-json-c`,
	}
	var mu sync.Mutex
	providerCalls := 0
	providerBodies := []map[string]any{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		idx := providerCalls
		providerCalls++
		providerBodies = append(providerBodies, body)
		mu.Unlock()
		content := ""
		if idx < len(providerContents) {
			content = providerContents[idx]
		}
		encoded, _ := json.Marshal(content)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"gen-` + string(rune('a'+idx%26)) + `","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":` + string(encoded) + `}}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4,"cost":0.001}}`))
	}))
	t.Cleanup(ts.Close)

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prevLogger)

	acts := newSearchToolsTestActivities(t, store)
	acts.LLM = llm.NewClient("test-key", ts.URL)
	holder := newActivityHolder(acts)
	counters := newActivityCounters()

	tsEnv := testsuite.WorkflowTestSuite{}
	env := tsEnv.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	registerE2EActivities(env, holder, counters, nil)
	env.RegisterActivityWithOptions(func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
		return holder.get().CallModel(ctx, in)
	}, activity.RegisterOptions{Name: ActivityCallModel})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "first turn"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "second turn"})
	}, 2*time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 5*time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: sess.SessionID})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	callsAfterRun := providerCalls
	bodies := append([]map[string]any(nil), providerBodies...)
	mu.Unlock()
	assert.Equal(t, 5, callsAfterRun, "turn 1 uses 2 attempts, turn 2 uses 3 attempts")
	require.Len(t, bodies, 5)
	for i, body := range bodies {
		stream, ok := body["stream"].(bool)
		if ok {
			assert.False(t, stream, "enforced calls must request buffered non-streaming responses (call %d)", i)
		}
	}
	// First request carries the effective contract instruction.
	msgs, _ := bodies[0]["messages"].([]any)
	foundInstruction := false
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if role, _ := mm["role"].(string); role == "system" {
			if content, _ := mm["content"].(string); bytes.Contains([]byte(content), []byte("Response contract (enforced)")) {
				foundInstruction = true
			}
		}
	}
	assert.True(t, foundInstruction, "model receives effective contract before first answer")

	// Real transcript rows: progress + exactly one accepted answer for turn 1
	// and one structured failure (no assistant answer) for turn 2.
	evs, err := store.Transcript().Read(ctx, sess.SessionID, 0, 100)
	require.NoError(t, err)
	var turn1Progress, turn1Accepted, turn2Progress, turn2Failure int
	for _, ev := range evs {
		raw, _ := json.Marshal(ev)
		assert.NotContains(t, string(raw), canary, "transcript history must never store rejected candidate content")
		assert.NotContains(t, string(ev.Payload), canary)
		progress, outcome, ok := events.ResponseEventPayload(ev.Type, ev.Payload)
		if ok && progress != nil {
			if ev.Turn == 1 {
				turn1Progress++
			}
			if ev.Turn == 2 {
				turn2Progress++
			}
		}
		if outcome != nil {
			if ev.Turn == 1 && outcome.AcceptedJSON != nil {
				turn1Accepted++
				assert.Equal(t, `"ok"`, *outcome.AcceptedJSON)
			}
			if ev.Turn == 2 && outcome.Failure != nil {
				turn2Failure++
				assert.Equal(t, events.ResponseValidationExhaustedCode, outcome.Failure.Code)
				assert.Equal(t, int32(3), outcome.Failure.AttemptsUsed)
				assert.Equal(t, int32(3), outcome.Failure.AttemptLimit)
				assert.Equal(t, "root", outcome.Failure.Path)
			}
		}
	}
	assert.Equal(t, 1, turn1Progress)
	assert.Equal(t, 1, turn1Accepted)
	assert.Equal(t, 2, turn2Progress)
	assert.Equal(t, 1, turn2Failure)
	assert.NotContains(t, logBuf.String(), canary, "logs must not reveal rejected candidate content")

	// Reconnect/replay: reading the completed session twice returns identical
	// events and does not rerun the model or append duplicates.
	first, err := store.Transcript().Read(ctx, sess.SessionID, 0, 100)
	require.NoError(t, err)
	second, err := store.Transcript().Read(ctx, sess.SessionID, 0, 100)
	require.NoError(t, err)
	require.Equal(t, len(first), len(second))
	for i := range first {
		assert.Equal(t, first[i].Seq, second[i].Seq)
		assert.Equal(t, first[i].Type, second[i].Type)
		assert.Equal(t, string(first[i].Payload), string(second[i].Payload))
	}
	mu.Lock()
	callsAfterReconnect := providerCalls
	mu.Unlock()
	assert.Equal(t, callsAfterRun, callsAfterReconnect, "reconnect must not rerun the turn")

	// Raw DB check: no candidate canary anywhere in transcript_event.
	var leakCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event WHERE session_id = $1 AND payload::text LIKE '%' || $2 || '%'
	`, sess.SessionID, canary).Scan(&leakCount))
	assert.Zero(t, leakCount)
}

func stringPtrForWI(v string) *string { return &v }
func int32PtrForWI(v int32) *int32    { return &v }

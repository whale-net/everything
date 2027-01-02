//go:build integration

// See //whagent_net/session:session_integration_test's BUILD comment for
// why this file only builds under the "integration" tag (real Postgres via
// dbtest, requires Docker) and is excluded from `bazel test //...`.
package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// modelCallUsageTestServer answers every chat completion with one assistant
// message and a provider-reported cost of costUSD, so CallModel's usage
// comes from the response and needs no price table.
func modelCallUsageTestServer(t *testing.T, costUSD float64) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		body := `{"id":"g","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":` + jsonFloat(costUSD) + `}}`
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// jsonFloat renders f as a JSON number for the fake provider's cost field.
func jsonFloat(f float64) string {
	raw, _ := json.Marshal(f)
	return string(raw)
}

// appendModelCallUsageUserMessage appends one user message to sessionID's
// transcript for turn and returns its event ID, the input CallModel reads.
func appendModelCallUsageUserMessage(t *testing.T, ctx context.Context, store *session.Store, sessionID uuid.UUID, turn int) uuid.UUID {
	t.Helper()
	payload, err := marshalMessagePayload(llm.Message{Role: llm.RoleUser, Content: "question"})
	require.NoError(t, err)
	ev, err := store.Transcript().Append(ctx, sessionID, turn, events.EventTypeUserMessage, payload)
	require.NoError(t, err)
	return ev.EventID
}

// TestActivities_CallModel_RecordsResponseCostOnArrival proves the on-arrival
// write: with an open agent assignment, a response's cost is in
// model_call_usage and folded into turn_usage as CallModel returns, before
// any commit, and the result says so (UsageRecorded) so the commit does not
// add it again.
func TestActivities_CallModel_RecordsResponseCostOnArrival(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	ts := modelCallUsageTestServer(t, 0.004)
	a := &Activities{Store: store, LLM: llm.NewClient("k", ts.URL)}

	sess := newTestSessionRow(t, ctx, store)
	def := &session.AgentDefinition{AgentID: "model-call-usage-agent", Model: strPtrW("test-model"), MaxTurns: 10}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))

	eventID := appendModelCallUsageUserMessage(t, ctx, store, sess.SessionID, 1)
	res, err := a.CallModel(ctx, CallModelInput{
		SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model",
	})
	require.NoError(t, err)
	assert.True(t, res.UsageRecorded, "a response written on arrival must report UsageRecorded")

	var rows int
	var callCost float64
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(SUM(cost_usd), 0)::float8 FROM model_call_usage WHERE session_id = $1 AND turn = 1
	`, sess.SessionID).Scan(&rows, &callCost))
	assert.Equal(t, 1, rows, "one response must record one model_call_usage row")
	assert.InDelta(t, 0.004, callCost, 0.0000001)

	total, err := store.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.InDelta(t, 0.004, total, 0.0000001, "the response's cost must be in turn_usage before any commit")
}

// TestActivities_CallModel_UnrecordedWhenNoOpenAssignment proves the
// fallback: when the on-arrival write fails (here, no open agent assignment),
// CallModel still returns the response and does not fail the activity, which
// would buy the call again. It reports UsageRecorded false so the turn's
// commit adds the cost instead.
func TestActivities_CallModel_UnrecordedWhenNoOpenAssignment(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	ts := modelCallUsageTestServer(t, 0.004)
	a := &Activities{Store: store, LLM: llm.NewClient("k", ts.URL)}

	sess := newTestSessionRow(t, ctx, store)
	eventID := appendModelCallUsageUserMessage(t, ctx, store, sess.SessionID, 1)

	res, err := a.CallModel(ctx, CallModelInput{
		SessionID: sess.SessionID, Turn: 1, EventIDs: []uuid.UUID{eventID}, Model: "test-model",
	})
	require.NoError(t, err, "a failed usage write must not fail the activity")
	assert.False(t, res.UsageRecorded, "a response that could not be written must report UsageRecorded false")
	assert.Equal(t, "ok", res.Response.Message.Content, "the response itself must still be returned")

	var rows int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM model_call_usage WHERE session_id = $1`, sess.SessionID).Scan(&rows))
	assert.Equal(t, 0, rows)
}

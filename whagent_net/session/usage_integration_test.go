//go:build integration

package session_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/session"
)

// TestUsageStore_SumCost_SumsAcrossTurnsIncludingEstimated proves SumCost
// is a running total across every turn_usage row for the session,
// including rows with CostEstimated true (FR7: never a separately-mutated
// counter, and an estimated cost still counts).
func TestUsageStore_SumCost_SumsAcrossTurnsIncludingEstimated(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "usage-agent")

	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 1, Model: "test-model",
		PromptTokens: 100, CompletionTokens: 50, CostUSD: 0.01, CostEstimated: false,
	}))
	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 2, Model: "test-model",
		PromptTokens: 200, CompletionTokens: 100, CostUSD: 0.02, CostEstimated: true,
	}))

	total, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.InDelta(t, 0.03, total, 0.0000001, "SumCost must include estimated-cost rows in the running total")
}

// TestUsageStore_SumCost_NoRows_ReturnsZero proves SumCost never errors on
// a session with no turn_usage rows -- COALESCE(SUM(...), 0), not a NULL
// propagating out.
func TestUsageStore_SumCost_NoRows_ReturnsZero(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)

	total, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 0.0, total)
}

// TestUsageStore_Summary_NoRows_ReturnsZero proves Summary's documented
// zero-value contract for a session with no turn_usage rows: 0 turns used,
// 0 cost, and cost_estimated false -- no special-casing, just COUNT/
// COALESCE(SUM)/bool_or all degrading cleanly over zero rows.
func TestUsageStore_Summary_NoRows_ReturnsZero(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)

	summary, err := s.Usage().Summary(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 0, summary.TurnsUsed)
	assert.Equal(t, 0.0, summary.CostUSD)
	assert.False(t, summary.CostEstimated)
	assert.Zero(t, summary.WebSearchRequests)
	assert.False(t, summary.WebSearchCountIncomplete)
}

// Search counts sum across turns, and one incomplete turn marks the session.
func TestUsageStore_Summary_WebSearchCount_SumsAndAnyIncomplete(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "usage-agent")

	turns := []session.TurnUsage{
		{Turn: 1, WebSearchRequests: 2},
		{Turn: 2, WebSearchRequests: 1, WebSearchCountIncomplete: true},
		{Turn: 3, WebSearchRequests: 4},
	}
	for _, u := range turns {
		u.SessionID, u.Model = sess.SessionID, "test-model"
		require.NoError(t, s.Usage().RecordTurn(ctx, u))
	}

	summary, err := s.Usage().Summary(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, int64(7), summary.WebSearchRequests)
	assert.True(t, summary.WebSearchCountIncomplete)
}

// TestUsageStore_Summary_MixedRows_TrueCountExactCostAnyEstimated proves
// Summary over a mix of estimated and non-estimated rows returns the true
// row count, the exact summed cost (full NUMERIC(12,6) precision -- FR4),
// and cost_estimated true because at least one row is estimated, even
// though most are not (NFR5: this must reflect "any row estimated", not
// "all rows estimated" or "majority").
//
// This is also the test the issue's red/green instruction targets:
// changing Summary's `bool_or` to `bool_and` must turn this test's
// cost_estimated assertion red, since only one of the three rows here is
// estimated.
func TestUsageStore_Summary_MixedRows_TrueCountExactCostAnyEstimated(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "usage-agent")

	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 1, Model: "test-model",
		PromptTokens: 100, CompletionTokens: 50, CostUSD: 0.010001, CostEstimated: false,
	}))
	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 2, Model: "test-model",
		PromptTokens: 200, CompletionTokens: 100, CostUSD: 0.020002, CostEstimated: false,
	}))
	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{
		SessionID: sess.SessionID, Turn: 3, Model: "test-model",
		PromptTokens: 300, CompletionTokens: 150, CostUSD: 0.030003, CostEstimated: true,
	}))

	summary, err := s.Usage().Summary(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 3, summary.TurnsUsed, "TurnsUsed must be the true committed row count")
	assert.InDelta(t, 0.060006, summary.CostUSD, 0.0000001, "CostUSD must be the exact summed cost to full precision")
	assert.True(t, summary.CostEstimated, "CostEstimated must be true when any summed row is estimated, even though only one of three rows here is")
}

// TestUsageStore_CostUSD_RejectsNullInsert proves cost_usd is a real NOT
// NULL column (FR7: unknown cost is never zero and never null) -- a raw
// INSERT with it explicitly NULL must be rejected.
func TestUsageStore_CostUSD_RejectsNullInsert(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO turn_usage (session_id, turn, model, prompt_tokens, completion_tokens, cost_usd, cost_estimated)
		VALUES ($1, 1, 'test-model', 10, 5, NULL, true)
	`, sess.SessionID)
	assert.Error(t, err, "a NULL cost_usd must be rejected by the NOT NULL constraint (FR7)")

	var count int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM turn_usage WHERE session_id = $1`, sess.SessionID).Scan(&count))
	assert.Equal(t, 0, count, "the rejected insert must not leave a row behind")
}

// TestUsageStore_RecordTurn_RecordsOpenAssignmentDefinitionID proves
// RecordTurn stamps the open assignment's definition id, and that after an
// agent switch later turns carry the new id.
func TestUsageStore_RecordTurn_RecordsOpenAssignmentDefinitionID(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	defA := assignNewAgent(t, ctx, s, sess, "agent-a")

	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: sess.SessionID, Turn: 1, Model: "m"}))

	defB := upsertAgent(t, ctx, s, "agent-b")
	require.NoError(t, s.AgentDefinitions().AssignToSession(ctx, sess.SessionID, defB.ID))
	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: sess.SessionID, Turn: 2, Model: "m"}))

	for turn, want := range map[int]uuid.UUID{1: defA.ID, 2: defB.ID} {
		var got uuid.UUID
		require.NoError(t, db.Pool.QueryRow(ctx, `SELECT agent_definition_id FROM turn_usage WHERE session_id = $1 AND turn = $2`, sess.SessionID, turn).Scan(&got))
		assert.Equal(t, want, got, "turn %d", turn)
	}
}

// TestUsageStore_RecordTurn_NoOpenAssignment_Errors proves RecordTurn never
// writes a usage row without a definition id.
func TestUsageStore_RecordTurn_NoOpenAssignment_Errors(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)

	require.Error(t, s.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: sess.SessionID, Turn: 1, Model: "m"}))

	var n int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM turn_usage WHERE session_id = $1`, sess.SessionID).Scan(&n))
	assert.Zero(t, n)
}

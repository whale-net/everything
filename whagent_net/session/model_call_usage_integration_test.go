//go:build integration

// See store_integration_test.go's package doc comment for why this file
// only builds under the "integration" tag.
package session_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/session"
)

// modelCallUsageFixture is one RecordModelCall call for sess's turn, with
// a fresh call_id -- the shape CallModel's on-arrival write sends.
func modelCallUsageFixture(sessionID uuid.UUID, turn int, costUSD float64) session.ModelCallUsage {
	return session.ModelCallUsage{
		CallID:           uuid.New(),
		SessionID:        sessionID,
		Turn:             turn,
		Model:            "test-model",
		PromptTokens:     100,
		CompletionTokens: 50,
		CostUSD:          costUSD,
	}
}

// TestModelCallUsage_RecordModelCall_RepeatedCallIDCountsOnce proves a
// retried write is a no-op: the same call_id recorded twice adds one
// model_call_usage row and one call's cost to turn_usage.
func TestModelCallUsage_RecordModelCall_RepeatedCallIDCountsOnce(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "model-call-repeat-agent")

	call := modelCallUsageFixture(sess.SessionID, 1, 0.01)
	require.NoError(t, s.Usage().RecordModelCall(ctx, call))
	require.NoError(t, s.Usage().RecordModelCall(ctx, call), "a repeated call_id must succeed, not error")

	var rows int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM model_call_usage WHERE session_id = $1
	`, sess.SessionID).Scan(&rows))
	assert.Equal(t, 1, rows, "a repeated call_id must not insert a second model_call_usage row")

	total, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.InDelta(t, 0.01, total, 0.0000001, "a repeated call_id must fold its cost into turn_usage once")
}

// TestModelCallUsage_RecordModelCall_ConcurrentCalls_TurnUsageEqualsSum
// proves the session lock serialises concurrent writes: with calls
// recorded in parallel, turn_usage equals the sum of the turn's
// model_call_usage rows, and its token counts match too.
func TestModelCallUsage_RecordModelCall_ConcurrentCalls_TurnUsageEqualsSum(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "model-call-concurrent-agent")

	const calls = 8
	var wg sync.WaitGroup
	errs := make(chan error, calls)
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func(costUSD float64) {
			defer wg.Done()
			errs <- s.Usage().RecordModelCall(ctx, modelCallUsageFixture(sess.SessionID, 1, costUSD))
		}(0.001 * float64(i+1))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	var (
		rowCount, sumPrompt, sumCompletion int64
		sumCost                            float64
	)
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(completion_tokens), 0), COALESCE(SUM(cost_usd), 0)::float8
		FROM model_call_usage WHERE session_id = $1 AND turn = 1
	`, sess.SessionID).Scan(&rowCount, &sumPrompt, &sumCompletion, &sumCost))
	assert.Equal(t, int64(calls), rowCount)

	var (
		turnPrompt, turnCompletion int64
		turnCost                   float64
	)
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT prompt_tokens, completion_tokens, cost_usd::float8
		FROM turn_usage WHERE session_id = $1 AND turn = 1
	`, sess.SessionID).Scan(&turnPrompt, &turnCompletion, &turnCost))
	assert.Equal(t, sumPrompt, turnPrompt, "turn_usage prompt tokens must equal the sum of its calls")
	assert.Equal(t, sumCompletion, turnCompletion, "turn_usage completion tokens must equal the sum of its calls")
	assert.InDelta(t, sumCost, turnCost, 0.0000001, "turn_usage cost must equal the sum of its calls")
}

// TestModelCallUsage_CommitTurn_AfterRecordedCalls_AddsOnlyUnrecorded
// proves the double-count guard: a turn whose first two responses were
// recorded on arrival, and whose final response was not, commits with only
// that final response's cost, so the turn's total is each response once.
// A retried commit adds nothing more.
func TestModelCallUsage_CommitTurn_AfterRecordedCalls_AddsOnlyUnrecorded(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "model-call-commit-agent")

	require.NoError(t, s.Usage().RecordModelCall(ctx, modelCallUsageFixture(sess.SessionID, 1, 0.01)))
	require.NoError(t, s.Usage().RecordModelCall(ctx, modelCallUsageFixture(sess.SessionID, 1, 0.02)))

	params := testCommitTurnParams(sess)
	params.Usage.CostUSD = 0.005 // only the unrecorded final response
	_, err := s.CommitTurn(ctx, params)
	require.NoError(t, err, "CommitTurn must accept a turn_usage row already created by RecordModelCall")

	_, err = s.CommitTurn(ctx, params)
	require.NoError(t, err, "a retried CommitTurn must succeed")

	var usageRows int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM turn_usage WHERE session_id = $1 AND turn = $2
	`, sess.SessionID, params.Turn).Scan(&usageRows))
	assert.Equal(t, 1, usageRows, "the turn must keep exactly one turn_usage row")

	total, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.InDelta(t, 0.035, total, 0.0000001, "each response's cost must count exactly once")
}

// TestModelCallUsage_SumCostExcludingTurn_SkipsOwnTurn proves the cap
// read used mid-loop leaves out the running turn's own recorded cost,
// while SumCost still includes every turn.
func TestModelCallUsage_SumCostExcludingTurn_SkipsOwnTurn(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "model-call-exclude-agent")

	require.NoError(t, s.Usage().RecordModelCall(ctx, modelCallUsageFixture(sess.SessionID, 1, 0.01)))
	require.NoError(t, s.Usage().RecordModelCall(ctx, modelCallUsageFixture(sess.SessionID, 2, 0.02)))

	excluding, err := s.Usage().SumCostExcludingTurn(ctx, sess.SessionID, 2)
	require.NoError(t, err)
	assert.InDelta(t, 0.01, excluding, 0.0000001, "turn 2's own recorded cost must be left out")

	total, err := s.Usage().SumCost(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.InDelta(t, 0.03, total, 0.0000001, "SumCost must still include every turn")
}

// TestModelCallUsage_RecordModelCall_NoOpenAssignment_ErrorsAndWritesNothing
// proves a call for a session with no open agent assignment fails and
// leaves both tables untouched, so the caller's unrecorded fallback applies.
func TestModelCallUsage_RecordModelCall_NoOpenAssignment_ErrorsAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)

	err := s.Usage().RecordModelCall(ctx, modelCallUsageFixture(sess.SessionID, 1, 0.01))
	require.Error(t, err)

	var calls, usage int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM model_call_usage WHERE session_id = $1`, sess.SessionID).Scan(&calls))
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM turn_usage WHERE session_id = $1`, sess.SessionID).Scan(&usage))
	assert.Equal(t, 0, calls)
	assert.Equal(t, 0, usage)
}

package session

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ModelCallUsage is one `model_call_usage` row: a single model response's
// cost, recorded when the response arrives. CallID is minted by the caller
// before the write, so a repeated RecordModelCall with the same CallID adds
// nothing.
type ModelCallUsage struct {
	CallID           uuid.UUID
	SessionID        uuid.UUID
	Turn             int
	Model            string
	PromptTokens     int64
	CompletionTokens int64
	CostUSD          float64
	CostEstimated    bool
	GenerationID     *string
	// WebSearchRequests and WebSearchCountIncomplete match TurnUsage's fields.
	WebSearchRequests        int64
	WebSearchCountIncomplete bool
	RecordedAt               time.Time
}

// RecordModelCall inserts one model_call_usage row and folds its cost into
// the turn's turn_usage row, in one transaction under the session lock. The
// turn_usage row is created on the turn's first recorded call. A repeated
// CallID is a no-op, so the caller may retry the write freely. Concurrent
// calls leave turn_usage equal to the sum of its recorded calls.
func (s usageStore) RecordModelCall(ctx context.Context, call ModelCallUsage) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("record model call usage: begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := lockSessionTx(ctx, tx, call.SessionID); err != nil {
		return err
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO model_call_usage (call_id, session_id, turn, agent_definition_id, model, prompt_tokens, completion_tokens, cost_usd, cost_estimated, generation_id, web_search_requests, web_search_count_incomplete)
		SELECT $1, $2, $3, sa.agent_definition_id, $4, $5, $6, $7, $8, $9, $10, $11
		FROM session_agent sa
		WHERE sa.session_id = $2 AND sa.valid_to IS NULL
		ON CONFLICT (call_id) DO NOTHING
	`, call.CallID, call.SessionID, call.Turn, call.Model, call.PromptTokens, call.CompletionTokens,
		call.CostUSD, call.CostEstimated, call.GenerationID, call.WebSearchRequests, call.WebSearchCountIncomplete)
	if err != nil {
		return fmt.Errorf("record model call usage: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Either a repeat of an already-recorded call (a no-op) or no open
		// agent assignment (an error).
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM model_call_usage WHERE call_id = $1)`, call.CallID).Scan(&exists); err != nil {
			return fmt.Errorf("record model call usage: check existing: %w", err)
		}
		if !exists {
			return fmt.Errorf("record model call usage: session %s has no open agent assignment", call.SessionID)
		}
		return tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO turn_usage (session_id, turn, model, prompt_tokens, completion_tokens, cost_usd, cost_estimated, generation_id, agent_definition_id, web_search_requests, web_search_count_incomplete)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, sa.agent_definition_id, $9, $10
		FROM session_agent sa
		WHERE sa.session_id = $1 AND sa.valid_to IS NULL
		ON CONFLICT (session_id, turn) DO UPDATE SET
			model = EXCLUDED.model,
			prompt_tokens = turn_usage.prompt_tokens + EXCLUDED.prompt_tokens,
			completion_tokens = turn_usage.completion_tokens + EXCLUDED.completion_tokens,
			cost_usd = turn_usage.cost_usd + EXCLUDED.cost_usd,
			cost_estimated = turn_usage.cost_estimated OR EXCLUDED.cost_estimated,
			generation_id = COALESCE(EXCLUDED.generation_id, turn_usage.generation_id),
			web_search_requests = turn_usage.web_search_requests + EXCLUDED.web_search_requests,
			web_search_count_incomplete = turn_usage.web_search_count_incomplete OR EXCLUDED.web_search_count_incomplete
	`, call.SessionID, call.Turn, call.Model, call.PromptTokens, call.CompletionTokens, call.CostUSD,
		call.CostEstimated, call.GenerationID, call.WebSearchRequests, call.WebSearchCountIncomplete); err != nil {
		return fmt.Errorf("record model call usage: fold into turn usage: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("record model call usage: commit: %w", err)
	}
	return nil
}

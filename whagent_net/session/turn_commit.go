package session

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/whale-net/everything/whagent_net/events"
)

// CommitTurnParams is Store.CommitTurn's argument: the turn's model-
// response transcript event plus its usage row, committed together
// (issue #2114's CommitTurn activity, ARCHITECTURE.md "Session workflow"
// step 5). Usage.SessionID/Usage.Turn are ignored -- SessionID/Turn above
// are the single source of truth for both writes.
type CommitTurnParams struct {
	SessionID uuid.UUID
	Turn      int
	EventType string
	Payload   json.RawMessage
	Usage     TurnUsage
	// ResponseOutcome, when set, marks an enforced turn. An accepted
	// outcome commits one assistant_message event carrying the validated
	// JSON; an exhaustion commits only a response_outcome failure with no
	// assistant answer. EventType/Payload are ignored in that case so raw
	// rejected candidates can never be persisted.
	ResponseOutcome *events.ResponseOutcome
}

// CommitTurn atomically appends the turn's model-response transcript event
// and records its usage row, in one transaction guarded by the same
// per-session advisory lock Append/AppendIfAbsent use (transcript.go) --
// this is the durable boundary issue #2114's CommitTurn activity relies on
// for retry-safety (Testing phase: "a turn whose commit activity fails
// once and is retried commits exactly one set of events, no duplicated
// turn"). If a transcript_event row for (SessionID, Turn, EventType)
// already exists, this is a no-op: the paired turn_usage row was written
// in the same transaction that produced it, so it exists too, and neither
// write is repeated. Temporal's at-least-once activity execution can
// re-invoke the activity that calls this after a prior attempt's commit
// already succeeded but whose result was lost in transit (worker crash,
// RPC timeout) -- this is what makes that safe.
func (s *Store) CommitTurn(ctx context.Context, params CommitTurnParams) (events.Event, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return events.Event{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := lockSessionTx(ctx, tx, params.SessionID); err != nil {
		return events.Event{}, err
	}

	eventType := params.EventType
	payload := params.Payload
	if params.ResponseOutcome != nil {
		var err error
		eventType, payload, err = responseTurnEventSpec(*params.ResponseOutcome)
		if err != nil {
			return events.Event{}, err
		}
		// A turn has at most one terminal response outcome; a retry with
		// either branch returns the first committed event unchanged.
		for _, terminalType := range []string{events.EventTypeAssistantMessage, events.EventTypeResponseOutcome} {
			if existing, found, err := findEventTx(ctx, tx, params.SessionID, params.Turn, terminalType); err != nil {
				return events.Event{}, err
			} else if found {
				if err := tx.Commit(ctx); err != nil {
					return events.Event{}, fmt.Errorf("commit: %w", err)
				}
				return existing, nil
			}
		}
	}

	if existing, found, err := findEventTx(ctx, tx, params.SessionID, params.Turn, eventType); err != nil {
		return events.Event{}, err
	} else if found {
		if err := tx.Commit(ctx); err != nil {
			return events.Event{}, fmt.Errorf("commit: %w", err)
		}
		return existing, nil
	}

	eventID, err := uuid.NewV7()
	if err != nil {
		return events.Event{}, fmt.Errorf("generate event id: %w", err)
	}
	ev, err := insertEventTx(ctx, tx, eventID, params.SessionID, params.Turn, eventType, payload)
	if err != nil {
		return events.Event{}, err
	}

	// Upsert, not insert: the turn's model responses were already folded into
	// its turn_usage row as they arrived (RecordModelCall). Params.Usage here
	// carries only what was not recorded, so the amounts add.
	tag, err := tx.Exec(ctx, `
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
	`,
		params.SessionID, params.Turn, params.Usage.Model, params.Usage.PromptTokens, params.Usage.CompletionTokens,
		params.Usage.CostUSD, params.Usage.CostEstimated, params.Usage.GenerationID,
		params.Usage.WebSearchRequests, params.Usage.WebSearchCountIncomplete,
	)
	if err != nil {
		return events.Event{}, fmt.Errorf("record turn usage: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return events.Event{}, fmt.Errorf("record turn usage: session %s has no open agent assignment", params.SessionID)
	}

	if err := tx.Commit(ctx); err != nil {
		return events.Event{}, fmt.Errorf("commit: %w", err)
	}

	publish(ctx, s.pub, ev)
	return ev, nil
}

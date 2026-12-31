package session

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/whale-net/everything/whagent_net/events"
)

// responseOutcomePayload is the single accepted assistant answer committed
// for a successful enforced turn. It is generated from the validated JSON,
// never from a raw candidate, so candidate content or commentary cannot leak
// into committed assistant history.
type responseOutcomePayload struct {
	Role            string                  `json:"role"`
	Content         string                  `json:"content"`
	ResponseOutcome *events.ResponseOutcome `json:"response_outcome,omitempty"`
}

// responseTurnEventSpec resolves the one event a turn's terminal response
// outcome is committed under:
//   - accepted: one assistant_message event carrying the validated JSON as
//     its content and the structured outcome as additive metadata; no
//     separate response_outcome answer event is written.
//   - failure: one response_outcome event carrying only the sanitized
//     failure; no assistant answer is written.
func responseTurnEventSpec(outcome events.ResponseOutcome) (eventType string, payload json.RawMessage, err error) {
	if err := outcome.Validate(); err != nil {
		return "", nil, err
	}
	if outcome.IsAccepted() {
		if outcome.Failure != nil {
			return "", nil, fmt.Errorf("response outcome must carry exactly one of accepted_json or failure")
		}
		raw, err := json.Marshal(responseOutcomePayload{
			Role:            "assistant",
			Content:         *outcome.AcceptedJSON,
			ResponseOutcome: &outcome,
		})
		if err != nil {
			return "", nil, fmt.Errorf("marshal accepted response payload: %w", err)
		}
		return events.EventTypeAssistantMessage, raw, nil
	}
	raw, err := outcome.MarshalPayload()
	if err != nil {
		return "", nil, err
	}
	return events.EventTypeResponseOutcome, raw, nil
}

// RecordResponseProgress commits safe correction progress for one attempt
// of turn. It is retry-safe: the same attempt returns the existing event
// rather than appending a duplicate. Progress after a terminal outcome for
// the turn is rejected.
func (s *Store) RecordResponseProgress(ctx context.Context, sessionID uuid.UUID, turn int, progress events.ResponseProgress) (events.Event, error) {
	payload, err := progress.MarshalPayload()
	if err != nil {
		return events.Event{}, err
	}
	progressType := events.ResponseProgressEventType(progress.Attempt)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return events.Event{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := lockSessionTx(ctx, tx, sessionID); err != nil {
		return events.Event{}, err
	}
	if existing, found, err := findEventTx(ctx, tx, sessionID, turn, progressType); err != nil {
		return events.Event{}, err
	} else if found {
		if err := tx.Commit(ctx); err != nil {
			return events.Event{}, fmt.Errorf("commit: %w", err)
		}
		return existing, nil
	}
	for _, terminalType := range []string{events.EventTypeResponseOutcome, events.EventTypeAssistantMessage} {
		if _, found, err := findEventTx(ctx, tx, sessionID, turn, terminalType); err != nil {
			return events.Event{}, err
		} else if found {
			return events.Event{}, fmt.Errorf("turn already has a terminal response outcome")
		}
	}

	eventID, err := uuid.NewV7()
	if err != nil {
		return events.Event{}, fmt.Errorf("generate event id: %w", err)
	}
	ev, err := insertEventTx(ctx, tx, eventID, sessionID, turn, progressType, payload)
	if err != nil {
		return events.Event{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return events.Event{}, fmt.Errorf("commit: %w", err)
	}
	publish(ctx, s.pub, ev)
	return ev, nil
}

// CommitResponseOutcomeParams is CommitResponseOutcome's argument: the
// turn's terminal response outcome plus its usage row, committed atomically
// through CommitTurn's retry-safe path.
type CommitResponseOutcomeParams struct {
	SessionID uuid.UUID
	Turn      int
	Outcome   events.ResponseOutcome
	Usage     TurnUsage
}

// CommitResponseOutcome commits an enforced turn's terminal outcome and
// usage together. Success writes one accepted assistant answer; exhaustion
// writes one sanitized response_outcome failure and no assistant answer.
func (s *Store) CommitResponseOutcome(ctx context.Context, params CommitResponseOutcomeParams) (events.Event, error) {
	outcome := params.Outcome
	return s.CommitTurn(ctx, CommitTurnParams{
		SessionID:       params.SessionID,
		Turn:            params.Turn,
		Usage:           params.Usage,
		ResponseOutcome: &outcome,
	})
}

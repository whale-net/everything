package session

import (
	"context"
	"errors"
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

// errModelCallUsageNotImplemented marks the scaffold stub; the Implementation
// lane replaces it.
var errModelCallUsageNotImplemented = errors.New("record model call usage: not implemented")

// RecordModelCall is the scaffold stub: the real insert lands in the
// Implementation lane.
func (s usageStore) RecordModelCall(ctx context.Context, call ModelCallUsage) error {
	return errModelCallUsageNotImplemented
}

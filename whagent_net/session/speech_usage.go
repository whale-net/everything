package session

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SpeechDirection distinguishes a speech request's cost direction in
// `speech_usage` (LB6, spend outside a turn).
type SpeechDirection string

const (
	SpeechToText SpeechDirection = "speech_to_text"
	TextToSpeech SpeechDirection = "text_to_speech"
)

// SpeechUsage is one `speech_usage` row: an append-only event record for a
// single speech request. CostUSD is nil when the provider has not reported a
// cost (unknown), never an estimate or zero; a reported 0 is stored as 0.
type SpeechUsage struct {
	ID                   uuid.UUID
	SessionID            uuid.UUID
	AgentDefinitionID    uuid.UUID
	PayerIss             string
	PayerSub             string
	Direction            SpeechDirection
	Model                string
	RequestedAt          time.Time
	GenerationID         *string
	CostUSD              *float64
	UnknownCostFlaggedAt *time.Time
}

// SpeechUsageReportRow is one aggregated speech_usage bucket: either a UTC
// period bucket for a direction, or an ungrouped total per direction when
// PeriodStart is empty.
type SpeechUsageReportRow struct {
	PeriodStart         string
	Direction           SpeechDirection
	Requests            int64
	UnknownCostRequests int64
	// KnownCostUSD is nil when no cost in the bucket is known.
	KnownCostUSD *float64
}

// SpeechUsageReport is the grouped rows plus the ungrouped totals per
// direction over the same filter.
type SpeechUsageReport struct {
	Rows   []SpeechUsageReportRow
	Totals []SpeechUsageReportRow
}

// SpeechUsageStore is the `speech_usage` table's repository interface.
type SpeechUsageStore interface {
	// BeginRequest inserts a row before the provider call with a NULL cost,
	// taking agent_definition_id from the session's open session_agent row.
	// Errors when the session has no open agent assignment.
	BeginRequest(ctx context.Context, sessionID uuid.UUID, payer Subject, direction SpeechDirection, model string) (uuid.UUID, error)
	// SettleRequest updates the row with the provider-reported generation id
	// and cost. Never changes requested_at, never overwrites a known cost
	// with NULL.
	SettleRequest(ctx context.Context, id uuid.UUID, generationID *string, costUSD *float64) error
	// DiscardRequest deletes a row for a request the provider is known not
	// to have charged; refuses a row that has a cost.
	DiscardRequest(ctx context.Context, id uuid.UUID) error
	// SpeechReport aggregates speech_usage by UTC period bucket and
	// direction, plus an ungrouped total per direction.
	SpeechReport(ctx context.Context, period UsagePeriod, vis SessionVisibility) (SpeechUsageReport, error)
	// CountStaleUnknown counts NULL-cost rows requested at or before
	// now - olderThan, readable by vis.
	CountStaleUnknown(ctx context.Context, vis SessionVisibility, olderThan time.Duration) (int64, error)
	// FlagStaleUnknown reports each unflagged stale NULL-cost row once and
	// sets unknown_cost_flagged_at. Ignores visibility.
	FlagStaleUnknown(ctx context.Context, olderThan time.Duration, limit int, report func(SpeechUsage) error) (int, error)
}

// speechUsageStore is the Postgres-backed SpeechUsageStore implementation.
type speechUsageStore struct{ pool *pgxpool.Pool }

var _ SpeechUsageStore = speechUsageStore{}

func (s speechUsageStore) BeginRequest(context.Context, uuid.UUID, Subject, SpeechDirection, string) (uuid.UUID, error) {
	return uuid.Nil, fmt.Errorf("speech usage: BeginRequest not implemented")
}

func (s speechUsageStore) SettleRequest(context.Context, uuid.UUID, *string, *float64) error {
	return fmt.Errorf("speech usage: SettleRequest not implemented")
}

func (s speechUsageStore) DiscardRequest(context.Context, uuid.UUID) error {
	return fmt.Errorf("speech usage: DiscardRequest not implemented")
}

func (s speechUsageStore) SpeechReport(context.Context, UsagePeriod, SessionVisibility) (SpeechUsageReport, error) {
	return SpeechUsageReport{}, fmt.Errorf("speech usage: SpeechReport not implemented")
}

func (s speechUsageStore) CountStaleUnknown(context.Context, SessionVisibility, time.Duration) (int64, error) {
	return 0, fmt.Errorf("speech usage: CountStaleUnknown not implemented")
}

func (s speechUsageStore) FlagStaleUnknown(context.Context, time.Duration, int, func(SpeechUsage) error) (int, error) {
	return 0, fmt.Errorf("speech usage: FlagStaleUnknown not implemented")
}

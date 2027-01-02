package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// SpeechUsageCursor is the keyset position for ListUnknownCosts: the last
// (requested_at, id) of the previous page. Nil starts at the oldest record.
type SpeechUsageCursor struct {
	RequestedAt time.Time
	ID          uuid.UUID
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
	// ListUnknownCosts returns NULL-cost rows that have a generation id,
	// oldest first, starting after the cursor when non-nil. Ignores
	// visibility.
	ListUnknownCosts(ctx context.Context, after *SpeechUsageCursor, limit int) ([]SpeechUsage, error)
}

// speechUsageStore is the Postgres-backed SpeechUsageStore implementation.
type speechUsageStore struct{ pool *pgxpool.Pool }

var _ SpeechUsageStore = speechUsageStore{}

// BeginRequest inserts the row before the provider call. agent_definition_id
// comes from the session's open session_agent row, the same source
// RecordTurn uses.
func (s speechUsageStore) BeginRequest(ctx context.Context, sessionID uuid.UUID, payer Subject, direction SpeechDirection, model string) (uuid.UUID, error) {
	id := uuid.New()
	var inserted uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO speech_usage (id, session_id, agent_definition_id, payer_iss, payer_sub, direction, model)
		SELECT $1, $2, sa.agent_definition_id, $3, $4, $5, $6
		FROM session_agent sa
		WHERE sa.session_id = $2 AND sa.valid_to IS NULL
		RETURNING id
	`, id, sessionID, payer.Iss, payer.Sub, string(direction), model).Scan(&inserted)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, fmt.Errorf("begin speech usage: session %s has no open agent assignment", sessionID)
		}
		return uuid.Nil, fmt.Errorf("begin speech usage: %w", err)
	}
	return inserted, nil
}

// SettleRequest records the provider's generation id and cost on the same
// row. COALESCE keeps a known cost and generation id when the caller has
// nothing new (in particular, never overwrites a known cost with NULL).
func (s speechUsageStore) SettleRequest(ctx context.Context, id uuid.UUID, generationID *string, costUSD *float64) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE speech_usage
		SET generation_id = COALESCE($2::text, generation_id),
			cost_usd = COALESCE($3::numeric, cost_usd)
		WHERE id = $1
	`, id, generationID, costUSD)
	if err != nil {
		return fmt.Errorf("settle speech usage: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("settle speech usage: record %s not found", id)
	}
	return nil
}

// DiscardRequest deletes an unpriced row; a row with a known cost is kept.
func (s speechUsageStore) DiscardRequest(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM speech_usage WHERE id = $1 AND cost_usd IS NULL`, id)
	if err != nil {
		return fmt.Errorf("discard speech usage: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var hasCost bool
	err = s.pool.QueryRow(ctx, `SELECT cost_usd IS NOT NULL FROM speech_usage WHERE id = $1`, id).Scan(&hasCost)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("discard speech usage: record %s not found", id)
	}
	if err != nil {
		return fmt.Errorf("discard speech usage: %w", err)
	}
	if hasCost {
		return fmt.Errorf("discard speech usage: record %s has a cost", id)
	}
	return fmt.Errorf("discard speech usage: record %s was not discarded", id)
}

// speechPeriodExpr reuses the UTC bucket definitions from usage_report.go
// against the speech_usage table alias.
func speechPeriodExpr(period UsagePeriod, alias string) (string, bool) {
	e, ok := periodExprs[period]
	if !ok {
		return "", false
	}
	return strings.ReplaceAll(e, "tu.created_at", alias+".requested_at"), true
}

// SpeechReport aggregates speech_usage by UTC period bucket and direction,
// plus an ungrouped total per direction. Empty buckets never appear.
func (s speechUsageStore) SpeechReport(ctx context.Context, period UsagePeriod, vis SessionVisibility) (SpeechUsageReport, error) {
	grouped := period != UsagePeriodNone && period != UsagePeriodAllTime
	bucket := `NULL::text`
	isTotal := `0`
	groupBy := ` GROUP BY su.direction`
	if grouped {
		e, ok := speechPeriodExpr(period, "su")
		if !ok {
			return SpeechUsageReport{}, fmt.Errorf("speech report: invalid period %d", period)
		}
		bucket = e
		isTotal = `GROUPING(` + bucket + `)`
		groupBy = ` GROUP BY GROUPING SETS ((` + bucket + `, su.direction), (su.direction))`
	}

	args := []any{}
	where := sessionVisibilityPredicate("s", &args, vis)
	query := `SELECT ` + bucket + `,
		su.direction,
		COUNT(*)::bigint,
		COUNT(*) FILTER (WHERE su.cost_usd IS NULL)::bigint,
		SUM(su.cost_usd)::float8,
		` + isTotal + `
		FROM speech_usage su
		JOIN sessions s ON s.session_id = su.session_id
		WHERE ` + where + groupBy + `
		ORDER BY 6, 1 DESC NULLS LAST, 2`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return SpeechUsageReport{}, fmt.Errorf("speech report: %w", err)
	}
	defer rows.Close()

	var rep SpeechUsageReport
	for rows.Next() {
		var ps *string
		var dir string
		var requests, unknown int64
		var known *float64
		var total int
		if err := rows.Scan(&ps, &dir, &requests, &unknown, &known, &total); err != nil {
			return SpeechUsageReport{}, fmt.Errorf("speech report: scan: %w", err)
		}
		row := SpeechUsageReportRow{
			Direction:           SpeechDirection(dir),
			Requests:            requests,
			UnknownCostRequests: unknown,
			KnownCostUSD:        known,
		}
		if ps != nil {
			row.PeriodStart = *ps
		}
		if !grouped {
			rep.Totals = append(rep.Totals, row)
			rep.Rows = append(rep.Rows, row)
			continue
		}
		if total == 1 {
			rep.Totals = append(rep.Totals, row)
		} else {
			rep.Rows = append(rep.Rows, row)
		}
	}
	if err := rows.Err(); err != nil {
		return SpeechUsageReport{}, fmt.Errorf("speech report: %w", err)
	}
	return rep, nil
}

// CountStaleUnknown counts readable NULL-cost rows at or before now - olderThan.
func (s speechUsageStore) CountStaleUnknown(ctx context.Context, vis SessionVisibility, olderThan time.Duration) (int64, error) {
	args := []any{olderThan.Microseconds()}
	where := sessionVisibilityPredicate("s", &args, vis)
	query := `SELECT COUNT(*)::bigint
		FROM speech_usage su
		JOIN sessions s ON s.session_id = su.session_id
		WHERE su.cost_usd IS NULL
		  AND su.requested_at <= NOW() - ($1::bigint * INTERVAL '1 microsecond')
		  AND ` + where
	var n int64
	if err := s.pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count stale speech usage: %w", err)
	}
	return n, nil
}

// FlagStaleUnknown reports each unflagged stale NULL-cost row once and marks
// it flagged, in one transaction. Rows are locked FOR UPDATE SKIP LOCKED so
// concurrent callers do not report the same row.
func (s speechUsageStore) FlagStaleUnknown(ctx context.Context, olderThan time.Duration, limit int, report func(SpeechUsage) error) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("flag stale speech usage: %w", err)
	}
	defer tx.Rollback(ctx)

	query := `SELECT id, session_id, agent_definition_id, payer_iss, payer_sub, direction, model, requested_at, generation_id, cost_usd, unknown_cost_flagged_at
		FROM speech_usage
		WHERE cost_usd IS NULL AND unknown_cost_flagged_at IS NULL
		  AND requested_at <= NOW() - ($1::bigint * INTERVAL '1 microsecond')
		ORDER BY requested_at, id
		FOR UPDATE SKIP LOCKED`
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := tx.Query(ctx, query, olderThan.Microseconds())
	if err != nil {
		return 0, fmt.Errorf("flag stale speech usage: %w", err)
	}
	var stale []SpeechUsage
	for rows.Next() {
		var u SpeechUsage
		var dir string
		if err := rows.Scan(&u.ID, &u.SessionID, &u.AgentDefinitionID, &u.PayerIss, &u.PayerSub, &dir, &u.Model, &u.RequestedAt, &u.GenerationID, &u.CostUSD, &u.UnknownCostFlaggedAt); err != nil {
			rows.Close()
			return 0, fmt.Errorf("flag stale speech usage: scan: %w", err)
		}
		u.Direction = SpeechDirection(dir)
		stale = append(stale, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("flag stale speech usage: %w", err)
	}

	flagged := 0
	for _, u := range stale {
		if err := report(u); err != nil {
			return 0, fmt.Errorf("flag stale speech usage: report %s: %w", u.ID, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE speech_usage SET unknown_cost_flagged_at = NOW() WHERE id = $1`, u.ID); err != nil {
			return 0, fmt.Errorf("flag stale speech usage: mark %s: %w", u.ID, err)
		}
		flagged++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("flag stale speech usage: commit: %w", err)
	}
	return flagged, nil
}

// ListUnknownCosts returns up to limit NULL-cost rows that carry a generation
// id, ordered oldest first, after the given cursor. Visibility is ignored:
// cost fill is a system job across every session.
func (s speechUsageStore) ListUnknownCosts(ctx context.Context, after *SpeechUsageCursor, limit int) ([]SpeechUsage, error) {
	args := []any{}
	query := `SELECT id, session_id, agent_definition_id, payer_iss, payer_sub, direction, model, requested_at, generation_id, cost_usd, unknown_cost_flagged_at
		FROM speech_usage
		WHERE cost_usd IS NULL AND generation_id IS NOT NULL AND generation_id <> ''`
	if after != nil {
		args = append(args, after.RequestedAt, after.ID)
		query += fmt.Sprintf(" AND (requested_at, id) > ($%d, $%d)", len(args)-1, len(args))
	}
	query += ` ORDER BY requested_at, id`
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list unknown speech usage: %w", err)
	}
	defer rows.Close()

	var out []SpeechUsage
	for rows.Next() {
		var u SpeechUsage
		var dir string
		if err := rows.Scan(&u.ID, &u.SessionID, &u.AgentDefinitionID, &u.PayerIss, &u.PayerSub, &dir, &u.Model, &u.RequestedAt, &u.GenerationID, &u.CostUSD, &u.UnknownCostFlaggedAt); err != nil {
			return nil, fmt.Errorf("list unknown speech usage: scan: %w", err)
		}
		u.Direction = SpeechDirection(dir)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list unknown speech usage: %w", err)
	}
	return out, nil
}

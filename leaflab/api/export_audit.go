package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ExportAuditEntry mirrors a row in leaflab_export_audit. Unknown fields are
// left nil and stored as SQL NULL. Raw credentials are never represented here.
type ExportAuditEntry struct {
	ID            *string
	RequestedAt   *time.Time
	UserID        *int64
	OIDCSub       *string
	CredentialID  *string
	SelectionJSON json.RawMessage
	RangeStart    *time.Time
	RangeEnd      *time.Time
	TimeZone      *string
	Format        *string
	RowCount      *int64
	Outcome       string
	ErrorCode     *string
}

const insertExportAuditSQL = `
	INSERT INTO leaflab_export_audit (
		id,
		requested_at,
		user_id,
		oidc_sub,
		credential_id,
		selection_json,
		range_start,
		range_end,
		time_zone,
		format,
		row_count,
		outcome,
		error_code
	) VALUES (
		COALESCE($1::uuid, gen_random_uuid()),
		COALESCE($2::timestamptz, NOW()),
		$3,
		$4,
		$5::uuid,
		$6::jsonb,
		$7,
		$8,
		$9,
		$10,
		$11,
		$12,
		$13
	)
	ON CONFLICT (id) DO NOTHING
`

func nullableString(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

func nullableJSON(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	return []byte(trimmed)
}

func exportAuditInsertArgs(entry ExportAuditEntry) ([]any, error) {
	if strings.TrimSpace(entry.Outcome) == "" {
		return nil, errors.New("record export audit: outcome is required")
	}
	return []any{
		nullableString(entry.ID),
		entry.RequestedAt,
		entry.UserID,
		nullableString(entry.OIDCSub),
		nullableString(entry.CredentialID),
		nullableJSON(entry.SelectionJSON),
		entry.RangeStart,
		entry.RangeEnd,
		nullableString(entry.TimeZone),
		nullableString(entry.Format),
		entry.RowCount,
		entry.Outcome,
		nullableString(entry.ErrorCode),
	}, nil
}

// RecordExportAudit inserts one export audit record into leaflab_export_audit.
// Retrying with the same non-empty ID is a no-op; unknown fields are stored as NULL.
func (r *Repository) RecordExportAudit(ctx context.Context, entry ExportAuditEntry) error {
	args, err := exportAuditInsertArgs(entry)
	if err != nil {
		return err
	}
	if _, err := r.db.Exec(ctx, insertExportAuditSQL, args...); err != nil {
		return fmt.Errorf("record export audit: %w", err)
	}
	return nil
}

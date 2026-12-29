package main

import (
	"context"
	"encoding/json"
	"errors"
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

// RecordExportAudit inserts one export audit record into leaflab_export_audit.
func (r *Repository) RecordExportAudit(ctx context.Context, entry ExportAuditEntry) error {
	_ = ctx
	_ = entry
	return errors.New("RecordExportAudit: not implemented")
}

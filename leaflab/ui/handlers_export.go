package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	exportAuditTimeout      = 5 * time.Second
	exportRetryAfterSeconds = "5"
)

// allowedExportOrigins restricts /api/v1/export strictly to named and
// self-serve credentials; agent (sign_in) and empty origins are refused.
var allowedExportOrigins = []string{
	apitoken.OriginNamed,
	apitoken.OriginSelfServe,
}

type exportReadingsClient interface {
	ExportReadings(ctx context.Context, req *leaflabapipb.ExportReadingsRequest) (leaflabapipb.LeafLabAPI_ExportReadingsClient, error)
}

type exportTokenExchanger interface {
	Exchange(ctx context.Context, subject string) (string, *grpcauth.Claims, error)
}

// exportAuditEntry mirrors leaflab_export_audit (see leaflab/api/export_audit.go).
// Unknown fields are left nil and stored as SQL NULL. Raw credentials are never stored.
type exportAuditEntry struct {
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

type exportAuditRecorder interface {
	RecordExportAudit(ctx context.Context, entry exportAuditEntry) error
}

type pgExportAuditRecorder struct {
	pool *pgxpool.Pool
}

func (r pgExportAuditRecorder) RecordExportAudit(ctx context.Context, entry exportAuditEntry) error {
	return nil
}

// handleExport serves GET /api/v1/export as a bearer-authenticated streaming download.
func (app *App) handleExport(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

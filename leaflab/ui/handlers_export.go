package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	exportAuditTimeout      = 5 * time.Second
	exportRetryAfterSeconds = "5"
)

// allowedExportOrigins restricts /api/v1/export strictly to named, tokens-page and
// self-serve credentials; agent (sign_in) and empty origins are refused.
var allowedExportOrigins = []string{
	apitoken.OriginNamed,
	apitoken.OriginSelfServe,
	apitoken.OriginTokensPage,
}

var exportPeriodMap = map[string]leaflabapipb.CalendarPeriod{
	"today":      leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
	"yesterday":  leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_YESTERDAY,
	"this_week":  leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_THIS_WEEK,
	"last_week":  leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_LAST_WEEK,
	"this_month": leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_THIS_MONTH,
	"last_month": leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_LAST_MONTH,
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

func nullableAuditString(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

func nullableAuditJSON(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	return []byte(trimmed)
}

type pgExportAuditRecorder struct {
	pool *pgxpool.Pool
}

func (r pgExportAuditRecorder) RecordExportAudit(ctx context.Context, entry exportAuditEntry) error {
	if r.pool == nil {
		return nil
	}
	if strings.TrimSpace(entry.Outcome) == "" {
		return errors.New("record export audit: outcome is required")
	}
	_, err := r.pool.Exec(ctx, insertExportAuditSQL,
		nullableAuditString(entry.ID),
		entry.RequestedAt,
		entry.UserID,
		nullableAuditString(entry.OIDCSub),
		nullableAuditString(entry.CredentialID),
		nullableAuditJSON(entry.SelectionJSON),
		entry.RangeStart,
		entry.RangeEnd,
		nullableAuditString(entry.TimeZone),
		nullableAuditString(entry.Format),
		entry.RowCount,
		entry.Outcome,
		nullableAuditString(entry.ErrorCode),
	)
	if err != nil {
		return fmt.Errorf("record export audit: %w", err)
	}
	return nil
}

func (app *App) exportClient() exportReadingsClient {
	if app.exportClientOverride != nil {
		return app.exportClientOverride
	}
	if app.api != nil {
		return app.api
	}
	return nil
}

func (app *App) exportAuditRecorder() exportAuditRecorder {
	if app.exportAudit != nil {
		return app.exportAudit
	}
	if app.pool != nil {
		return pgExportAuditRecorder{pool: app.pool}
	}
	return nil
}

func (app *App) recordExportAuditSafe(ctx context.Context, entry exportAuditEntry) {
	rec := app.exportAuditRecorder()
	if rec == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), exportAuditTimeout)
	defer cancel()
	if err := rec.RecordExportAudit(auditCtx, entry); err != nil {
		app.log().Error("record export audit failed", "error", err, "outcome", entry.Outcome)
	}
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func parseExportIDList(values []string, paramName string) ([]int64, error) {
	var ids []int64
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				return nil, fmt.Errorf("invalid %s value %q", paramName, part)
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func parseExportStringList(values []string) []string {
	var out []string
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			out = append(out, part)
		}
	}
	return out
}

func parseExportTimestamp(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(unix, 0).UTC(), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q (expected RFC3339 or Unix seconds)", raw)
}

func marshalExportFilterSelection(filter *leaflabapipb.ReadingFilter, includeShared bool) json.RawMessage {
	if filter == nil {
		return nil
	}
	if len(filter.SensorIds) == 0 && len(filter.RegionIds) == 0 && len(filter.BoardIds) == 0 && len(filter.SensorTypes) == 0 {
		return nil
	}
	payload := struct {
		SensorIDs     []int64  `json:"sensor_ids,omitempty"`
		RegionIDs     []int64  `json:"region_ids,omitempty"`
		BoardIDs      []int64  `json:"board_ids,omitempty"`
		SensorTypes   []string `json:"sensor_types,omitempty"`
		IncludeShared bool     `json:"include_shared,omitempty"`
	}{
		SensorIDs:     filter.SensorIds,
		RegionIDs:     filter.RegionIds,
		BoardIDs:      filter.BoardIds,
		SensorTypes:   filter.SensorTypes,
		IncludeShared: includeShared,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return b
}

func parseExportRequest(r *http.Request, audit *exportAuditEntry) (*leaflabapipb.ExportReadingsRequest, error) {
	q := r.URL.Query()

	rawFormat := strings.ToLower(strings.TrimSpace(q.Get("format")))
	var format leaflabapipb.ExportFormat
	switch rawFormat {
	case "csv":
		format = leaflabapipb.ExportFormat_EXPORT_FORMAT_CSV
		audit.Format = strPtr("csv")
	case "parquet":
		format = leaflabapipb.ExportFormat_EXPORT_FORMAT_PARQUET
		audit.Format = strPtr("parquet")
	default:
		if rawFormat != "" {
			audit.Format = strPtr(rawFormat)
		}
		return nil, errors.New("format query parameter must be 'csv' or 'parquet'")
	}

	sensorIDs, err := parseExportIDList(q["sensor_id"], "sensor_id")
	if err != nil {
		return nil, err
	}
	regionIDs, err := parseExportIDList(q["region_id"], "region_id")
	if err != nil {
		return nil, err
	}
	boardIDs, err := parseExportIDList(q["board_id"], "board_id")
	if err != nil {
		return nil, err
	}
	sensorTypes := parseExportStringList(q["sensor_type"])
	includeShared, err := parseExportIncludeShared(q)
	if err != nil {
		return nil, err
	}
	filter := &leaflabapipb.ReadingFilter{
		SensorIds:   sensorIDs,
		RegionIds:   regionIDs,
		BoardIds:    boardIDs,
		SensorTypes: sensorTypes,
	}
	audit.SelectionJSON = marshalExportFilterSelection(filter, includeShared)
	if len(sensorIDs) == 0 && len(regionIDs) == 0 && len(boardIDs) == 0 && len(sensorTypes) == 0 {
		return nil, errors.New("at least one filter (sensor_id, region_id, board_id, or sensor_type) is required")
	}

	timeZone := strings.TrimSpace(q.Get("time_zone"))
	if timeZone != "" {
		audit.TimeZone = strPtr(timeZone)
	}

	periodRaw := strings.ToLower(strings.TrimSpace(q.Get("period")))
	fromRaw := strings.TrimSpace(q.Get("from"))
	toRaw := strings.TrimSpace(q.Get("to"))

	hasPeriod := periodRaw != ""
	hasBounds := fromRaw != "" || toRaw != ""
	if hasPeriod && hasBounds {
		return nil, errors.New("period cannot be combined with from or to")
	}
	if !hasPeriod && (fromRaw == "" || toRaw == "") {
		return nil, errors.New("either period or both from and to are required")
	}

	req := &leaflabapipb.ExportReadingsRequest{
		Filter:        filter,
		TimeZone:      timeZone,
		Format:        format,
		IncludeShared: includeShared,
	}
	if hasPeriod {
		period, ok := exportPeriodMap[periodRaw]
		if !ok {
			return nil, fmt.Errorf("unknown period %q", periodRaw)
		}
		req.Period = period
		return req, nil
	}

	from, err := parseExportTimestamp(fromRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid from: %w", err)
	}
	to, err := parseExportTimestamp(toRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid to: %w", err)
	}
	audit.RangeStart = &from
	audit.RangeEnd = &to
	if !to.After(from) {
		return nil, errors.New("to must be after from")
	}
	req.From = timestamppb.New(from)
	req.To = timestamppb.New(to)
	return req, nil
}

// parseExportIncludeShared reads the include-shared opt-in ("true" or "1").
func parseExportIncludeShared(q url.Values) (bool, error) {
	raw := strings.ToLower(strings.TrimSpace(q.Get("include-shared")))
	switch raw {
	case "", "false", "0":
		return false, nil
	case "true", "1":
		return true, nil
	default:
		return false, errors.New("include-shared query parameter must be 'true' or 'false'")
	}
}

func exportResponseMeta(format leaflabapipb.ExportFormat) (contentType, filename string) {
	switch format {
	case leaflabapipb.ExportFormat_EXPORT_FORMAT_PARQUET:
		return "application/vnd.apache.parquet", "leaflab-export.parquet"
	default:
		return "text/csv", "leaflab-export.csv"
	}
}

func writeExportGRPCError(w http.ResponseWriter, err error) (outcome, errorCode string) {
	st, ok := status.FromError(err)
	if !ok {
		http.Error(w, "export failed", http.StatusBadGateway)
		return "error", codes.Unknown.String()
	}
	code := st.Code()
	switch code {
	case codes.ResourceExhausted:
		w.Header().Set("Retry-After", exportRetryAfterSeconds)
		http.Error(w, st.Message(), http.StatusTooManyRequests)
		return "resource_exhausted", code.String()
	case codes.InvalidArgument:
		http.Error(w, st.Message(), http.StatusBadRequest)
		return "invalid", code.String()
	case codes.NotFound:
		http.Error(w, st.Message(), http.StatusNotFound)
		return "invalid", code.String()
	case codes.Unauthenticated:
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, st.Message(), http.StatusUnauthorized)
		return "unauthenticated", code.String()
	case codes.PermissionDenied:
		http.Error(w, st.Message(), http.StatusForbidden)
		return "forbidden", code.String()
	default:
		http.Error(w, "export failed", http.StatusBadGateway)
		return "error", code.String()
	}
}

// handleExport serves GET /api/v1/export as a bearer-authenticated streaming download.
// It sits outside browser session middleware: only Authorization: Bearer tokens
// with origin "named" or "self_serve" are accepted, exchanged for a read-only
// grant-client JWT via grantflow, and streamed directly from leaflab-api.
func (app *App) handleExport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	audit := exportAuditEntry{
		RequestedAt: &now,
		Outcome:     "error",
	}

	raw, err := apitoken.ExtractBearerFromHeader(r)
	if err != nil {
		code := "missing_authorization"
		if errors.Is(err, apitoken.ErrQueryTokenRejected) {
			code = "query_token_rejected"
		}
		audit.Outcome = "unauthenticated"
		audit.ErrorCode = strPtr(code)
		app.recordExportAuditSafe(r.Context(), audit)
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if app.apiTokens == nil {
		audit.Outcome = "error"
		audit.ErrorCode = strPtr("token_store_unavailable")
		app.recordExportAuditSafe(r.Context(), audit)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}

	identity, cred, err := apitoken.VerifyWithOrigin(r.Context(), app.apiTokens, raw, allowedExportOrigins)
	if err != nil {
		if errors.Is(err, apitoken.ErrWrongOrigin) {
			audit.Outcome = "forbidden"
			audit.ErrorCode = strPtr("wrong_origin")
			app.recordExportAuditSafe(r.Context(), audit)
			http.Error(w, "credential origin not allowed for export", http.StatusForbidden)
			return
		}
		audit.Outcome = "unauthenticated"
		audit.ErrorCode = strPtr("invalid_credential")
		app.recordExportAuditSafe(r.Context(), audit)
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "invalid bearer credential", http.StatusUnauthorized)
		return
	}
	credID := cred.ID.String()
	audit.CredentialID = &credID
	audit.OIDCSub = &identity

	req, err := parseExportRequest(r, &audit)
	if err != nil {
		audit.Outcome = "invalid"
		audit.ErrorCode = strPtr("invalid_argument")
		app.recordExportAuditSafe(r.Context(), audit)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if app.exportExchanger == nil {
		audit.Outcome = "error"
		audit.ErrorCode = strPtr("grant_exchanger_unavailable")
		app.recordExportAuditSafe(r.Context(), audit)
		msg := "export auth exchange unavailable"
		if app.grantsUnavailable {
			msg = apitoken.ExportAccessUnavailableMsg
		}
		http.Error(w, msg, http.StatusServiceUnavailable)
		return
	}
	accessToken, _, err := app.exportExchanger.Exchange(r.Context(), identity)
	if err != nil {
		app.log().Warn("export grant exchange failed", "credential_id", credID, "err", apitoken.RedactToken(err.Error()))
		audit.Outcome = "unauthenticated"
		audit.ErrorCode = strPtr("grant_exchange_failed")
		app.recordExportAuditSafe(r.Context(), audit)
		w.Header().Set("WWW-Authenticate", "Bearer")
		msg := "unable to exchange credential for export token"
		if apitoken.NeedsConsent(err) {
			msg = apitoken.ExportConsentRequiredMsg
		}
		http.Error(w, msg, http.StatusUnauthorized)
		return
	}

	client := app.exportClient()
	if client == nil {
		audit.Outcome = "error"
		audit.ErrorCode = strPtr("api_client_unavailable")
		app.recordExportAuditSafe(r.Context(), audit)
		http.Error(w, "export backend unavailable", http.StatusServiceUnavailable)
		return
	}

	callCtx := grpcauth.WithUserToken(r.Context(), accessToken)
	stream, err := client.ExportReadings(callCtx, req)
	if err != nil {
		outcome, code := writeExportGRPCError(w, err)
		audit.Outcome = outcome
		audit.ErrorCode = strPtr(code)
		app.recordExportAuditSafe(r.Context(), audit)
		return
	}

	first, err := stream.Recv()
	if err != nil && !errors.Is(err, io.EOF) {
		outcome, code := writeExportGRPCError(w, err)
		audit.Outcome = outcome
		audit.ErrorCode = strPtr(code)
		app.recordExportAuditSafe(r.Context(), audit)
		return
	}

	contentType, filename := exportResponseMeta(req.Format)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	if first != nil {
		if first.Start != nil && first.Start.IsValid() {
			w.Header().Set("X-Export-Range-Start", first.Start.AsTime().UTC().Format(time.RFC3339))
		}
		if first.End != nil && first.End.IsValid() {
			w.Header().Set("X-Export-Range-End", first.End.AsTime().UTC().Format(time.RFC3339))
		}
		if first.Zone != "" {
			w.Header().Set("X-Export-Time-Zone", first.Zone)
		}
		if first.SharedLeftOut {
			w.Header().Set("X-Export-Shared-Left-Out", "true")
		}
	}
	w.WriteHeader(http.StatusOK)

	if errors.Is(err, io.EOF) {
		return
	}

	flusher, canFlush := w.(http.Flusher)
	if payload := first.GetPayload(); len(payload) > 0 {
		if _, writeErr := w.Write(payload); writeErr != nil {
			app.log().Error("export stream write failed", "credential_id", credID, "err", writeErr)
			panic(http.ErrAbortHandler)
		}
		if canFlush {
			flusher.Flush()
		}
	}

	for {
		chunk, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			return
		}
		if recvErr != nil {
			// Abort after headers are sent so clients never treat a truncated
			// download as a clean EOF.
			app.log().Error("export stream aborted mid-transfer", "credential_id", credID, "err", apitoken.RedactToken(recvErr.Error()))
			panic(http.ErrAbortHandler)
		}
		if payload := chunk.GetPayload(); len(payload) > 0 {
			if _, writeErr := w.Write(payload); writeErr != nil {
				app.log().Error("export stream write failed", "credential_id", credID, "err", writeErr)
				panic(http.ErrAbortHandler)
			}
			if canFlush {
				flusher.Flush()
			}
		}
	}
}

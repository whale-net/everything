package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

type fakeExportCredStore struct {
	identity string
	cred     auth.Credential
	err      error
}

func (f *fakeExportCredStore) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, errors.New("unused")
}

func (f *fakeExportCredStore) MintNamed(context.Context, string, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, errors.New("unused")
}

func (f *fakeExportCredStore) Verify(_ context.Context, _ string) (string, auth.Credential, error) {
	if f.err != nil {
		return "", auth.Credential{}, f.err
	}
	return f.identity, f.cred, nil
}

func (f *fakeExportCredStore) List(context.Context, string) ([]auth.Credential, error) {
	return nil, nil
}

func (f *fakeExportCredStore) Revoke(context.Context, uuid.UUID, string) error {
	return nil
}

type fakeExportExchanger struct {
	token   string
	err     error
	lastSub string
}

func (f *fakeExportExchanger) Exchange(_ context.Context, subject string) (string, *grpcauth.Claims, error) {
	f.lastSub = subject
	if f.err != nil {
		return "", nil, f.err
	}
	return f.token, &grpcauth.Claims{Subject: subject}, nil
}

type fakeExportAuditRecorder struct {
	entries []exportAuditEntry
}

func (f *fakeExportAuditRecorder) RecordExportAudit(_ context.Context, entry exportAuditEntry) error {
	f.entries = append(f.entries, entry)
	return nil
}

type fakeExportStream struct {
	grpc.ClientStream
	chunks []*leaflabapipb.ExportReadingsChunk
	idx    int
	err    error
}

func (f *fakeExportStream) Recv() (*leaflabapipb.ExportReadingsChunk, error) {
	if f.idx < len(f.chunks) {
		c := f.chunks[f.idx]
		f.idx++
		return c, nil
	}
	if f.err != nil {
		return nil, f.err
	}
	return nil, io.EOF
}

type fakeExportClient struct {
	stream leaflabapipb.LeafLabAPI_ExportReadingsClient
	err    error
	gotReq *leaflabapipb.ExportReadingsRequest
	gotCtx context.Context
}

func (f *fakeExportClient) ExportReadings(ctx context.Context, req *leaflabapipb.ExportReadingsRequest) (leaflabapipb.LeafLabAPI_ExportReadingsClient, error) {
	f.gotReq = req
	f.gotCtx = ctx
	if f.err != nil {
		return nil, f.err
	}
	return f.stream, nil
}

func newExportTestApp(t *testing.T, store auth.NamedCredentialStore, exchanger exportTokenExchanger, client exportReadingsClient, audit *fakeExportAuditRecorder) (*App, *http.ServeMux) {
	t.Helper()
	authenticator, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeOIDC,
		SessionSecret: "test-secret",
		SessionName:   "leaflab-ui-test",
	})
	if err != nil {
		// AuthModeOIDC requires an issuer in NewAuthenticator; AuthModeNone still
		// lets us verify setupRoutes registers /api/v1/export directly.
		authenticator, err = htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
			Mode:          htmxauth.AuthModeNone,
			SessionSecret: "test-secret",
			SessionName:   "leaflab-ui-test",
		})
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
	}
	app := &App{
		config:               &Config{AuthMode: "none"},
		auth:                 authenticator,
		apiTokens:            store,
		exportExchanger:      exchanger,
		exportClientOverride: client,
		exportAudit:          audit,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return app, mux
}

func TestHandleExport_AuthAndOriginRules(t *testing.T) {
	const rawSecret = "ll_super_secret_raw_token_value"
	credID := uuid.New()

	tests := []struct {
		name       string
		target     string
		authHeader string
		store      *fakeExportCredStore
		wantStatus int
		wantCode   string
	}{
		{
			name:       "missing authorization header",
			target:     "/api/v1/export?format=csv&sensor_id=1&period=today",
			store:      &fakeExportCredStore{},
			wantStatus: http.StatusUnauthorized,
			wantCode:   "missing_authorization",
		},
		{
			name:       "url credential rejected even with bearer header",
			target:     "/api/v1/export?format=csv&sensor_id=1&period=today&token=" + rawSecret,
			authHeader: "Bearer " + rawSecret,
			store: &fakeExportCredStore{
				identity: "sub-1",
				cred:     auth.Credential{ID: credID, Origin: apitoken.OriginNamed},
			},
			wantStatus: http.StatusUnauthorized,
			wantCode:   "query_token_rejected",
		},
		{
			name:       "invalid credential refused",
			target:     "/api/v1/export?format=csv&sensor_id=1&period=today",
			authHeader: "Bearer " + rawSecret,
			store:      &fakeExportCredStore{err: errors.New("not found")},
			wantStatus: http.StatusUnauthorized,
			wantCode:   "invalid_credential",
		},
		{
			name:       "missing origin refused",
			target:     "/api/v1/export?format=csv&sensor_id=1&period=today",
			authHeader: "Bearer " + rawSecret,
			store: &fakeExportCredStore{
				identity: "sub-1",
				cred:     auth.Credential{ID: credID, Origin: ""},
			},
			wantStatus: http.StatusForbidden,
			wantCode:   "wrong_origin",
		},
		{
			name:       "agent sign_in origin refused",
			target:     "/api/v1/export?format=csv&sensor_id=1&period=today",
			authHeader: "Bearer " + rawSecret,
			store: &fakeExportCredStore{
				identity: "sub-1",
				cred:     auth.Credential{ID: credID, Origin: apitoken.OriginSignIn},
			},
			wantStatus: http.StatusForbidden,
			wantCode:   "wrong_origin",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			audit := &fakeExportAuditRecorder{}
			_, mux := newExportTestApp(t, tc.store, &fakeExportExchanger{token: "grant-jwt"}, &fakeExportClient{}, audit)

			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%q", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), rawSecret) {
				t.Fatalf("response body leaked raw credential")
			}
			if len(audit.entries) != 1 {
				t.Fatalf("audit entries = %d, want 1", len(audit.entries))
			}
			got := audit.entries[0]
			if got.ErrorCode == nil || *got.ErrorCode != tc.wantCode {
				t.Fatalf("audit ErrorCode = %v, want %q", got.ErrorCode, tc.wantCode)
			}
			if got.CredentialID != nil || got.OIDCSub != nil {
				t.Fatalf("expected unknown credential/subject to remain nil, got cred=%v sub=%v", got.CredentialID, got.OIDCSub)
			}
			if strings.Contains(string(got.SelectionJSON), rawSecret) {
				t.Fatalf("audit SelectionJSON leaked raw credential")
			}
		})
	}
}

func TestHandleExport_StreamsCSVAndParquetWithGrantJWT(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		origin          string
		query           string
		wantContentType string
		wantDisposition string
		wantBody        string
	}{
		{
			name:            "named credential CSV stream",
			origin:          apitoken.OriginNamed,
			query:           "format=csv&sensor_id=10,20&from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z&time_zone=America/New_York",
			wantContentType: "text/csv",
			wantDisposition: `attachment; filename="leaflab-export.csv"`,
			wantBody:        "recorded_at,value\n2026-12-01T00:00:00Z,21.5\n",
		},
		{
			name:            "self_serve credential Parquet stream",
			origin:          apitoken.OriginSelfServe,
			query:           "format=parquet&board_id=3&period=yesterday",
			wantContentType: "application/vnd.apache.parquet",
			wantDisposition: `attachment; filename="leaflab-export.parquet"`,
			wantBody:        "PAR1chunk1chunk2PAR1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			credID := uuid.New()
			store := &fakeExportCredStore{
				identity: "user-sub-42",
				cred:     auth.Credential{ID: credID, Origin: tc.origin},
			}
			exchanger := &fakeExportExchanger{token: "readonly-grant-jwt"}
			part1 := tc.wantBody[:len(tc.wantBody)/2]
			part2 := tc.wantBody[len(tc.wantBody)/2:]
			client := &fakeExportClient{
				stream: &fakeExportStream{
					chunks: []*leaflabapipb.ExportReadingsChunk{
						{
							Start:   timestamppb.New(start),
							End:     timestamppb.New(end),
							Zone:    "America/New_York",
							Payload: []byte(part1),
						},
						{
							Payload: []byte(part2),
						},
					},
				},
			}
			audit := &fakeExportAuditRecorder{}
			_, mux := newExportTestApp(t, store, exchanger, client, audit)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/export?"+tc.query, nil)
			req.Header.Set("Authorization", "Bearer ll_valid_token")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%q", rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Content-Type") != tc.wantContentType {
				t.Errorf("Content-Type = %q, want %q", rec.Header().Get("Content-Type"), tc.wantContentType)
			}
			if rec.Header().Get("Content-Disposition") != tc.wantDisposition {
				t.Errorf("Content-Disposition = %q, want %q", rec.Header().Get("Content-Disposition"), tc.wantDisposition)
			}
			if rec.Header().Get("X-Export-Range-Start") != "2026-12-01T00:00:00Z" {
				t.Errorf("X-Export-Range-Start = %q, want 2026-12-01T00:00:00Z", rec.Header().Get("X-Export-Range-Start"))
			}
			if rec.Header().Get("X-Export-Range-End") != "2026-12-02T00:00:00Z" {
				t.Errorf("X-Export-Range-End = %q, want 2026-12-02T00:00:00Z", rec.Header().Get("X-Export-Range-End"))
			}
			if rec.Header().Get("X-Export-Time-Zone") != "America/New_York" {
				t.Errorf("X-Export-Time-Zone = %q, want America/New_York", rec.Header().Get("X-Export-Time-Zone"))
			}
			if rec.Body.String() != tc.wantBody {
				t.Errorf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
			if exchanger.lastSub != "user-sub-42" {
				t.Errorf("exchanger subject = %q, want user-sub-42", exchanger.lastSub)
			}
			if client.gotCtx == nil || client.gotCtx == req.Context() {
				t.Errorf("expected ExportReadings call context to carry exchanged user token via grpcauth.WithUserToken")
			}
		})
	}
}

func TestHandleExport_GRPCErrorMapping(t *testing.T) {
	tests := []struct {
		name           string
		grpcErr        error
		wantStatus     int
		wantRetryAfter string
	}{
		{
			name:           "ResourceExhausted maps to 429 with Retry-After",
			grpcErr:        status.Error(codes.ResourceExhausted, "too many exports"),
			wantStatus:     http.StatusTooManyRequests,
			wantRetryAfter: exportRetryAfterSeconds,
		},
		{
			name:       "InvalidArgument maps to 400",
			grpcErr:    status.Error(codes.InvalidArgument, "bad range"),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "NotFound maps to 404",
			grpcErr:    status.Error(codes.NotFound, "sensor not found"),
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeExportCredStore{
				identity: "user-sub-1",
				cred:     auth.Credential{ID: uuid.New(), Origin: apitoken.OriginNamed},
			}
			client := &fakeExportClient{
				stream: &fakeExportStream{err: tc.grpcErr},
			}
			audit := &fakeExportAuditRecorder{}
			_, mux := newExportTestApp(t, store, &fakeExportExchanger{token: "grant-jwt"}, client, audit)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/export?format=csv&sensor_id=99&period=today", nil)
			req.Header.Set("Authorization", "Bearer ll_valid_token")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%q", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantRetryAfter != "" && rec.Header().Get("Retry-After") != tc.wantRetryAfter {
				t.Fatalf("Retry-After = %q, want %q", rec.Header().Get("Retry-After"), tc.wantRetryAfter)
			}
			if len(audit.entries) != 1 {
				t.Fatalf("audit entries = %d, want 1", len(audit.entries))
			}
		})
	}
}

func TestHandleExport_InvalidParamsRecordedInAudit(t *testing.T) {
	credID := uuid.New()
	store := &fakeExportCredStore{
		identity: "user-sub-1",
		cred:     auth.Credential{ID: credID, Origin: apitoken.OriginNamed},
	}
	audit := &fakeExportAuditRecorder{}
	_, mux := newExportTestApp(t, store, &fakeExportExchanger{token: "grant-jwt"}, &fakeExportClient{}, audit)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/export?format=csv&period=today", nil)
	req.Header.Set("Authorization", "Bearer ll_valid_token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%q", rec.Code, rec.Body.String())
	}
	if len(audit.entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(audit.entries))
	}
	entry := audit.entries[0]
	if entry.Outcome != "invalid" {
		t.Errorf("Outcome = %q, want invalid", entry.Outcome)
	}
	if entry.Format == nil || *entry.Format != "csv" {
		t.Errorf("Format = %v, want csv", entry.Format)
	}
	if entry.CredentialID == nil || *entry.CredentialID != credID.String() {
		t.Errorf("CredentialID = %v, want %s", entry.CredentialID, credID.String())
	}
}

func TestHandleExport_MidStreamErrorAbortsResponse(t *testing.T) {
	store := &fakeExportCredStore{
		identity: "user-sub-1",
		cred:     auth.Credential{ID: uuid.New(), Origin: apitoken.OriginNamed},
	}
	client := &fakeExportClient{
		stream: &fakeExportStream{
			chunks: []*leaflabapipb.ExportReadingsChunk{
				{
					Start:   timestamppb.New(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
					End:     timestamppb.New(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)),
					Zone:    "UTC",
					Payload: []byte("header\n"),
				},
			},
			err: status.Error(codes.Internal, "db connection dropped"),
		},
	}
	_, mux := newExportTestApp(t, store, &fakeExportExchanger{token: "grant-jwt"}, client, &fakeExportAuditRecorder{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/export?format=csv&sensor_id=1&period=today", nil)
	req.Header.Set("Authorization", "Bearer ll_valid_token")
	rec := httptest.NewRecorder()

	var panicked any
	func() {
		defer func() {
			panicked = recover()
		}()
		mux.ServeHTTP(rec, req)
	}()

	if panicked != http.ErrAbortHandler {
		t.Fatalf("expected panic(http.ErrAbortHandler) on mid-stream error, got %v", panicked)
	}
}

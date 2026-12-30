package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
)

// An export whose grant was deleted says to consent again; a failure that
// consent would not fix does not. Neither reaches leaflab-api.
func TestHandleExport_ConsentRequired(t *testing.T) {
	cases := map[string]struct {
		storeFailure error
		want         string
	}{
		"grant deleted":        {want: apitoken.ExportConsentRequiredMsg},
		"store is unreachable": {storeFailure: errors.New("connection refused"), want: "unable to exchange credential for export token"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			grants := grpcauth.NewFakeStore()
			grants.SetFailure(tc.storeFailure)
			source, err := grpcauth.NewDelegatedGrantSource(context.Background(), grpcauth.DelegatedGrantConfig{
				ClientID:     "leaflab-export",
				ClientSecret: "secret",
				RedirectURI:  "https://ui.test/agents/consent/callback",
				Endpoints:    grpcauth.Endpoints{Authorization: "https://kc.invalid/a", Token: "https://kc.invalid/t"},
				Store:        grants,
			})
			if err != nil {
				t.Fatalf("NewDelegatedGrantSource: %v", err)
			}
			client := &fakeExportClient{}
			_, mux := newExportTestApp(t,
				&fakeExportCredStore{identity: "u1", cred: auth.Credential{Origin: apitoken.OriginNamed}},
				grantflow.Exchanger{Source: source, Grant: grantflow.DefaultGrant},
				client, &fakeExportAuditRecorder{})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/export?format=csv&sensor_id=1&period=today", nil)
			req.Header.Set("Authorization", "Bearer opaque")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != tc.want {
				t.Errorf("export = %d %q, want 401 %q", rec.Code, rec.Body.String(), tc.want)
			}
			if client.gotReq != nil {
				t.Errorf("export reached leaflab-api")
			}
		})
	}
}

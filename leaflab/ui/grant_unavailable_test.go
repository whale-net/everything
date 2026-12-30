package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

func newGrantsUnavailableMux(t *testing.T, store auth.NamedCredentialStore) *http.ServeMux {
	t.Helper()
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "test-secret",
		SessionName:   "leaflab-ui-grants-unavailable-test",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	// The pages' stores; the export case only needs the credential store.
	changeAccess, _ := store.(changeAccessStore)
	app := &App{
		changeAccess:      changeAccess,
		config:            &Config{AuthMode: "oidc"},
		auth:              authn,
		apiTokens:         store,
		grantsUnavailable: true,
		exportAudit:       &fakeExportAuditRecorder{},
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return mux
}

// An agent's sign-in endpoints say why instead of serving the home page.
func TestGrantsUnavailable_AgentSignInRefused(t *testing.T) {
	mux := newGrantsUnavailableMux(t, &apiTokensFakeStore{})
	for _, path := range []string{"/authorize", "/token", "/register"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), apitoken.AgentAccessUnavailableMsg) {
				t.Errorf("%s %s = %d %q, want 503 agent access unavailable", method, path, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestGrantsUnavailable_ExportRefused(t *testing.T) {
	mux := newGrantsUnavailableMux(t, &fakeExportCredStore{
		identity: "u1",
		cred:     auth.Credential{Origin: apitoken.OriginNamed},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/export?sensor_id=1&from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z&format=csv", nil)
	req.Header.Set("Authorization", "Bearer opaque")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), apitoken.ExportAccessUnavailableMsg) {
		t.Fatalf("export = %d %q, want 503 export access unavailable", rec.Code, rec.Body.String())
	}
}

func TestGrantsUnavailable_PagesSaySo(t *testing.T) {
	mux := newGrantsUnavailableMux(t, &apiTokensFakeStore{})
	for path, want := range map[string]string{
		"/agents":    "Agent access is unavailable",
		"/notebooks": "Export access is unavailable",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s = %d, want a page saying %q", path, rec.Code, want)
		}
	}
}

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
)

// The real htmxauth authenticator (database-backed sessions in production)
// must satisfy the page's Authenticator interface unchanged.
var _ Authenticator = (*htmxauth.Authenticator)(nil)

// operatorPageOIDCAuth builds a real htmxauth.Authenticator in OIDC mode
// against a throwaway discovery document, so the page's routes run behind the
// real RequireAuth/CurrentUser code paths.
func operatorPageOIDCAuth(t *testing.T) *htmxauth.Authenticator {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 srv.URL,
			"authorization_endpoint": srv.URL + "/auth",
			"token_endpoint":         srv.URL + "/token",
			"jwks_uri":               srv.URL + "/jwks",
		})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:             htmxauth.AuthModeOIDC,
		SessionSecret:    "operator-page-test-secret",
		SessionName:      operatorPageSessionCookie,
		OIDCIssuer:       srv.URL,
		OIDCClientID:     "calling",
		OIDCClientSecret: "operator-page-test-secret",
		OIDCRedirectURL:  "https://calling.example/auth/callback",
	})
	if err != nil {
		t.Fatalf("htmxauth.NewAuthenticator: %v", err)
	}
	return auth
}

// TestOperatorPageRealHtmxAuthRefusesEveryRouteWithoutSignIn runs every route
// through htmxauth's own RequireAuth in OIDC mode with no session cookie: the
// middleware redirects to sign-in before the page reads or changes anything.
func TestOperatorPageRealHtmxAuthRefusesEveryRouteWithoutSignIn(t *testing.T) {
	app := New(Config{Issuer: operatorPageTestIssuer, OperatorRole: DefaultOperatorRole}, Deps{
		Auth:   operatorPageOIDCAuth(t),
		Store:  newOperatorPageStore(),
		Dialer: &operatorPageDialer{},
		Ender:  &operatorPageEnder{},
		Now:    func() time.Time { return operatorPageTestNow },
	})
	mux := http.NewServeMux()
	app.Register(mux)

	for _, rt := range routeTable {
		t.Run(rt.Method+" "+rt.Path, func(t *testing.T) {
			req := httptest.NewRequest(rt.Method, operatorPagePathFor(rt), nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusSeeOther, rec.Body.String())
			}
			if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/auth/login") {
				t.Errorf("Location = %q, want sign-in redirect", loc)
			}
		})
	}
}

// TestOperatorPageRealHtmxAuthDevUserReachesPage checks the real authenticator
// in AuthModeNone: its dev user carries the AllRoles sentinel, which is the one
// way a local run with no Keycloak gets past the operator check.
func TestOperatorPageRealHtmxAuthDevUserReachesPage(t *testing.T) {
	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{Mode: htmxauth.AuthModeNone})
	if err != nil {
		t.Fatalf("htmxauth.NewAuthenticator: %v", err)
	}
	rig := newOperatorPageRig(t)
	app := New(Config{Issuer: operatorPageTestIssuer, OperatorRole: DefaultOperatorRole}, Deps{
		Auth:   auth,
		Store:  rig.store,
		Dialer: rig.dialer,
		Ender:  rig.ender,
		Now:    func() time.Time { return operatorPageTestNow },
	})
	mux := http.NewServeMux()
	app.Register(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "developer") {
		t.Error("page does not show the htmxauth dev user's readable name")
	}
}

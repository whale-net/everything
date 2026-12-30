package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

func postHTMX(mux http.Handler, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (f *apiTokensFakeStore) mayChange(row *apiTokensFakeRow) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changeAccess[row.cred.ID]
}

func changeAccessPath(page string, row *apiTokensFakeRow, action string) string {
	return page + "/" + row.cred.ID.String() + "/change-access/" + action
}

// An agent credential starts read-only; granting and withdrawing swap its row.
func TestAgentChangeAccess_GrantThenWithdrawSwapsRow(t *testing.T) {
	store := &apiTokensFakeStore{}
	agent := store.seedWithOrigin(t, apiTokensDevSub, "my-agent", apitoken.OriginSignIn, false)
	mux := newAPITokensTestMux(t, store)

	page := getPage(mux, "/agents").Body.String()
	for _, want := range []string{"Read-only", changeAccessPath("/agents", agent, "grant"), "hx-confirm"} {
		if !strings.Contains(page, want) {
			t.Errorf("/agents is missing %q", want)
		}
	}

	rec := postHTMX(mux, changeAccessPath("/agents", agent, "grant"))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !store.mayChange(agent) {
		t.Fatalf("grant: status %d, granted %v", rec.Code, store.mayChange(agent))
	}
	if !strings.HasPrefix(strings.TrimSpace(body), "<tr") || !strings.Contains(body, "Can make changes") ||
		!strings.Contains(body, changeAccessPath("/agents", agent, "withdraw")) {
		t.Errorf("grant did not return the updated row: %s", body)
	}

	rec = postHTMX(mux, changeAccessPath("/agents", agent, "withdraw"))
	if rec.Code != http.StatusOK || store.mayChange(agent) {
		t.Fatalf("withdraw: status %d, still granted %v", rec.Code, store.mayChange(agent))
	}
	if !strings.Contains(rec.Body.String(), "Read-only") {
		t.Errorf("withdraw did not return a read-only row: %s", rec.Body.String())
	}
}

func TestAgentChangeAccess_PlainPostRedirects(t *testing.T) {
	store := &apiTokensFakeStore{}
	agent := store.seedWithOrigin(t, apiTokensDevSub, "my-agent", apitoken.OriginSignIn, false)
	mux := newAPITokensTestMux(t, store)

	for _, action := range []string{"grant", "withdraw"} {
		rec := postForm(mux, changeAccessPath("/agents", agent, action), nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/agents" {
			t.Errorf("%s: status %d, Location %q", action, rec.Code, rec.Header().Get("Location"))
		}
		if got := store.mayChange(agent); got != (action == "grant") {
			t.Errorf("%s: change access = %v", action, got)
		}
	}
}

// Only the owner's own live agent credential can be granted.
func TestAgentChangeAccess_GrantRefused(t *testing.T) {
	store := &apiTokensFakeStore{}
	rows := map[string]*apiTokensFakeRow{
		"another user's": store.seedWithOrigin(t, "someone-else", "theirs", apitoken.OriginSignIn, false),
		"notebook":       store.seedWithOrigin(t, apiTokensDevSub, "nb", apitoken.OriginNamed, false),
		"revoked":        store.seedWithOrigin(t, apiTokensDevSub, "gone", apitoken.OriginSignIn, true),
	}
	mux := newAPITokensTestMux(t, store)

	for name, row := range rows {
		postForm(mux, changeAccessPath("/agents", row, "grant"), nil)
		postHTMX(mux, changeAccessPath("/agents", row, "grant"))
		if store.mayChange(row) {
			t.Errorf("%s credential was granted change access", name)
		}
	}
	rec := postHTMX(mux, changeAccessPath("/agents", rows["another user's"], "grant"))
	if rec.Header().Get("HX-Redirect") != "/agents" || strings.Contains(rec.Body.String(), "theirs") {
		t.Errorf("foreign grant: HX-Redirect %q, body %s", rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	if rec := postForm(mux, "/agents/not-a-uuid/change-access/grant", nil); rec.Code != http.StatusNotFound {
		t.Errorf("malformed id: status %d, want 404", rec.Code)
	}
}

// A token gets change access only if asked for at creation, and there is no
// route to add it later.
func TestAPITokenChangeAccess_ChosenAtCreationThenWithdrawable(t *testing.T) {
	store := &apiTokensFakeStore{}
	mux := newAPITokensTestMux(t, store)
	postForm(mux, "/tokens", url.Values{"name": {"plain"}})
	postForm(mux, "/tokens", url.Values{"name": {"writer"}, "change_access": {"1"}})
	plain, writer := store.rows[0], store.rows[1]
	if store.mayChange(plain) || !store.mayChange(writer) {
		t.Fatalf("change access: plain %v, writer %v", store.mayChange(plain), store.mayChange(writer))
	}

	if rec := postForm(mux, changeAccessPath("/tokens", plain, "grant"), nil); store.mayChange(plain) {
		t.Fatalf("a token was granted after creation, status %d", rec.Code)
	}

	rec := postHTMX(mux, changeAccessPath("/tokens", writer, "withdraw"))
	if rec.Code != http.StatusOK || store.mayChange(writer) || !strings.Contains(rec.Body.String(), "Read-only") {
		t.Fatalf("withdraw: status %d, body %s", rec.Code, rec.Body.String())
	}
}

func TestNotebookCredentials_ShownReadOnlyWithNoGrant(t *testing.T) {
	store := &apiTokensFakeStore{}
	nb := store.seedWithOrigin(t, apiTokensDevSub, "nb", apitoken.OriginNamed, false)
	mux := newAPITokensTestMux(t, store)

	page := getPage(mux, "/notebooks").Body.String()
	if !strings.Contains(page, "Read-only") || strings.Contains(page, "change-access") {
		t.Errorf("/notebooks must show read-only and offer no grant: %s", page)
	}
	postForm(mux, changeAccessPath("/notebooks", nb, "grant"), nil)
	if store.mayChange(nb) {
		t.Errorf("notebook credential granted through /notebooks")
	}
}

// A bearer credential is not a web sign-in, so it cannot grant anything.
func TestChangeAccess_BearerCredentialCannotGrant(t *testing.T) {
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 issuer.URL,
			"authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint":         issuer.URL + "/token",
			"jwks_uri":               issuer.URL + "/jwks",
		})
	}))
	defer issuer.Close()
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:             htmxauth.AuthModeOIDC,
		SessionSecret:    "test-secret",
		SessionName:      "leaflab-ui-change-access-test",
		OIDCIssuer:       issuer.URL,
		OIDCClientID:     "ui",
		OIDCClientSecret: "secret",
		OIDCRedirectURL:  "http://ui.test/auth/callback",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	store := &apiTokensFakeStore{}
	agent := store.seedWithOrigin(t, apiTokensDevSub, "my-agent", apitoken.OriginSignIn, false)
	app := &App{config: &Config{AuthMode: "oidc"}, auth: authn, apiTokens: store, changeAccess: store}
	mux := http.NewServeMux()
	app.setupRoutes(mux)

	req := httptest.NewRequest(http.MethodPost, changeAccessPath("/agents", agent, "grant"), nil)
	req.Header.Set("Authorization", "Bearer "+agent.raw)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if store.mayChange(agent) {
		t.Fatal("an agent credential granted itself change access")
	}
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/auth/login") {
		t.Errorf("status %d, Location %q; want a redirect to sign-in", rec.Code, rec.Header().Get("Location"))
	}
}

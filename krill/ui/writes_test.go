// Coverage for the operator identity on this binary's write path: a UI
// write must be rejected outright when no real (iss, sub) resolves, and
// must be attributed to the signed-in operator's real pair when one does.
//
// The present-identity cases drive the genuine path through the shared
// harness (harness_test.go): a real htmxauth.Authenticator in OIDC mode, a
// real authorization-code callback against a fake Keycloak, a real signed
// session cookie, and the real write client against a fake api. No
// database is needed: scope resolution is behind store.ScopeStore, faked
// there.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/apiclient"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// ---------------------------------------------------------------------------
// present identity: attributed correctly
// ---------------------------------------------------------------------------

// TestUIWrite_Escalate_AttributedToSignedInOperator is the task
// intervention half of the NFR: a task escalation submitted from the
// signed-in operator's page is minted as, and carried by, a krill session
// whose acting and on-behalf-of subjects are that operator's real
// (iss, sub) -- never anything the request supplied.
func TestUIWrite_Escalate_AttributedToSignedInOperator(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, sessionCookie := newSignedInOperator(t, idp)
	api := newFakeAPI(t)
	app := newSignedInApp(t, authenticator, idp.server.URL, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/escalate", app.operatorRoute(app.handleEscalateTask))

	taskID := uuid.NewString()
	rec := serveWithCookie(mux, http.MethodPost, "/tasks/"+taskID+"/escalate",
		`{"reason":"blocked on an upstream dependency"}`, sessionCookie)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assertOperatorAttribution(t, api, idp.server.URL)

	recorded := api.recorded()
	require.Len(t, recorded, 2, "exactly one init and one write")
	assert.Equal(t, http.MethodPost, recorded[1].Method)
	assert.Equal(t, "/tasks/"+taskID+"/escalate", recorded[1].Path)
	assert.Equal(t, api.sessionID, recorded[1].Header.Get(sessionHeader),
		"the write must carry the session id init minted under the operator's identity")
	assert.JSONEq(t, `{"reason":"blocked on an upstream dependency"}`, string(recorded[1].Body))
}

// TestUIWrite_OpenDesignSession_AttributedToSignedInOperator is the
// design-session submission half of the NFR, and also covers a non-200
// success being relayed to the browser unchanged.
func TestUIWrite_OpenDesignSession_AttributedToSignedInOperator(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, sessionCookie := newSignedInOperator(t, idp)
	api := newFakeAPI(t)
	app := newSignedInApp(t, authenticator, idp.server.URL, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /design-sessions", app.operatorRoute(app.handleOpenDesignSession))

	productID := uuid.NewString()
	rec := serveWithCookie(mux, http.MethodPost, "/design-sessions",
		fmt.Sprintf(`{"product_id":%q,"opening_submission":"the milestone needs a rollback story"}`, productID),
		sessionCookie)
	require.Equal(t, http.StatusCreated, rec.Code, "api's 201 must be relayed, not flattened: %s", rec.Body.String())

	assertOperatorAttribution(t, api, idp.server.URL)

	recorded := api.recorded()
	require.Len(t, recorded, 2)
	assert.Equal(t, "/design-sessions", recorded[1].Path)
	assert.Equal(t, api.sessionID, recorded[1].Header.Get(sessionHeader))
	assert.JSONEq(t,
		fmt.Sprintf(`{"product_id":%q,"opening_submission":"the milestone needs a rollback story"}`, productID),
		string(recorded[1].Body))
}

// ---------------------------------------------------------------------------
// missing identity: rejected, never written
// ---------------------------------------------------------------------------

// TestUIWrite_AuthModeNone_Rejected covers the dev-only-identity case the
// NFR names outright: with no Keycloak configured, htmxauth hands every
// request its fixed dev user, but with no issuer there is no real (iss,
// sub) to encode -- so the write is rejected and nothing reaches api.
func TestUIWrite_AuthModeNone_Rejected(t *testing.T) {
	authenticator, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: testSessionSecret,
		SessionName:   testSessionName,
	})
	require.NoError(t, err)

	api := newFakeAPI(t)
	app := newSignedInApp(t, authenticator, "" /* no OIDC issuer configured */, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/escalate", app.operatorRoute(app.handleEscalateTask))
	mux.HandleFunc("POST /design-sessions", app.operatorRoute(app.handleOpenDesignSession))

	escalate := serveWithCookie(mux, http.MethodPost, "/tasks/"+uuid.NewString()+"/escalate", `{}`)
	assert.Equal(t, http.StatusUnauthorized, escalate.Code)
	assert.Contains(t, escalate.Body.String(), "unresolved operator identity")

	open := serveWithCookie(mux, http.MethodPost, "/design-sessions", `{"product_id":"x","opening_submission":"y"}`)
	assert.Equal(t, http.StatusUnauthorized, open.Code)

	assert.Empty(t, api.recorded(), "a write with no real identity must never reach krill")
}

// TestUIWrite_NoSession_Rejected covers a browser that simply is not
// signed in: the request is turned away at the sign-in redirect, still
// before any krill call.
func TestUIWrite_NoSession_Rejected(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, _ := newSignedInOperator(t, idp)
	api := newFakeAPI(t)
	app := newSignedInApp(t, authenticator, idp.server.URL, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/escalate", app.operatorRoute(app.handleEscalateTask))

	rec := serveWithCookie(mux, http.MethodPost, "/tasks/"+uuid.NewString()+"/escalate", `{}`)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Empty(t, api.recorded(), "an unauthenticated write must never reach krill")
}

// TestUIWrite_UnknownSessionCookie_Rejected covers a tampered or expired
// session cookie: htmxauth cannot resolve a user, so no Subject exists
// and the write is rejected exactly as the unsigned case is.
func TestUIWrite_UnknownSessionCookie_Rejected(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, _ := newSignedInOperator(t, idp)
	api := newFakeAPI(t)
	app := newSignedInApp(t, authenticator, idp.server.URL, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/escalate", app.operatorRoute(app.handleEscalateTask))

	forged := &http.Cookie{Name: testSessionName, Value: "not-a-real-session"}
	rec := serveWithCookie(mux, http.MethodPost, "/tasks/"+uuid.NewString()+"/escalate", `{}`, forged)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Empty(t, api.recorded(), "a forged session cookie must never reach krill")
}

// TestUIWrite_RequestBodyCannotSpoofIdentity proves the browser has no
// field it could put an identity in: an extra acting/on_behalf_of pair is
// a 400 before a session is minted, not a silently-ignored or honoured
// override.
func TestUIWrite_RequestBodyCannotSpoofIdentity(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, sessionCookie := newSignedInOperator(t, idp)
	api := newFakeAPI(t)
	app := newSignedInApp(t, authenticator, idp.server.URL, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/escalate", app.operatorRoute(app.handleEscalateTask))

	body := `{"reason":"x","acting":{"iss":"https://evil.example","sub":"attacker","kind":"service"}}`
	rec := serveWithCookie(mux, http.MethodPost, "/tasks/"+uuid.NewString()+"/escalate", body, sessionCookie)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, api.recorded(), "a body carrying an identity must never reach krill")
}

// TestWithKrillSession_NoOperatorSubject_Errors is the innermost guard:
// withKrillSession is the only way a handler reaches api, so a request
// that somehow skipped requireOperator (no Subject on its context) must
// stop there rather than mint a session from nothing.
func TestWithKrillSession_NoOperatorSubject_Errors(t *testing.T) {
	api := newFakeAPI(t)
	app := newSignedInApp(t, nil, "https://keycloak.example.com/realms/krill", api.server.URL)

	called := false
	err := app.withKrillSession(context.Background(), func(context.Context, store.SessionID) error {
		called = true
		return nil
	})
	assert.ErrorIs(t, err, errNoOperator)
	assert.False(t, called, "the write callback must not run without an operator")
	assert.Empty(t, api.recorded())
}

// TestNewWriteClient_RequiresBaseURL keeps the UI from defaulting a write
// target it was never configured with.
func TestNewWriteClient_RequiresBaseURL(t *testing.T) {
	_, err := newWriteClient(writeClientConfig{})
	assert.Error(t, err)

	_, err = newWriteClient(writeClientConfig{BaseURL: "not-a-url"})
	assert.Error(t, err)
}

// A reader-role user's write is refused at api's /sessions/init (403); the
// UI relays that 403 and its message rather than a generic 502.
func TestUIWrite_ReaderForbiddenSurfaced(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, sessionCookie := newSignedInOperator(t, idp)
	api := newFakeAPI(t)
	api.onRequest(func(r recordedRequest) (int, string) {
		if r.Path == "/sessions/init" {
			return http.StatusForbidden, "forbidden: operator role required"
		}
		return 0, ""
	})
	app := newSignedInApp(t, authenticator, idp.server.URL, api.server.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/escalate", app.operatorRoute(app.handleEscalateTask))
	rec := serveWithCookie(mux, http.MethodPost, "/tasks/"+uuid.NewString()+"/escalate", `{}`, sessionCookie)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "operator role required")
}

// Under the dev stack requireOperator forwards the static dev token and
// dev identity without any session; with no dev token it still 401s, so a
// dev identity never becomes a way to write unidentifiably.
func TestRequireOperator_DevToken(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, _ := newSignedInOperator(t, idp)
	app := newSignedInApp(t, authenticator, idp.server.URL, "http://api.invalid")
	app.devAuth = true
	app.devAPIToken = "dev-secret"

	var gotToken string
	var gotSubject store.Subject
	h := app.requireOperator(func(w http.ResponseWriter, r *http.Request) {
		gotToken, _ = apiclient.UserTokenFromContext(r.Context())
		gotSubject, _ = OperatorSubjectFromContext(r.Context())
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/x", nil))
	assert.Equal(t, "dev-secret", gotToken)
	assert.Equal(t, devIssuer, gotSubject.Iss)
	assert.Equal(t, devSubject, gotSubject.Sub)

	app.devAPIToken = ""
	called := false
	h = app.requireOperator(func(http.ResponseWriter, *http.Request) { called = true })
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/x", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.False(t, called)
}

// When the access token cannot be refreshed, requireOperator logs the failure
// and sends browser/htmx actions to sign-in instead of dropping a bare 401.
func TestRequireOperator_AccessTokenUnavailable(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, sessionCookie := newSignedInOperator(t, idp)
	app := newSignedInApp(t, authenticator, idp.server.URL, "http://api.invalid")
	app.workspaceOrigin = "https://krill.example:443"
	app.accessToken = func(*http.Request) (string, error) {
		return "", errors.New("failed to refresh access token: invalid_grant")
	}

	var called bool
	h := app.requireOperator(func(http.ResponseWriter, *http.Request) { called = true })

	t.Run("htmx POST redirects with 200 HX-Redirect to return_to", func(t *testing.T) {
		var buf bytes.Buffer
		prev := logger
		logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		t.Cleanup(func() { logger = prev })

		called = false
		returnTo := "/products/11111111-2222-3333-4444-555555555555/tasks/66666666-7777-8888-9999-000000000000?tab=overview"
		form := url.Values{"return_to": {returnTo}}
		req := httptest.NewRequest(http.MethodPost, "/ops/tasks/66666666-7777-8888-9999-000000000000/requeue", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		h(rec, req)

		assert.False(t, called)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "/auth/login?next="+url.QueryEscape(returnTo), rec.Header().Get("HX-Redirect"))
		assert.Contains(t, buf.String(), "invalid_grant")
	})

	t.Run("form POST uses same-origin Referer and rejects open redirects", func(t *testing.T) {
		called = false
		req := httptest.NewRequest(http.MethodPost, "/products/p/milestones/m/status", strings.NewReader("tab=delivery"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", "https://krill.example/products/p/milestones/m?tab=delivery")
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		h(rec, req)

		assert.False(t, called)
		assert.Equal(t, http.StatusSeeOther, rec.Code)
		assert.Equal(t, "/auth/login?next="+url.QueryEscape("/products/p/milestones/m?tab=delivery"), rec.Header().Get("Location"))

		evilForm := url.Values{"return_to": {"//evil.example/phish"}}
		req = httptest.NewRequest(http.MethodPost, "/ops/tasks/id/requeue", strings.NewReader(evilForm.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", "https://evil.example/page")
		req.AddCookie(sessionCookie)
		rec = httptest.NewRecorder()
		h(rec, req)

		assert.Equal(t, http.StatusSeeOther, rec.Code)
		assert.Equal(t, "/auth/login?next=%2F", rec.Header().Get("Location"))
	})

	t.Run("GET preserves request URI", func(t *testing.T) {
		called = false
		req := httptest.NewRequest(http.MethodGet, "/ops/tasks/id/cancel/confirm?return_to=%2Fops", nil)
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		h(rec, req)

		assert.False(t, called)
		assert.Equal(t, http.StatusSeeOther, rec.Code)
		assert.Equal(t, "/auth/login?next="+url.QueryEscape("/ops/tasks/id/cancel/confirm?return_to=%2Fops"), rec.Header().Get("Location"))
	})

	t.Run("JSON POST stays 401", func(t *testing.T) {
		called = false
		req := httptest.NewRequest(http.MethodPost, "/tasks/id/escalate", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		h(rec, req)

		assert.False(t, called)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Contains(t, rec.Body.String(), "access token unavailable")
	})
}

func TestReaderRoute_AccessTokenUnavailableRedirectsToSignIn(t *testing.T) {
	idp := newFakeIDP(t, testOperatorSub)
	authenticator, sessionCookie := newSignedInOperator(t, idp)
	app := newSignedInApp(t, authenticator, idp.server.URL, "http://api.invalid")
	app.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
	app.roles = server.RoleConfig{OperatorRole: "krill-operator", ReaderRole: "krill-reader"}
	app.accessToken = func(*http.Request) (string, error) {
		return "", errors.New("failed to refresh access token: invalid_grant")
	}

	called := false
	h := app.readerRoute(func(http.ResponseWriter, *http.Request) { called = true })

	req := httptest.NewRequest(http.MethodGet, "/products/p/milestones?tab=open", nil)
	req.AddCookie(sessionCookie)
	rec := httptest.NewRecorder()
	h(rec, req)

	assert.False(t, called)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/auth/login?next="+url.QueryEscape("/products/p/milestones?tab=open"), rec.Header().Get("Location"))

	req = httptest.NewRequest(http.MethodGet, "/products/p/milestones", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	h(rec, req)

	assert.False(t, called)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "/auth/login?next="+url.QueryEscape("/products/p/milestones"), rec.Header().Get("HX-Redirect"))
}

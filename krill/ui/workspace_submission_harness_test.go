package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/mcp/server"
)

const workspaceTestOrigin = "http://krill-ui.test"

func newWorkspaceOperator(t *testing.T, apiURL string) (*App, *http.Cookie, string, string) {
	t.Helper()
	sub := uuid.NewString()
	idp := newFakeIDP(t, sub)
	authenticator, cookie := newSignedInOperator(t, idp)
	app := newSignedInApp(t, authenticator, idp.server.URL, apiURL)
	app.workspaceOrigin = "http://krill-ui.test:80"
	app.roles = server.RoleConfig{OperatorRole: "krill-operator", ReaderRole: "krill-reader"}
	app.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-operator"}, nil }
	return app, cookie, idp.server.URL, sub
}

func postWorkspaceForm(mux *http.ServeMux, target string, form url.Values, hx bool, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", workspaceTestOrigin)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

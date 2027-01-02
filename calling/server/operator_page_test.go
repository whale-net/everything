package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/ui"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const serverTestOperatorSession = "calling_server_test_session"

type serverTestUserKey struct{}

type serverTestAuth struct {
	sessions map[string]*htmxauth.UserInfo
}

func newServerTestAuth() *serverTestAuth {
	return &serverTestAuth{sessions: map[string]*htmxauth.UserInfo{
		"viewer":   {Sub: "viewer-sub", Roles: []string{"viewer"}},
		"noroles":  {Sub: "noroles-sub", Roles: nil},
		"operator": {Sub: "operator-sub", Roles: []string{ui.DefaultOperatorRole}},
	}}
}

func (a *serverTestAuth) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(serverTestOperatorSession)
		if err != nil {
			http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		user, ok := a.sessions[c.Value]
		if !ok {
			http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), serverTestUserKey{}, user)))
	})
}

func (a *serverTestAuth) CurrentUser(r *http.Request) (*htmxauth.UserInfo, error) {
	user, ok := r.Context().Value(serverTestUserKey{}).(*htmxauth.UserInfo)
	if !ok {
		return nil, errors.New("server test: no signed-in user")
	}
	return user, nil
}

func (a *serverTestAuth) HandleLogin(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "login", http.StatusNotImplemented)
}

func (a *serverTestAuth) HandleCallback(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "callback", http.StatusNotImplemented)
}

func (a *serverTestAuth) HandleLogout(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "logout", http.StatusNotImplemented)
}

var serverTestPlaceholderRe = regexp.MustCompile(`\{[^/]+\}`)

func serverTestPathFor(rt ui.Route) string {
	if rt.Path == "/{$}" {
		return "/"
	}
	return serverTestPlaceholderRe.ReplaceAllString(rt.Path, uuid.NewString())
}

// TestCallingServerRefusesEveryOperatorRouteFromTheRouter checks every route
// the UI exposes is mounted on the server mux and refused without the operator
// role. Enumerating ui.Routes keeps a newly added route from being missed.
func TestCallingServerRefusesEveryOperatorRouteFromTheRouter(t *testing.T) {
	routes := ui.Routes()
	if len(routes) == 0 {
		t.Fatal("ui.Routes() is empty")
	}
	auth := newServerTestAuth()
	app := ui.New(ui.Config{Issuer: "https://sso.example/realms/whale"}, ui.Deps{Auth: auth})
	mux := newMux(app)

	cases := []struct {
		name     string
		session  string
		wantCode int
	}{
		{"no sign-in", "", http.StatusSeeOther},
		{"viewer role", "viewer", http.StatusForbidden},
		{"roles absent", "noroles", http.StatusForbidden},
	}
	for _, rt := range routes {
		for _, c := range cases {
			t.Run(rt.Method+" "+rt.Path+" "+c.name, func(t *testing.T) {
				req := httptest.NewRequest(rt.Method, serverTestPathFor(rt), nil)
				if c.session != "" {
					req.AddCookie(&http.Cookie{Name: serverTestOperatorSession, Value: c.session})
				}
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code == http.StatusNotFound {
					t.Fatalf("route %s is not mounted on the server mux", rt.Pattern())
				}
				if rec.Code != c.wantCode {
					t.Fatalf("status = %d, want %d (body %q)", rec.Code, c.wantCode, rec.Body.String())
				}
				if c.wantCode == http.StatusSeeOther {
					if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/auth/login") {
						t.Errorf("Location = %q, want sign-in redirect", loc)
					}
				}
			})
		}
	}
}

func TestCallingServerHealthIsExemptFromOperatorCheck(t *testing.T) {
	auth := newServerTestAuth()
	app := ui.New(ui.Config{Issuer: "https://sso.example/realms/whale"}, ui.Deps{Auth: auth})
	rec := httptest.NewRecorder()
	newMux(app).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "ok\n" {
		t.Fatalf("GET /health body = %q, want %q", got, "ok\n")
	}
}

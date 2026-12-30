//go:build integration

// NewApp's choice of login client for agent and export grants, against real
// Postgres and a fake OIDC issuer.
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"google.golang.org/grpc"

	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
)

func TestNewApp_GrantClientSelection(t *testing.T) {
	pool := newLeafLabTestPool(t)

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
	t.Cleanup(issuer.Close)

	// NewApp blocks until leaflab-api accepts a connection.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	api := grpc.NewServer()
	go func() { _ = api.Serve(listener) }()
	t.Cleanup(api.Stop)

	newApp := func(t *testing.T, grantClient string) *App {
		t.Helper()
		app, err := NewApp(context.Background(), &Config{
			AuthMode:           "oidc",
			OIDCIssuer:         issuer.URL,
			OIDCClientID:       "leaflab-ui",
			OIDCClientSecret:   "ui-secret",
			OIDCRedirectURL:    "https://ui.test/auth/callback",
			SessionSecret:      "test-secret",
			DatabaseURL:        pool.Config().ConnString(),
			APIURL:             listener.Addr().String(),
			GRPCAuthMode:       "oidc",
			GrantClientID:      grantClient,
			GrantClientSecret:  "grant-secret",
			GrantRedirectURI:   "https://ui.test/agents/consent/callback",
			GrantEncryptionKey: "grant-key",
			MCPPublicURL:       "https://mcp.test",
		})
		if err != nil {
			t.Fatalf("NewApp: %v", err)
		}
		t.Cleanup(func() { _ = app.Close() })
		return app
	}

	for name, grantClient := range map[string]string{"unset": "", "the UI's own": "leaflab-ui"} {
		t.Run(name, func(t *testing.T) {
			app := newApp(t, grantClient)
			if !app.grantsUnavailable || app.grantConsent != nil || app.exportExchanger != nil || app.mcpProvider != nil {
				t.Fatalf("unavailable=%v consent=%v exporter=%v provider=%v, want grants off",
					app.grantsUnavailable, app.grantConsent != nil, app.exportExchanger != nil, app.mcpProvider != nil)
			}
		})
	}

	t.Run("separate", func(t *testing.T) {
		app := newApp(t, "leaflab-agent")
		if app.grantsUnavailable || app.grantConsent == nil || app.exportExchanger == nil || app.mcpProvider == nil {
			t.Fatalf("want grants on")
		}
		authURL, _, err := app.grantConsent.Components.Source.BeginAuthorization(context.Background(), "u1", grantflow.DefaultGrant)
		if err != nil {
			t.Fatalf("BeginAuthorization: %v", err)
		}
		u, err := url.Parse(authURL)
		if err != nil {
			t.Fatalf("parse %q: %v", authURL, err)
		}
		if got := u.Query().Get("client_id"); got != "leaflab-agent" {
			t.Errorf("consent client_id = %q, want the grant client", got)
		}
	})
}

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
)

// Under OIDC, a grant client that is unset, the UI's own or cannot be compared
// with it refuses every agent and nothing is forwarded upstream.
func TestNewExchanger_FailsClosedWithoutSeparateClient(t *testing.T) {
	const issuer = "https://kc.invalid/realms/r"
	full := Config{
		GRPCAuthMode:       "oidc",
		OIDCIssuer:         issuer,
		GrantClientID:      "leaflab-agent",
		UIClientID:         "leaflab-ui",
		GrantClientSecret:  "secret",
		GrantRedirectURI:   "https://ui.test/agents/consent/callback",
		GrantEncryptionKey: "key",
	}
	cases := map[string]func(*Config){
		"grant client unset":        func(c *Config) { c.GrantClientID = "" },
		"grant client is the UI's":  func(c *Config) { c.GrantClientID = c.UIClientID },
		"UI client unknown":         func(c *Config) { c.UIClientID = "" },
		"no issuer":                 func(c *Config) { c.OIDCIssuer = "" },
		"issuer only, no auth mode": func(c *Config) { c.GRPCAuthMode, c.GrantClientID = "none", "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := full
			mutate(&cfg)
			exchanger, err := newExchanger(context.Background(), cfg, nil)
			require.NoError(t, err)
			require.IsType(t, unavailableExchanger{}, exchanger)

			reached := false
			handler := AuthMiddlewareWithOptions(
				&fakeTokenVerifier{caller: CallerIdentity{Identity: "u1", Origin: apitoken.OriginSignIn}},
				nil, AuthOptions{Exchanger: exchanger},
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }),
			)
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.Header.Set("Authorization", "Bearer opaque")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.Contains(t, rec.Body.String(), apitoken.AgentAccessUnavailableMsg)
			assert.False(t, reached)
		})
	}
}

// Without OIDC there is no grant: the caller's own credential is forwarded.
func TestNewExchanger_LocalDevForwardsCredential(t *testing.T) {
	exchanger, err := newExchanger(context.Background(), Config{GRPCAuthMode: "none"}, nil)
	require.NoError(t, err)
	assert.Nil(t, exchanger)
}

func TestLoadConfig_GrantAndUIClients(t *testing.T) {
	t.Setenv("GRANT_OIDC_CLIENT_ID", "leaflab-agent")
	t.Setenv("OIDC_CLIENT_ID", "leaflab-ui-own")
	t.Setenv("UI_OIDC_CLIENT_ID", "leaflab-ui")
	cfg := loadConfig()
	assert.Equal(t, "leaflab-agent", cfg.GrantClientID)
	assert.Equal(t, "leaflab-ui", cfg.UIClientID)

	t.Setenv("GRANT_OIDC_CLIENT_ID", "")
	t.Setenv("GRANT_CLIENT_ID", "")
	assert.Empty(t, loadConfig().GrantClientID, "no fallback to a UI client id")
}

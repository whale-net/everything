package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
)

// An agent whose grant was deleted, revoked or expired is told to consent
// again; a failure that consent would not fix is not.
func TestAuthMiddleware_ConsentRequired(t *testing.T) {
	cases := map[string]struct {
		storeFailure error
		wantConsent  bool
	}{
		"grant deleted":        {wantConsent: true},
		"grant revoked":        {storeFailure: grpcauth.ErrGrantRevoked, wantConsent: true},
		"grant needs reauth":   {storeFailure: grpcauth.ErrGrantNeedsReauth, wantConsent: true},
		"store is unreachable": {storeFailure: errors.New("connection refused")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store := grpcauth.NewFakeStore()
			store.SetFailure(tc.storeFailure)
			source, err := grpcauth.NewDelegatedGrantSource(context.Background(), grpcauth.DelegatedGrantConfig{
				ClientID:     "leaflab-agent",
				ClientSecret: "secret",
				RedirectURI:  "https://ui.test/agents/consent/callback",
				Endpoints:    grpcauth.Endpoints{Authorization: "https://kc.invalid/a", Token: "https://kc.invalid/t"},
				Store:        store,
			})
			require.NoError(t, err)

			reached := false
			handler := AuthMiddlewareWithOptions(
				&fakeTokenVerifier{caller: CallerIdentity{Identity: "u1", Origin: apitoken.OriginSignIn}},
				nil, AuthOptions{Exchanger: grantflow.Exchanger{Source: source, Grant: grantflow.DefaultGrant}},
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }),
			)
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.Header.Set("Authorization", "Bearer opaque")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.False(t, reached)
			if tc.wantConsent {
				assert.Contains(t, rec.Body.String(), apitoken.AgentConsentRequiredMsg)
			} else {
				assert.Equal(t, "unauthorized\n", rec.Body.String())
			}
		})
	}
}

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/api/authdoor"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

const agentTokenKeycloak = "https://kc.example"

// acceptAnyOIDC accepts every token it is asked about, so a refusal can only
// mean the token never got this far.
type acceptAnyOIDC struct{ asked int }

func (v *acceptAnyOIDC) Verify(context.Context, string) (*grpcauth.Claims, error) {
	v.asked++
	return &grpcauth.Claims{Issuer: agentTokenKeycloak, Subject: "o1", Roles: []string{"op"}}, nil
}

// The API has no door for agent tokens, whichever URL they name.
func TestEveryRegisteredRouteRefusesWhagentTokens(t *testing.T) {
	_, mux := realHandler(t)
	oidc := &acceptAnyOIDC{}
	h := authdoor.Middleware(authdoor.Config{
		Credentials: credStore{},
		OIDC:        oidc,
		OIDCIssuer:  agentTokenKeycloak,
		Roles:       server.RoleConfig{OperatorRole: "op", ReaderRole: "ro"},
	})(mux)
	status := func(method, path, token string) int {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}

	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(key, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)
	tokens := map[string]string{}
	for _, audience := range []string{
		"https://krill-mcp.example.test/mcp",
		"https://krill-mcp.example.test/mcp?mode=readonly&personas=spec",
		"https://krill-mcp.example.test",
	} {
		tokens[audience], err = signer.Mint(t.Context(), whagent.MintRequest{
			Subject: "human-1", SubjectIssuer: agentTokenKeycloak,
			Actor:     whagent.Actor{Subject: "agent-actor-1", AgentID: "krill-agent-v1"},
			SessionID: "session-1", Audience: audience,
		})
		require.NoError(t, err)
	}

	for _, p := range registeredRoutes(t) {
		if p == "/healthz" {
			continue // probe, exempt by design
		}
		method, path, _ := strings.Cut(p, " ")
		path = strings.ReplaceAll(path, "{id}", "x")
		for audience, token := range tokens {
			require.Equal(t, http.StatusUnauthorized, status(method, path, token), "%s with audience %s", p, audience)
		}
	}
	require.Zero(t, oidc.asked, "an agent token must not reach the Keycloak door")

	// The same door does admit a JWT from its own issuer.
	segment := base64.RawURLEncoding.EncodeToString
	keycloak := segment([]byte(`{"alg":"RS256"}`)) + "." + segment([]byte(`{"iss":"`+agentTokenKeycloak+`"}`)) + ".c2ln"
	require.Equal(t, http.StatusNotFound, status(http.MethodGet, "/no-such-route", keycloak))
	require.Equal(t, 1, oidc.asked)
}

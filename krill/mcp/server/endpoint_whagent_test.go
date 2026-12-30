package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/libs/go/auth/authtest"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	endpointAgentIssuer = "https://whagent.example.test"
	endpointAgentOpaque = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567"
	endpointAgentMCP    = endpointTestBase + "/mcp"
)

var endpointAgentMounts = []string{"/mcp/spec", "/mcp/design", "/mcp/work", "/mcp/ops"}

// endpointAgentHarness is /mcp beside the four original mounts, sharing one
// whagent verifier and one public URL. Every server has one tool, whoami,
// which answers with the caller's persona.
type endpointAgentHarness struct {
	handler http.Handler
	bound   *authtest.BoundCredentialStore
	key     ed25519.PrivateKey
	served  []mcpurl.Filter // filters whose tools were reached at /mcp
}

type endpointAgentWhoami struct {
	Persona string `json:"persona"`
}

func newEndpointAgentHarness(t *testing.T, configure ...func(*EndpointConfig)) *endpointAgentHarness {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	verifier, err := whagent.NewVerifierFromKey(pub, endpointAgentIssuer)
	require.NoError(t, err)
	urls, err := mcpurl.New(endpointTestBase)
	require.NoError(t, err)

	newServer := func() *mcp.Server {
		srv := New()
		srv.AddReceivingMiddleware(WhagentPersonaMiddleware())
		RegisterRead(NewRegistry(srv), &mcp.Tool{Name: "whoami"},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, endpointAgentWhoami, error) {
				return nil, endpointAgentWhoami{Persona: string(PersonaFromContext(ctx))}, nil
			})
		return srv
	}
	original := NewDualAuthHTTPHandler(newServer(), newServer(), newServer(), newServer(),
		fakeCredentialStore{validToken: endpointAgentOpaque, identity: "user-1"},
		WhagentAuthConfig{Verifier: verifier, Audience: endpointTestBase, Issuer: endpointAgentIssuer},
		ResourceMetadataConfig{Resource: endpointTestBase, AuthorizationServer: "https://ui.example.test"})

	h := &endpointAgentHarness{bound: authtest.NewBoundCredentialStore(), key: key}
	cfg := EndpointConfig{
		Servers: func(f mcpurl.Filter) *mcp.Server {
			h.served = append(h.served, f)
			return newServer()
		},
		Credentials:         h.bound,
		Whagent:             verifier,
		WhagentIssuer:       endpointAgentIssuer,
		URLs:                urls,
		AuthorizationServer: "https://ui.example.test",
	}
	for _, f := range configure {
		f(&cfg)
	}
	h.handler = WithEndpoint(original, cfg)
	return h
}

// endpointAgentClaims is a complete, valid claim set for one audience, with
// overrides applied; an override of nil removes the claim.
func endpointAgentClaims(audience any, overrides map[string]any) map[string]any {
	now := time.Now()
	claims := map[string]any{
		"iss": endpointAgentIssuer, "sub": "human-1", "aud": audience,
		"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(), "jti": "token-1",
		"sub_iss":            "https://keycloak.example.test/realms/humans",
		"act":                map[string]any{"sub": "agent-actor-1", "agent_id": "krill-agent-v1"},
		"whagent_session_id": "session-1",
	}
	maps.Copy(claims, overrides)
	maps.DeleteFunc(claims, func(_ string, v any) bool { return v == nil })
	return claims
}

func endpointAgentSegment(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// endpointAgentToken signs claims by hand, because whagent.Signer refuses to
// mint most of the tokens /mcp must refuse.
func endpointAgentToken(t *testing.T, key ed25519.PrivateKey, claims map[string]any) string {
	t.Helper()
	signed := endpointAgentSegment(t, map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": "test-key-1"}) +
		"." + endpointAgentSegment(t, claims)
	return signed + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(signed)))
}

func (h *endpointAgentHarness) token(t *testing.T, audience any) string {
	t.Helper()
	return endpointAgentToken(t, h.key, endpointAgentClaims(audience, nil))
}

func (h *endpointAgentHarness) whoami(target, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, target,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

func (h *endpointAgentHarness) assertAgent(t *testing.T, target, token, about string) {
	t.Helper()
	w := h.whoami(target, token)
	assert.Equal(t, http.StatusOK, w.Code, "%s at %s: %s", about, target, w.Body)
	assert.Contains(t, w.Body.String(), `"structuredContent":{"persona":"agent"}`, "%s at %s", about, target)
}

func TestEndpointAgent_TokenIsAcceptedOnlyForTheURLItNames(t *testing.T) {
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	for _, tc := range []struct {
		query         string   // the canonical query requested
		same          []string // other spellings of it
		wider, narrow string   // queries of other filters
	}{
		{query: "", same: []string{"?"}, narrow: "?personas=spec"},
		{query: "?personas=spec", same: []string{"?personas=spec,spec", "?%70ersonas=%73pec"}, wider: "", narrow: "?mode=readonly&personas=spec"},
		{
			query: "?personas=design,work",
			same:  []string{"?personas=work,design", "?personas=design%2Cwork", "?personas=work%2cdesign,work"},
			wider: "?personas=design,ops,work", narrow: "?personas=work",
		},
		{query: "?mode=readonly", same: []string{"?mode=%72eadonly"}, wider: "", narrow: "?mode=readonly&personas=ops"},
		{
			query: "?mode=readonly&personas=ops,spec",
			same:  []string{"?personas=spec,ops&mode=readonly", "?%6Dode=readonly&personas=spec%2Cops"},
			wider: "?personas=ops,spec", narrow: "?mode=readonly&personas=spec",
		},
	} {
		t.Run("/mcp"+tc.query, func(t *testing.T) {
			h := newEndpointAgentHarness(t)
			own := endpointAgentMCP + tc.query
			spellings := append([]string{tc.query}, tc.same...)

			// How whagent-net's configuration spells the URL and how the
			// caller does are independent of each other.
			for _, named := range spellings {
				for _, requested := range spellings {
					h.assertAgent(t, "/mcp"+requested, h.token(t, []string{endpointAgentMCP + named}), "audience "+named)
				}
			}
			h.assertAgent(t, "/mcp"+tc.query, h.token(t, own), "audience as a plain string")
			h.assertAgent(t, "/mcp"+tc.query, h.token(t, []string{strings.Replace(own, "https://krill", "HTTPS://KRILL", 1)}), "host in capitals")
			for _, f := range h.served {
				assert.Equal(t, strings.TrimPrefix(tc.query, "?"), f.Query())
			}
			h.served = nil

			with := func(audience any, overrides map[string]any) string {
				return endpointAgentToken(t, h.key, endpointAgentClaims(audience, overrides))
			}
			good := with([]string{own}, nil)
			parts := strings.Split(good, ".")
			joiner := "?"
			if tc.query != "" {
				joiner = "&"
			}
			refused := map[string]string{
				"base address":              with([]string{endpointTestBase}, nil),
				"base address with slash":   with([]string{endpointTestBase + "/"}, nil),
				"narrower":                  with([]string{endpointAgentMCP + tc.narrow}, nil),
				"invalid filter":            with([]string{endpointAgentMCP + "?personas=nope"}, nil),
				"extra parameter":           with([]string{own + joiner + "debug=1"}, nil),
				"foreign host":              with([]string{"https://other.example.test/mcp" + tc.query}, nil),
				"foreign scheme":            with([]string{"http://krill.example.test/mcp" + tc.query}, nil),
				"path only":                 with([]string{"/mcp" + tc.query}, nil),
				"deeper path":               with([]string{endpointTestBase + "/mcp/" + tc.query}, nil),
				"fragment":                  with([]string{own + "#x"}, nil),
				"two audiences":             with([]string{own, endpointTestBase}, nil),
				"two audiences, own last":   with([]string{endpointTestBase, own}, nil),
				"own audience twice":        with([]string{own, own}, nil),
				"empty audience list":       with([]string{}, nil),
				"no audience":               with(nil, nil),
				"expired":                   with([]string{own}, map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}),
				"no expiry":                 with([]string{own}, map[string]any{"exp": nil}),
				"wrong key":                 endpointAgentToken(t, otherKey, endpointAgentClaims([]string{own}, nil)),
				"wrong issuer":              with([]string{own}, map[string]any{"iss": "https://keycloak.example.test/realms/humans"}),
				"no issuer":                 with([]string{own}, map[string]any{"iss": nil}),
				"payload swapped":           parts[0] + "." + endpointAgentSegment(t, endpointAgentClaims([]string{own}, map[string]any{"sub": "someone-else"})) + "." + parts[2],
				"audience swapped to match": parts[0] + "." + endpointAgentSegment(t, endpointAgentClaims([]string{own}, nil)) + "." + strings.Split(with([]string{endpointTestBase}, nil), ".")[2],
				"unsigned":                  endpointAgentSegment(t, map[string]string{"alg": "none"}) + "." + parts[1] + ".AA",
				"payload that is not JSON":  parts[0] + ".AAAA." + parts[2],
			}
			for _, mount := range endpointAgentMounts {
				refused["original mount "+mount] = with([]string{endpointTestBase + mount}, nil)
			}
			if tc.query != "" {
				refused["wider"] = with([]string{endpointAgentMCP + tc.wider}, nil)
			}
			for name, token := range refused {
				w := h.whoami("/mcp"+tc.query, token)
				assert.Equal(t, http.StatusUnauthorized, w.Code, name)
				assert.Contains(t, w.Header().Get("WWW-Authenticate"),
					`resource_metadata="`+endpointTestBase+endpointMetadataPath+tc.query+`"`, name)
			}
			assert.Empty(t, h.served, "no refused token may reach the tools")
		})
	}
}

func TestEndpointAgent_OriginalMountsTakeOnlyTheBaseAudience(t *testing.T) {
	h := newEndpointAgentHarness(t)
	base := h.token(t, []string{endpointTestBase})
	for _, mount := range endpointAgentMounts {
		h.assertAgent(t, mount, base, "base token")
		for _, query := range []string{"", "?personas=spec", "?personas=design", "?personas=work", "?personas=ops", "?mode=readonly"} {
			token := h.token(t, []string{endpointAgentMCP + query})
			assert.Equal(t, http.StatusUnauthorized, h.whoami(mount, token).Code, "/mcp%s token at %s", query, mount)
			assert.Equal(t, http.StatusUnauthorized, h.whoami(mount+query, token).Code, "/mcp%s token at %s%s", query, mount, query)
		}
	}
	assert.Empty(t, h.served)
}

// Each kind of token needs only its own verifier, and /mcp fails closed
// without the one it needs.
func TestEndpointAgent_MissingConfiguration(t *testing.T) {
	const target = "/mcp?personas=spec"
	person := func(t *testing.T, h *endpointAgentHarness) string {
		return (&endpointHarness{store: h.bound}).mint(t, "reader", endpointTestBase+target)
	}
	for name, tc := range map[string]struct {
		configure             func(*EndpointConfig)
		wantAgent, wantPerson int
	}{
		"complete":         {func(*EndpointConfig) {}, http.StatusOK, http.StatusOK},
		"no agent door":    {func(cfg *EndpointConfig) { cfg.Whagent, cfg.WhagentIssuer = nil, "" }, http.StatusUnauthorized, http.StatusOK},
		"no bound tokens":  {func(cfg *EndpointConfig) { cfg.Credentials = nil }, http.StatusOK, http.StatusUnauthorized},
		"no public URL":    {func(cfg *EndpointConfig) { cfg.URLs = nil }, http.StatusUnauthorized, http.StatusUnauthorized},
		"no issuer to ask": {func(cfg *EndpointConfig) { cfg.WhagentIssuer = "" }, http.StatusOK, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			h := newEndpointAgentHarness(t, tc.configure)
			assert.Equal(t, tc.wantAgent, h.whoami(target, h.token(t, []string{endpointTestBase + target})).Code, "agent")
			assert.Equal(t, tc.wantPerson, h.whoami(target, person(t, h)).Code, "person")

			foreign := endpointAgentToken(t, h.key, endpointAgentClaims([]string{endpointTestBase + target}, map[string]any{"iss": "https://elsewhere.example.test"}))
			assert.Equal(t, http.StatusUnauthorized, h.whoami(target, foreign).Code, "another issuer's token")
		})
	}
}

func TestEndpointAgent_OtherRefusalsStillApply(t *testing.T) {
	h := newEndpointAgentHarness(t)
	token := h.token(t, []string{endpointAgentMCP})

	assert.Equal(t, http.StatusBadRequest, h.whoami("/mcp?personas=nope", token).Code)

	r := endpointListRequest("/mcp", token)
	r.Header.Set("Mcp-Session-Id", "invented")
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Empty(t, h.served)
}

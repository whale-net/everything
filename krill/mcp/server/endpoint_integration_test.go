//go:build integration

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/identity"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcp/tools"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	endpointIssuer     = "https://krill-ui.example.test"
	endpointMetaPath   = "/.well-known/oauth-protected-resource"
	endpointHumanIss   = "https://keycloak.example.test/realms/humans"
	endpointHumanSub   = "human-1"
	endpointSessionHdr = "Mcp-Session-Id"
)

// endpointPersonas are the filter's personas. Each was once a URL of its own,
// /mcp/<persona>.
var endpointPersonas = []string{"spec", "design", "work", "ops"}

// endpointWorld is the MCP server as main.go wires it, on real Postgres and
// real HTTP. The unbound store and the whagent-net signer make tokens that it
// must refuse.
type endpointWorld struct {
	base     string // the public URL, which is also where the server listens
	pool     *pgxpool.Pool
	entities *store.Store
	bound    auth.BoundCredentialStore
	unbound  auth.CredentialStore
	signer   *whagent.Signer
	identity string
	world    world
	catalog  *tools.Catalog
}

// newEndpointWorld applies configure to the settings of the one pool that the
// server uses.
func newEndpointWorld(t *testing.T, configure ...func(*pgxpool.Config)) *endpointWorld {
	t.Helper()
	ctx := t.Context()
	entities, pool := newTestStore(t)
	if len(configure) > 0 {
		cfg := pool.Config()
		for _, f := range configure {
			f(cfg)
		}
		configured, err := pgxpool.NewWithConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(configured.Close)
		entities, pool = store.New(configured), configured
	}
	scopeID := createScope(t, ctx, pool, "whale-net/krill-mcp-endpoint-test")
	w := &endpointWorld{pool: pool, entities: entities, world: seedWorld(t, ctx, entities, scopeID)}

	var err error
	w.bound, err = auth.NewBoundCredentialStore(ctx, auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	w.unbound, err = auth.NewCredentialStore(ctx, auth.StoreConfig{Pool: pool, PersonaColumn: "persona"})
	require.NoError(t, err)
	w.identity, err = identity.Encode(endpointHumanIss, endpointHumanSub)
	require.NoError(t, err)

	const whagentIssuer = "https://whagent.example.test"
	signer, verifier := newTestWhagentVerifier(t, whagentIssuer)
	w.signer = signer

	sessions := store.NewSessionStore(pool)
	querier := slice.NewQuerier(entities)
	assembler := work.NewAssembler(entities.Tasks(), querier)

	ts := httptest.NewUnstartedServer(nil)
	w.base = "http://" + ts.Listener.Addr().String()

	urls, err := mcpurl.New(w.base)
	require.NoError(t, err)
	w.catalog = tools.NewCatalog(entities, sessions, assembler, querier)
	ts.Config.Handler = mcpobs.NewHTTPHandler(server.NewHandler(server.EndpointConfig{
		Servers:             w.catalog.Server,
		Credentials:         w.bound,
		Whagent:             verifier,
		WhagentIssuer:       whagentIssuer,
		URLs:                urls,
		AuthorizationServer: endpointIssuer,
	}), "krill-mcp")
	ts.Start()
	t.Cleanup(ts.Close)
	return w
}

// url is the /mcp URL with the raw query, which starts with "?" or is empty.
func (w *endpointWorld) url(query string) string { return w.base + "/mcp" + query }

func (w *endpointWorld) mintBound(t *testing.T, persona, canonicalURL string) (string, auth.BoundCredential) {
	t.Helper()
	token, cred, err := w.bound.MintBound(auth.WithPersona(t.Context(), persona), w.identity, canonicalURL)
	require.NoError(t, err)
	return token, cred
}

func (w *endpointWorld) mintUnbound(t *testing.T) string {
	t.Helper()
	token, _, err := w.unbound.Mint(auth.WithPersona(t.Context(), "swarm_operator"), w.identity)
	require.NoError(t, err)
	return token
}

// post sends one JSON-RPC call to rawURL, whose query goes out exactly as
// written, and returns the closed response and its body.
func (w *endpointWorld) post(t *testing.T, rawURL, token, method, params string, header http.Header) (*http.Response, string) {
	t.Helper()
	path, query, hasQuery := strings.Cut(rawURL, "?")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, path,
		strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
	require.NoError(t, err)
	req.URL.RawQuery, req.URL.ForceQuery = query, hasQuery
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(body)
}

func (w *endpointWorld) listStatus(t *testing.T, rawURL, token string) int {
	t.Helper()
	resp, _ := w.post(t, rawURL, token, "tools/list", `{}`, nil)
	return resp.StatusCode
}

func endpointToolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	var names []string
	for tool, err := range cs.Tools(t.Context(), nil) {
		require.NoError(t, err)
		names = append(names, tool.Name)
	}
	return names
}

// dbState digests every table's rows, except the credential tables, whose
// last_used_at moves with every accepted call.
func (w *endpointWorld) dbState(t *testing.T) map[string]string {
	t.Helper()
	rows, err := w.pool.Query(t.Context(), `SELECT tablename FROM pg_tables
		WHERE schemaname = 'public' AND tablename NOT IN ('mcp_credential', 'mcp_bound_credential')`)
	require.NoError(t, err)
	var tables []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, rows.Err())
	require.Contains(t, tables, "krill_session")

	state := map[string]string{}
	for _, table := range tables {
		var digest string
		require.NoError(t, w.pool.QueryRow(t.Context(),
			`SELECT count(*) || ':' || md5(coalesce(string_agg(r::text, E'\n' ORDER BY r::text), '')) FROM "`+table+`" r`).Scan(&digest))
		state[table] = digest
	}
	return state
}

// isPureRead tells a read from its name; get_backlog may create its bucket.
func isPureRead(tool string) bool {
	if tool == "get_backlog" {
		return false
	}
	for _, prefix := range []string{"get_", "list_", "count_", "console_"} {
		if strings.HasPrefix(tool, prefix) {
			return true
		}
	}
	return false
}

// bundleToolNames lists the tools each persona's bundle registers.
func bundleToolNames(t *testing.T, w *endpointWorld) map[string][]string {
	t.Helper()
	sessions, querier := store.NewSessionStore(w.pool), slice.NewQuerier(w.entities)
	assembler := work.NewAssembler(w.entities.Tasks(), querier)
	out := map[string][]string{}
	for persona, register := range map[string]func(*server.Registry){
		"spec":   func(reg *server.Registry) { tools.RegisterAll(reg, querier) },
		"design": func(reg *server.Registry) { tools.RegisterDesignSurface(reg, w.entities, sessions, assembler, querier) },
		"work":   func(reg *server.Registry) { tools.RegisterWorkAll(reg, w.entities, sessions, assembler, querier) },
		"ops":    func(reg *server.Registry) { tools.RegisterOpsSurface(reg, w.entities, sessions, assembler) },
	} {
		srv := mcp.NewServer(server.Implementation, nil)
		register(server.NewRegistry(srv))
		serverTransport, clientTransport := mcp.NewInMemoryTransports()
		_, err := srv.Connect(t.Context(), serverTransport, nil)
		require.NoError(t, err)
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(t.Context(), clientTransport, nil)
		require.NoError(t, err)
		out[persona] = endpointToolNames(t, cs)
		_ = cs.Close()
	}
	return out
}

func TestEndpointHTTP_EachURLServesExactlyItsTools(t *testing.T) {
	w := newEndpointWorld(t)

	offered := bundleToolNames(t, w)
	every := map[string]bool{"init_session": true, "get_scope": true, "list_products": true}
	for _, names := range offered {
		require.NotEmpty(t, names)
		for _, name := range names {
			every[name] = true
		}
	}

	for _, tc := range []struct {
		query    string
		personas []string
		readOnly bool
		session  bool
	}{
		{"", endpointPersonas, false, true},
		{"?personas=spec", []string{"spec"}, false, false},
		{"?personas=design", []string{"design"}, false, true},
		{"?personas=work", []string{"work"}, false, true},
		{"?personas=ops", []string{"ops"}, false, true},
		{"?personas=ops,spec", []string{"ops", "spec"}, false, true},
		{"?mode=readonly", endpointPersonas, true, false},
		{"?mode=readonly&personas=work", []string{"work"}, true, false},
	} {
		t.Run("/mcp"+tc.query, func(t *testing.T) {
			want := map[string]bool{"get_scope": true, "list_products": true}
			if tc.session {
				want["init_session"] = true
			}
			for _, persona := range tc.personas {
				for _, name := range offered[persona] {
					if !tc.readOnly || isPureRead(name) {
						want[name] = true
					}
				}
			}
			var wantNames []string
			for name := range want {
				wantNames = append(wantNames, name)
			}

			token, _ := w.mintBound(t, "swarm_operator", w.url(tc.query))
			cs, err := connectTo(t, w.url(tc.query), token)
			require.NoError(t, err)
			// ElementsMatch counts, so a tool listed twice fails too.
			require.ElementsMatch(t, wantNames, endpointToolNames(t, cs))

			// Raw calls: the SDK client closes itself after an unknown tool, so
			// every later call would fail without being sent.
			call := func(name, args string) string {
				_, body := w.post(t, w.url(tc.query), token, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args), nil)
				return body
			}
			before := w.dbState(t)
			for name := range every {
				if want[name] {
					continue
				}
				args := `{}`
				if name == "get_backlog" { // creates the bucket if it runs
					args = fmt.Sprintf(`{"product_id":%q}`, w.world.Product.ID)
				}
				assert.Contains(t, call(name, args), "unknown tool", name)
			}
			assert.Equal(t, before, w.dbState(t), "a call outside the set must write nothing")

			// Without arguments a listed tool may fail, but it is there.
			for name := range want {
				body := call(name, `{}`)
				assert.Contains(t, body, `"id":1`, name)
				assert.NotContains(t, body, "unknown tool", name)
			}
		})
	}
}

func TestEndpointHTTP_InvalidFilterIs400WithAndWithoutToken(t *testing.T) {
	w := newEndpointWorld(t)
	good, _ := w.mintBound(t, "swarm_operator", w.url(""))
	unbound := w.mintUnbound(t)

	for query, part := range map[string]string{
		"?personas=nope":                "nope",
		"?personas=Spec":                "Spec",
		"?personas=spec,nope":           "nope",
		"?mode=write":                   "write",
		"?personas=":                    "personas",
		"?personas":                     "personas",
		"?mode=":                        "mode",
		"?personas=spec,":               "personas",
		"?personas=spec&personas=ops":   "personas",
		"?personas=spec&%70ersonas=ops": "personas",
		"?mode=readonly&mode=readonly":  "mode",
		"?debug=1":                      "debug",
		"?mode=readonly&debug=1":        "debug",
		"?personas=%zz":                 "%zz",
		"?personas=spec&":               "empty query parameter",
	} {
		t.Run(query, func(t *testing.T) {
			for _, token := range []string{"", good, unbound} {
				resp, body := w.post(t, w.url(query), token, "tools/list", `{}`, nil)
				assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
				assert.Contains(t, body, part)
				assert.NotContains(t, body, "get_scope")
			}
		})
	}
}

func TestEndpointHTTP_TokenWorksOnlyAtItsOwnURL(t *testing.T) {
	w := newEndpointWorld(t)
	ctx := t.Context()

	queries := []string{"", "?personas=spec", "?personas=spec,work", "?mode=readonly", "?mode=readonly&personas=spec"}
	for _, boundTo := range queries {
		token, _ := w.mintBound(t, "swarm_operator", w.url(boundTo))
		for _, requested := range queries {
			want := http.StatusUnauthorized
			if requested == boundTo {
				want = http.StatusOK
			}
			assert.Equal(t, want, w.listStatus(t, w.url(requested), token), "token for /mcp%s at /mcp%s", boundTo, requested)
		}
	}

	revoked, cred := w.mintBound(t, "swarm_operator", w.url(""))
	require.NoError(t, w.bound.Revoke(ctx, cred.ID, w.identity))
	expired, cred := w.mintBound(t, "swarm_operator", w.url(""))
	_, err := w.pool.Exec(ctx, `UPDATE mcp_bound_credential SET expires_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, cred.ID)
	require.NoError(t, err)
	unbound, agent := w.mintUnbound(t), mintWhagentToken(t, w.signer, "human-e2e-1")

	for name, token := range map[string]string{
		"none": "", "unknown": strings.Repeat("0", 64), "unbound": unbound, "whagent": agent, "revoked": revoked, "expired": expired,
	} {
		for _, query := range queries {
			assert.Equal(t, http.StatusUnauthorized, w.listStatus(t, w.url(query), token), "%s token at /mcp%s", name, query)
		}
	}
}

// The four URLs the server used to serve are gone, whatever token is sent.
func TestEndpointHTTP_RemovedURLsAre404(t *testing.T) {
	w := newEndpointWorld(t)
	unfiltered, _ := w.mintBound(t, "swarm_operator", w.url(""))
	for _, persona := range endpointPersonas {
		filtered, _ := w.mintBound(t, "swarm_operator", w.url("?personas="+persona))
		itself, _ := w.mintBound(t, "swarm_operator", w.url("/"+persona))
		for name, token := range map[string]string{
			"none": "", "unknown": strings.Repeat("0", 64), "unbound": w.mintUnbound(t), "whagent": mintWhagentToken(t, w.signer, "human-e2e-1"),
			"unfiltered": unfiltered, "filtered": filtered, "bound to it": itself,
		} {
			for _, query := range []string{"", "?mode=readonly"} {
				resp, body := w.post(t, w.url("/"+persona+query), token, "tools/list", `{}`, nil)
				assert.Equal(t, http.StatusNotFound, resp.StatusCode, "%s token at /mcp/%s%s", name, persona, query)
				assert.Empty(t, resp.Header.Values("WWW-Authenticate"))
				assert.NotContains(t, body, "get_")
			}
		}
	}
}

func TestEndpointHTTP_EquivalentSpellingsAcceptTheSameToken(t *testing.T) {
	w := newEndpointWorld(t)
	filtered, _ := w.mintBound(t, "swarm_operator", w.url("?mode=readonly&personas=spec,work"))
	for _, query := range []string{
		"?mode=readonly&personas=spec,work",
		"?personas=work,spec&mode=readonly",
		"?personas=spec,work,spec&mode=readonly",
		"?personas=spec%2Cwork&mode=readonly",
		"?%70ersonas=%73pec,work&mode=readonly",
	} {
		assert.Equal(t, http.StatusOK, w.listStatus(t, w.url(query), filtered), query)
	}
	unfiltered, _ := w.mintBound(t, "swarm_operator", w.url(""))
	assert.Equal(t, http.StatusOK, w.listStatus(t, w.url("?"), unfiltered), "nothing after the ? is unfiltered")
}

func endpointChallenge(t *testing.T, resp *http.Response) string {
	t.Helper()
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	challenges, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	require.NoError(t, err)
	require.Len(t, challenges, 1)
	return challenges[0].Params["resource_metadata"]
}

func TestEndpointHTTP_ChallengeLeadsToTheRequestedURL(t *testing.T) {
	w := newEndpointWorld(t)
	for _, query := range []string{
		"", "?", "?personas=spec", "?mode=readonly&personas=spec,work",
		// Not canonical: clients compare with what they wrote.
		"?personas=work,spec&mode=readonly", "?personas=ops%2Cspec",
	} {
		t.Run("/mcp"+query, func(t *testing.T) {
			resp, _ := w.post(t, w.url(query), "", "tools/list", `{}`, nil)
			metaURL := endpointChallenge(t, resp)
			assert.Equal(t, w.base+endpointMetaPath+"/mcp"+query, metaURL)
			// The SDK's client refuses a resource that differs from the URL.
			meta, err := oauthex.GetProtectedResourceMetadata(t.Context(), metaURL, w.url(query), http.DefaultClient)
			require.NoError(t, err)
			assert.Equal(t, []string{endpointIssuer}, meta.AuthorizationServers)
		})
	}
}

func TestEndpointHTTP_SessionIDsAreNeverIssuedOrAccepted(t *testing.T) {
	w := newEndpointWorld(t)
	wide, _ := w.mintBound(t, "swarm_operator", w.url(""))
	narrow, _ := w.mintBound(t, "swarm_operator", w.url("?personas=work"))
	const initialize = `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}`

	resp, _ := w.post(t, w.url(""), wide, "initialize", initialize, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, resp.Header.Values(endpointSessionHdr), "no session id is issued")

	before := w.dbState(t)
	for _, id := range []string{"invented", ""} {
		for rawURL, token := range map[string]string{w.url(""): wide, w.url("?personas=work"): narrow} {
			resp, _ := w.post(t, rawURL, token, "tools/call", `{"name":"init_session","arguments":{}}`,
				http.Header{endpointSessionHdr: {id}})
			assert.Equal(t, http.StatusNotFound, resp.StatusCode, "session id %q", id)
		}
	}
	assert.Equal(t, before, w.dbState(t), "no tool may run")

	// The same call without the header does run, so the 404s stopped it.
	resp, body := w.post(t, w.url("?personas=work"), narrow, "tools/call", `{"name":"init_session","arguments":{}}`, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "session_id")
	assert.NotEqual(t, before["krill_session"], w.dbState(t)["krill_session"])
}

func TestEndpointHTTP_IdentityAndPersonaComeFromTheToken(t *testing.T) {
	w := newEndpointWorld(t)
	ctx := context.Background()
	call := func(persona, tool string) *mcp.CallToolResult {
		token, _ := w.mintBound(t, persona, w.url(""))
		cs, err := connectTo(t, w.url(""), token)
		require.NoError(t, err)
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{}})
		require.NoError(t, err)
		return res
	}

	res := call("swarm_operator", "init_session")
	require.False(t, res.IsError, "%v", res.Content)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out struct {
		SessionID string `json:"session_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	var iss, sub, kind string
	require.NoError(t, w.pool.QueryRow(ctx, `SELECT acting_iss, acting_sub, acting_kind FROM krill_session WHERE id = $1`, out.SessionID).Scan(&iss, &sub, &kind))
	assert.Equal(t, []string{endpointHumanIss, endpointHumanSub, "human"}, []string{iss, sub, kind})

	assert.True(t, call("reader", "init_session").IsError, "a reader may not write")
	assert.False(t, call("reader", "get_scope").IsError, "a reader may read")
}

// The URL a token must be bound to never comes from the request's host.
func TestEndpointHTTP_HostHeaderIsIgnored(t *testing.T) {
	w := newEndpointWorld(t)
	token, _ := w.mintBound(t, "swarm_operator", w.url(""))
	u, err := url.Parse(w.base)
	require.NoError(t, err)
	otherHost := "localhost:" + u.Port()
	forOtherHost, _ := w.mintBound(t, "swarm_operator", "http://"+otherHost+"/mcp")

	status := func(token string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, w.url(""), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		require.NoError(t, err)
		req.Host = otherHost
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			assert.True(t, slices.ContainsFunc(resp.Header.Values("WWW-Authenticate"), func(v string) bool { return strings.Contains(v, w.base) }))
		}
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, status(token))
	assert.Equal(t, http.StatusUnauthorized, status(forOtherHost))
}

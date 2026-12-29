package main

import (
	"context"
	"encoding/base64"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/api/authdoor"
	"github.com/whale-net/everything/krill/caller"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/auth/authtest"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// registeredRoutes lists every "METHOD /path" pattern setupRoutes registers.
// Literal patterns come from routes.go's AST; the one loop-built family
// (per-entity notes reads) is listed explicitly, and any other computed
// pattern fails the test so a new route cannot slip past enforcement.
func registeredRoutes(t *testing.T) []string {
	f, err := parser.ParseFile(token.NewFileSet(), "routes.go", nil, 0)
	require.NoError(t, err)
	var patterns []string
	computed := 0
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "mux" || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		if lit, ok := call.Args[0].(*ast.BasicLit); ok {
			p, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)
			patterns = append(patterns, p)
		} else {
			computed++
		}
		return true
	})
	require.Equal(t, 1, computed, "unexpected computed route pattern; list it in registeredRoutes")
	for _, prefix := range []string{"products", "feature-sets", "features", "requirements", "load-bearing-decisions"} {
		patterns = append(patterns, "GET /"+prefix+"/{id}/notes")
	}
	require.Greater(t, len(patterns), 60)
	return patterns
}

const (
	testIssuer   = "https://kc.example/realms/x"
	testDevToken = "dev-secret"
)

// keycloak accepts any JWT the door routes to it and gives it these roles.
type keycloak struct{ roles []string }

func (k keycloak) Verify(context.Context, string) (*grpcauth.Claims, error) {
	return &grpcauth.Claims{Issuer: testIssuer, Subject: "u1", Roles: k.roles}, nil
}

func jwtFrom(iss string) string {
	e := base64.RawURLEncoding.EncodeToString
	return e([]byte(`{"alg":"ES256"}`)) + "." + e([]byte(`{"sub":"u1","iss":"`+iss+`"}`)) + ".sig"
}

// doorConfig gives every Keycloak token the named realm roles.
func doorConfig(roles ...string) authdoor.Config {
	return authdoor.Config{
		OIDC:       keycloak{roles: roles},
		OIDCIssuer: testIssuer,
		Roles:      server.RoleConfig{OperatorRole: "op", ReaderRole: "ro"},
		DevToken:   testDevToken,
	}
}

func realMux(t *testing.T) *http.ServeMux {
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	mux := http.NewServeMux()
	setupRoutes(mux, pool, "", func(r *http.Request) (caller.Identity, bool) {
		c, ok := authdoor.FromContext(r.Context())
		return c.Identity, ok
	})
	return mux
}

func request(pattern, token string) *http.Request {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		method, path = http.MethodGet, pattern
	}
	r := httptest.NewRequest(method, strings.ReplaceAll(path, "{id}", "x"), nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

// serve runs one request through the door; reached reports whether it got past.
func serve(cfg authdoor.Config, r *http.Request) (code int, reached bool) {
	h := authdoor.Middleware(cfg)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Code, reached
}

// protectedRoutes is every registered route except the health probe.
func protectedRoutes(t *testing.T) []string {
	mux := realMux(t)
	var routes []string
	for _, p := range registeredRoutes(t) {
		if _, matched := mux.Handler(request(p, "")); matched == "" {
			t.Fatalf("%s: not served by the real mux", p)
		}
		if p != "/healthz" {
			routes = append(routes, p)
		}
	}
	return routes
}

func TestEveryRouteRefusesAllButKeycloakTokens(t *testing.T) {
	const resource = "https://krill.example/mcp?personas=work"
	store := authtest.NewBoundCredentialStore()
	bound, _, err := store.MintBound(auth.WithPersona(t.Context(), string(server.PersonaSwarmOperator)), testIssuer+"|u1", resource)
	require.NoError(t, err)
	_, _, err = store.Verify(t.Context(), bound, resource)
	require.NoError(t, err, "the token must be valid at its own URL")

	// An unbound credential is random hex: its role is stored with its hash,
	// so the token itself carries none.
	unbound := func(fill string) string { return strings.Repeat(fill, 64) }
	// Keycloak would grant operator, so only the door's routing can refuse.
	cfg := doorConfig("op")
	for name, token := range map[string]string{
		"missing":                  "",
		"unbound operator":         unbound("a"),
		"unbound reader":           unbound("b"),
		"bound":                    bound,
		"whagent jwt":              jwtFrom("https://whagent.example"),
		"other issuer jwt":         jwtFrom("https://other.example/realms/x"),
		"issuer with a slash more": jwtFrom(testIssuer + "/"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, p := range protectedRoutes(t) {
				code, reached := serve(cfg, request(p, token))
				require.Equal(t, 401, code, p)
				require.False(t, reached, p)
			}
		})
	}
}

func TestEveryRouteEnforcesRole(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cfg         authdoor.Config
		token       string
		read, write int
	}{
		{"keycloak operator", doorConfig("op"), jwtFrom(testIssuer), 200, 200},
		{"keycloak reader", doorConfig("ro"), jwtFrom(testIssuer), 200, 403},
		{"keycloak no role", doorConfig(), jwtFrom(testIssuer), 403, 403},
		{"dev token", doorConfig(), testDevToken, 200, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range protectedRoutes(t) {
				r := request(p, tc.token)
				want := tc.write
				if r.Method == http.MethodGet {
					want = tc.read
				}
				code, reached := serve(tc.cfg, r)
				require.Equal(t, want, code, p)
				require.Equal(t, want == 200, reached, p)
			}
		})
	}
}

func TestProbesStayOpen(t *testing.T) {
	for _, p := range []string{"/healthz", "/readyz"} {
		_, reached := serve(doorConfig(), request(p, ""))
		require.True(t, reached, p)
	}
}

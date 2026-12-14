package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
)

// Task #2279: FR3/FR16 retirement of "/sgc/" (deployment list) and
// "/sgc/<id>" (SGC detail) into permanent redirects, plus their
// deployment-first equivalents "/deployments" and "/deployments/<id>"
// (amendment A3). See handlers_deployment_redirects.go for the handlers
// under test.

// fakeRedirectAPIClient is a dedicated fake for this file, mirroring the
// established per-file-fake convention (handlers_sgc_env_test.go,
// deployment_actions_acceptance_test.go
// each keep their own rather than sharing handlers_sgc_test.go's
// fakeManManAPIClient) -- this one's shape (configurable SGC -> GameConfig
// -> Game hop, with independent per-hop error injection) is specific to
// the two-hop lookup amendment A1 requires and isn't needed anywhere else.
type fakeRedirectAPIClient struct {
	manmanpb.ManManAPIClient

	sgc              *manmanpb.ServerGameConfig
	getSGCErr        error
	gameConfig       *manmanpb.GameConfig
	getGameConfigErr error
	game             *manmanpb.Game
	getGameErr       error
}

func (f *fakeRedirectAPIClient) GetServerGameConfig(ctx context.Context, in *manmanpb.GetServerGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetServerGameConfigResponse, error) {
	if f.getSGCErr != nil {
		return nil, f.getSGCErr
	}
	return &manmanpb.GetServerGameConfigResponse{Config: f.sgc}, nil
}

func (f *fakeRedirectAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	if f.getGameConfigErr != nil {
		return nil, f.getGameConfigErr
	}
	return &manmanpb.GetGameConfigResponse{Config: f.gameConfig}, nil
}

func (f *fakeRedirectAPIClient) GetGame(ctx context.Context, in *manmanpb.GetGameRequest, opts ...grpc.CallOption) (*manmanpb.GetGameResponse, error) {
	if f.getGameErr != nil {
		return nil, f.getGameErr
	}
	return &manmanpb.GetGameResponse{Game: f.game}, nil
}

// ListServers and ListGames back the page handlers and
// handleWorkshopSearch respectively -- both reached by
// TestRetainedWorkshopAndAPISessionsEndpoints_NotRedirected's "/workshop/search"
// case below (task #2372's validation gap: retained pages must still
// render, not just route). Every other case in that sweep short-circuits
// on a missing required query param before ever reaching app.grpc, so
// these two are the only additions this file's fake needs.
func (f *fakeRedirectAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{}, nil
}

func (f *fakeRedirectAPIClient) ListGames(ctx context.Context, in *manmanpb.ListGamesRequest, opts ...grpc.CallOption) (*manmanpb.ListGamesResponse, error) {
	return &manmanpb.ListGamesResponse{}, nil
}

// fakeRedirectWorkshopServiceClient is this file's WorkshopServiceClient
// counterpart to fakeRedirectAPIClient, following
// handlers_sgc_test.go's fakeWorkshopServiceClient convention (embed the
// nil interface, override only what the exercised call graph reaches).
// It backs the same "/workshop/search" and "/workshop/conflicts" sweep
// cases: both call app.grpc's workshop-scoped wrappers unconditionally
// (no query-param short-circuit), so they need a non-nil workshop client
// wired in, unlike every other retained-endpoint case in the sweep.
type fakeRedirectWorkshopServiceClient struct {
	manmanpb.WorkshopServiceClient
}

func (f *fakeRedirectWorkshopServiceClient) ListAddons(ctx context.Context, in *manmanpb.ListAddonsRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonsResponse, error) {
	return &manmanpb.ListAddonsResponse{}, nil
}

func (f *fakeRedirectWorkshopServiceClient) ListLibraries(ctx context.Context, in *manmanpb.ListLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListLibrariesResponse, error) {
	return &manmanpb.ListLibrariesResponse{}, nil
}

func (f *fakeRedirectWorkshopServiceClient) ListLibraryMigrationConflicts(ctx context.Context, in *manmanpb.ListLibraryMigrationConflictsRequest, opts ...grpc.CallOption) (*manmanpb.ListLibraryMigrationConflictsResponse, error) {
	return &manmanpb.ListLibraryMigrationConflictsResponse{}, nil
}

// newRedirectTestApp builds a real *App and *http.ServeMux from
// (*App).setupRoutes, with a real htmxauth.Authenticator in AuthModeNone
// (auto-authenticates every request, mirroring local dev -- same technique
// deployment_actions_acceptance_test.go's newAcceptanceFixture uses) so
// these tests exercise the actual route registration and auth wrapping a
// browser would hit, without constructing a session cookie.
func newRedirectTestApp(t *testing.T, api *fakeRedirectAPIClient, workshop ...*fakeRedirectWorkshopServiceClient) (*App, *http.ServeMux) {
	t.Helper()

	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "redirect-test-secret-at-least-32-bytes-long",
		SessionName:   "manmanv2_ui_redirect_test_session",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	control := &ControlClient{api: api}
	if len(workshop) > 0 {
		control.workshop = workshop[0]
	}

	app := &App{
		auth: auth,
		grpc: control,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return app, mux
}

func doRedirectGet(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

// TestSGCListRedirect_PermanentToGames covers FR16's first disposition:
// "/sgc/" (the deployment list) permanently redirects to "/games". There
// never was a real list page to preserve an identifier for (NFR8's
// "preserve identifiers" clause only bites the detail redirect below).
func TestSGCListRedirect_PermanentToGames(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	w := doRedirectGet(mux, "/sgc/")
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d (permanent redirect, NFR8)", w.Code, http.StatusMovedPermanently)
	}
	if loc := w.Header().Get("Location"); loc != "/games" {
		t.Errorf("Location = %q, want /games", loc)
	}
}

// TestSGCDetailRedirect_PermanentToGamesWithExpand covers FR16's second
// disposition plus amendment A1's two-hop lookup: "/sgc/<id>" permanently
// redirects to "/games?expand=<game_id>", where game_id is resolved via
// ServerGameConfig -> GameConfig -> Game (ServerGameConfig itself carries
// no game_id -- see manmanv2/protos/messages.proto). NFR8: the redirect
// lands on the equivalent new view and preserves the deployment's
// identifier (as the expand param, not the raw SGC id).
func TestSGCDetailRedirect_PermanentToGamesWithExpand(t *testing.T) {
	api := &fakeRedirectAPIClient{
		sgc:        &manmanpb.ServerGameConfig{ServerGameConfigId: 42, GameConfigId: 7},
		gameConfig: &manmanpb.GameConfig{ConfigId: 7, GameId: 99},
		game:       &manmanpb.Game{GameId: 99, Name: "Vanilla"},
	}
	_, mux := newRedirectTestApp(t, api)

	w := doRedirectGet(mux, "/sgc/42")
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d (permanent redirect, NFR8)", w.Code, http.StatusMovedPermanently)
	}
	if loc := w.Header().Get("Location"); loc != "/games?expand=99" {
		t.Errorf("Location = %q, want /games?expand=99 (the resolved game, not the SGC or GameConfig id)", loc)
	}
}

// TestSGCDetailRedirect_A1FailurePaths covers amendment A1's required
// failure behaviour in full: SGC not found, the GameConfig hop failing,
// and the Game hop failing (game not found) must all redirect to plain
// "/games" with no expand parameter -- never an error response, and never
// dependent on the lookup succeeding (a permanent redirect must always
// succeed).
func TestSGCDetailRedirect_A1FailurePaths(t *testing.T) {
	cases := []struct {
		name string
		api  *fakeRedirectAPIClient
	}{
		{
			name: "SGC not found",
			api:  &fakeRedirectAPIClient{getSGCErr: context.DeadlineExceeded},
		},
		{
			name: "GameConfig hop fails",
			api: &fakeRedirectAPIClient{
				sgc:              &manmanpb.ServerGameConfig{ServerGameConfigId: 43, GameConfigId: 8},
				getGameConfigErr: context.DeadlineExceeded,
			},
		},
		{
			name: "Game not found",
			api: &fakeRedirectAPIClient{
				sgc:        &manmanpb.ServerGameConfig{ServerGameConfigId: 44, GameConfigId: 9},
				gameConfig: &manmanpb.GameConfig{ConfigId: 9, GameId: 100},
				getGameErr: context.DeadlineExceeded,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, mux := newRedirectTestApp(t, tc.api)

			w := doRedirectGet(mux, "/sgc/999")
			if w.Code != http.StatusMovedPermanently {
				t.Fatalf("status = %d, want %d -- a failed lookup must still redirect, never error", w.Code, http.StatusMovedPermanently)
			}
			loc := w.Header().Get("Location")
			if loc != "/games" {
				t.Errorf("Location = %q, want /games with no expand parameter (A1's fallback)", loc)
			}
		})
	}
}

// TestDeploymentsRoutes_MirrorSGCRedirects covers the bare "/deployments"
// list alias redirect; "/deployments/<id>" renders the Deployment page.
func TestDeploymentsRoutes_MirrorSGCRedirects(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})
		w := doRedirectGet(mux, "/deployments")
		if w.Code != http.StatusMovedPermanently {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusMovedPermanently)
		}
		if loc := w.Header().Get("Location"); loc != "/games" {
			t.Errorf("Location = %q, want /games", loc)
		}
	})
}

// TestSGCLibraryRoutes_RetiredIntoRedirect is this task's (M6 #2370, NFR1)
// replacement for the old A2 regression guard (TestSGCNonPageRoutes_
// NotSwallowedByRedirect / TestAddLibraryForm_StillPostsSuccessfully):
// "/sgc/add-library", "/sgc/remove-library" and
// "/sgc/api/available-libraries" no longer have their own mux
// registrations -- library attachment retired to GC scope, managed from
// the Games page panel (#2367) -- so a request to any of them now falls
// through to the "/sgc/" catch-all's redirect fallback (handleSGCRoutes ->
// handleSGCDetailRedirect) instead of 404ing or dispatching to a
// since-removed handler.
func TestSGCLibraryRoutes_RetiredIntoRedirect(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	for _, path := range []string{
		"/sgc/add-library",
		"/sgc/remove-library",
		"/sgc/api/available-libraries",
	} {
		t.Run(path, func(t *testing.T) {
			w := doRedirectGet(mux, path)
			if w.Code != http.StatusMovedPermanently {
				t.Fatalf("%s status = %d, want %d (redirected via the /sgc/ catch-all, not 404)", path, w.Code, http.StatusMovedPermanently)
			}
			if loc := w.Header().Get("Location"); loc != "/games" {
				t.Errorf("%s Location = %q, want /games", path, loc)
			}
		})
	}
}

// The tests below cover task #2372's own new redirects (FR16/FR17, M6 nav/
// disposition -- handlers_navigation_redirects.go) plus a sweep proving
// NFR6: every retained "/workshop/*" and "/api/sessions/*" endpoint these
// new redirects sit alongside still gets its normal (non-redirect)
// response, not caught by the new catch-all-shaped routes above it. This
// was a validation gap in this task's first Testing pass -- see #2372's
// validator comment.

// TestServersRoute_RendersServersPage covers the SPA Servers page taking
// over "/servers" and "/servers/<id>": both render (200), not redirect.
func TestServersRoute_RendersServersPage(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	for _, path := range []string{"/servers", "/servers/42"} {
		w := doRedirectGet(mux, path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body: %s", path, w.Code, w.Body.String())
		}
		if loc := w.Header().Get("Location"); loc != "" {
			t.Errorf("%s Location = %q, want no redirect", path, loc)
		}
	}
}

// TestInfrastructureRedirect_PermanentToServers covers the retired
// Infrastructure page: "/infrastructure" permanently redirects to
// "/servers", and "?manage=<id>" carries over as the selected host.
func TestInfrastructureRedirect_PermanentToServers(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	cases := map[string]string{
		"/infrastructure":           "/servers",
		"/infrastructure?manage=42": "/servers/42",
		"/infrastructure?manage=x":  "/servers",
		"/infrastructure?manage=-3": "/servers",
	}
	for path, wantLoc := range cases {
		w := doRedirectGet(mux, path)
		if w.Code != http.StatusMovedPermanently {
			t.Fatalf("%s status = %d, want %d", path, w.Code, http.StatusMovedPermanently)
		}
		if loc := w.Header().Get("Location"); loc != wantLoc {
			t.Errorf("%s Location = %q, want %q", path, loc, wantLoc)
		}
	}
}

// TestWorkshopLibraryRedirect_PermanentToWorkshop covers FR16's Workshop
// disposition: "/workshop/library" is the one pre-redesign Workshop entry
// point task #2362's replacement "/workshop" page fully absorbed (every
// other "/workshop/*" sub-route stays live -- see the sweep test below).
func TestWorkshopLibraryRedirect_PermanentToWorkshop(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	w := doRedirectGet(mux, "/workshop/library")
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d (permanent redirect, FR16)", w.Code, http.StatusMovedPermanently)
	}
	if loc := w.Header().Get("Location"); loc != "/workshop" {
		t.Errorf("Location = %q, want /workshop", loc)
	}
}

// TestSessionsRedirect_PermanentToActivity covers FR17: "/sessions" (the
// retired list page) permanently redirects to "/activity" (task #2271,
// M5). "/sessions/<id>" and its sub-routes are deliberately NOT part of
// this disposition -- see handlers_navigation_redirects.go's doc comment
// -- so they're exercised only as retained routes elsewhere, not here.
func TestSessionsRedirect_PermanentToActivity(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	w := doRedirectGet(mux, "/sessions")
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d (permanent redirect, FR17)", w.Code, http.StatusMovedPermanently)
	}
	if loc := w.Header().Get("Location"); loc != "/activity" {
		t.Errorf("Location = %q, want /activity", loc)
	}
}

// TestRetainedWorkshopAndAPISessionsEndpoints_NotRedirected is the NFR6
// sweep the issue's own Testing section calls for: every "/workshop/*" and
// "/api/sessions/*" endpoint this task did NOT retire must still dispatch
// to its own handler and return that handler's normal response, not get
// swallowed into "/workshop/library"'s or "/sessions"'s new redirect.
//
// Each case sends the minimal request that reaches a deterministic,
// grpc-independent response for its handler -- a GET with no query string
// hits every handler's own upfront validation (a required id param, or a
// POST-only method guard) before any RPC call, except "/workshop/conflicts",
// whose handler calls app.grpc unconditionally on every request; it uses
// the extra fakeRedirectWorkshopServiceClient
// fixture (with fakeRedirectAPIClient's added ListServers/ListGames) so
// it exercises a real successful render instead of a fixture panic. The
// wanted status per case is deliberately exact (never a bare "not 301")
// so a route wiring regression that changes a normal response's shape is
// caught here too, not just the redirect regression this task's own new
// code could introduce.
func TestRetainedWorkshopAndAPISessionsEndpoints_NotRedirected(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{}, &fakeRedirectWorkshopServiceClient{})

	cases := []struct {
		path       string
		wantStatus int
	}{
		// A plain GET of the Search tab fragment lands on the Libraries tab.
		{"/workshop/search", http.StatusSeeOther},
		// The retired installations page lands on the Installs tab.
		{"/workshop/installations", http.StatusSeeOther},
		// The retired cache page and Cache Blade land on the Host cache tab.
		{"/workshop/cache", http.StatusSeeOther},
		{"/workshop/cache-blade", http.StatusSeeOther},
		// Calls app.grpc unconditionally: real fixtures above back it to a
		// normal 200 render.
		{"/workshop/conflicts", http.StatusOK},

		// GET-servable handlers that 400 on their required id/param being
		// absent, without ever reaching app.grpc.
		{"/workshop/addon", http.StatusBadRequest},
		{"/workshop/library-detail", http.StatusBadRequest},
		{"/workshop/batch-status", http.StatusBadRequest},
		{"/api/sessions/historical-logs", http.StatusBadRequest},

		// POST-only action endpoints: a GET hits their method guard before
		// any param parsing or app.grpc call.
		{"/workshop/create-library", http.StatusMethodNotAllowed},
		{"/workshop/delete-library", http.StatusMethodNotAllowed},
		{"/workshop/add-addon-to-library", http.StatusMethodNotAllowed},
		{"/workshop/remove-addon-from-library", http.StatusMethodNotAllowed},
		{"/workshop/add-library-reference", http.StatusMethodNotAllowed},
		{"/workshop/remove-library-reference", http.StatusMethodNotAllowed},
		{"/workshop/install", http.StatusMethodNotAllowed},
		{"/workshop/remove", http.StatusMethodNotAllowed},
		{"/workshop/reset", http.StatusMethodNotAllowed},
		{"/workshop/update-addon-details", http.StatusMethodNotAllowed},
		{"/workshop/update-library", http.StatusMethodNotAllowed},
		{"/workshop/delete-addon", http.StatusMethodNotAllowed},
		{"/workshop/cache/verify", http.StatusMethodNotAllowed},
		{"/workshop/cache/evict", http.StatusMethodNotAllowed},
		{"/workshop/bulk-add-collection", http.StatusMethodNotAllowed},
		{"/workshop/batch-create-addons", http.StatusMethodNotAllowed},
		{"/workshop/conflicts/resolve", http.StatusMethodNotAllowed},

		// "/api/sessions/" is the subtree route behind
		// handleSessionStdin, a POST-only endpoint.
		{"/api/sessions/1", http.StatusMethodNotAllowed},

		// handleCheckActiveSession's no-param path writes a bare 200
		// without touching app.grpc.
		{"/api/sessions/check-active", http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			w := doRedirectGet(mux, tc.path)
			if w.Code == http.StatusMovedPermanently || w.Code == http.StatusFound {
				t.Fatalf("%s status = %d -- retained endpoint must not be caught by this task's new redirects (NFR6), Location = %q", tc.path, w.Code, w.Header().Get("Location"))
			}
			if w.Code != tc.wantStatus {
				t.Errorf("%s status = %d, want %d (normal response, NFR6)", tc.path, w.Code, tc.wantStatus)
			}
		})
	}
}

// setupRoutesRegisteredPatterns parses manmanv2/ui/main.go's AST (via the
// Bazel runfiles manifest, same technique as
// nfr5_bulk_env_write_guard_test.go and
// manmanv2/host/workshop/nfr7_dependency_guard_test.go) and returns every
// string literal pattern passed to mux.HandleFunc(...) inside
// (*App).setupRoutes. This is "enumerate from the mux" the only way
// actually available here: net/http.ServeMux exposes no route-enumeration
// API on the object itself (see main_test.go's manmanv2RouteTable doc
// comment), but its *registration code* is a fixed, parseable shape -- so
// deriving the list from that source, rather than hand-duplicating it a
// second time in this test, is what makes a future accidental route
// removal actually fail this test instead of silently going unnoticed.
func setupRoutesRegisteredPatterns(t *testing.T) []string {
	t.Helper()

	anchor, err := runfiles.Rlocation("_main/manmanv2/ui/main.go")
	if err != nil {
		t.Fatalf("runfiles.Rlocation(main.go): %v (is manmanv2/ui's ui_test data glob still present?)", err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, anchor, nil, 0)
	if err != nil {
		t.Fatalf("ParseFile(%s): %v", anchor, err)
	}

	var patterns []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "HandleFunc" {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != "mux" {
			return true
		}
		if len(call.Args) == 0 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		pattern, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("unquoting mux.HandleFunc pattern literal %s: %v", lit.Value, err)
		}
		patterns = append(patterns, pattern)
		return true
	})

	if len(patterns) == 0 {
		t.Fatalf("discovered zero mux.HandleFunc(...) registrations in %s -- guard is not checking anything", anchor)
	}
	return patterns
}

// probePathForPattern derives a concrete request path that
// http.ServeMux(1.22+)'s longest-pattern-wins dispatch sends to exactly
// this pattern: exact patterns (no trailing slash) are used verbatim;
// subtree patterns (trailing slash) get one extra path segment appended,
// mirroring manmanv2RouteTable's existing hand-picked probes (main_test.go)
// for the same shape of pattern.
func probePathForPattern(pattern string) string {
	if strings.HasSuffix(pattern, "/") {
		return pattern + "1"
	}
	return pattern
}

// TestAC6_EveryRegisteredRouteReachable is the AC6 reachability sweep:
// every route setupRoutes registers must resolve to its own pattern (not
// http.NotFoundHandler's empty pattern, and not some broader pattern that
// swallowed it -- the general form of the A2 regression above) when
// probed. This only resolves routing (mux.Handler, which does not invoke
// the handler), not full handler execution -- deliberately: a generic
// probe can't supply every handler's specific backend fixtures, and what
// AC6 actually guards against is a route silently disappearing from
// setupRoutes, not a specific handler's business logic.
func TestAC6_EveryRegisteredRouteReachable(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})

	for _, pattern := range setupRoutesRegisteredPatterns(t) {
		pattern := pattern
		t.Run(pattern, func(t *testing.T) {
			probe := probePathForPattern(pattern)
			req := httptest.NewRequest(http.MethodGet, probe, nil)
			_, gotPattern := mux.Handler(req)
			if gotPattern == "" {
				t.Fatalf("probe %q for registered pattern %q resolved to no route (404) -- AC6: nothing on FR16's disposition list may become unreachable", probe, pattern)
			}
			if gotPattern != pattern {
				t.Errorf("probe %q for registered pattern %q resolved to pattern %q instead -- a broader route is swallowing it", probe, pattern, gotPattern)
			}
		})
	}
}

// Retired Deployment Settings blade fragments and /sgc/ blade writes go to
// the Deployment page's Settings tab; a missing or bad id goes to /games.
func TestRetiredDeploymentSettingsURLs_RedirectToSettingsTab(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})
	cases := []struct {
		method, path, want string
		code               int
	}{
		{http.MethodGet, "/deployment-settings/7/env", "/deployments/7?tab=settings", http.StatusMovedPermanently},
		{http.MethodGet, "/deployment-settings/7/ports", "/deployments/7?tab=settings", http.StatusMovedPermanently},
		{http.MethodGet, "/deployment-settings/7", "/deployments/7?tab=settings", http.StatusMovedPermanently},
		{http.MethodPost, "/deployment-settings/7/ports/save", "/deployments/7?tab=settings", http.StatusSeeOther},
		{http.MethodGet, "/deployment-settings/", "/games", http.StatusMovedPermanently},
		{http.MethodGet, "/deployment-settings/abc/env", "/games", http.StatusMovedPermanently},
		{http.MethodGet, "/sgc/7/env/edit?key=A", "/deployments/7?tab=settings", http.StatusMovedPermanently},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.code || w.Header().Get("Location") != tc.want {
			t.Errorf("%s %s = %d %q, want %d %q", tc.method, tc.path, w.Code, w.Header().Get("Location"), tc.code, tc.want)
		}
	}
}

// The retired dashboard fragments are no longer served.
func TestDashboardFragments_Retired(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})
	for _, path := range []string{"/api/dashboard-summary", "/api/dashboard-sessions"} {
		if w := doRedirectGet(mux, path); w.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, w.Code)
		}
	}
}

// Routes retired with the legacy layout redirect to the page that replaced
// them: 301 for a GET, 303 for a stale form post, HX-Redirect for htmx.
func TestLegacyLayoutRoutes_RedirectToSupersedingPage(t *testing.T) {
	_, mux := newRedirectTestApp(t, &fakeRedirectAPIClient{})
	cases := []struct{ method, path, want string }{
		{http.MethodGet, "/docs/config-strategies", "/games"},
		{http.MethodGet, "/backups/configs", "/backups?tab=schedules"},
		{http.MethodGet, "/backups/configs/7/actions", "/backups?tab=schedules"},
		{http.MethodPost, "/backups/configs/7/actions/reorder", "/backups?tab=schedules"},
		{http.MethodGet, "/backups/trigger-form", "/backups"},
		{http.MethodGet, "/games/3/overview", "/games/3"},
		{http.MethodPost, "/games/3/overview/action", "/games/3"},
		{http.MethodGet, "/games/3/configs/9/editor", "/games/3/configs/9"},
		{http.MethodPost, "/games/3/configs/9/update-env", "/games/3/configs/9"},
		{http.MethodGet, "/games/x/configs/9/editor", "/games"},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			wantCode := http.StatusMovedPermanently
			if tc.method != http.MethodGet {
				wantCode = http.StatusSeeOther
			}
			if w.Code != wantCode || w.Header().Get("Location") != tc.want {
				t.Fatalf("got %d Location %q, want %d %q", w.Code, w.Header().Get("Location"), wantCode, tc.want)
			}

			req = httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("HX-Request", "true")
			w = httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if got := w.Header().Get("HX-Redirect"); got != tc.want {
				t.Errorf("htmx: HX-Redirect = %q, want %q", got, tc.want)
			}
		})
	}
}

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeGamesTreeAPIClient backs buildGamesTree's fleet-wide list calls plus
// the row actions the tree posts. Un-overridden methods panic on the nil
// embedded interface.
type fakeGamesTreeAPIClient struct {
	manmanpb.ManManAPIClient

	started   []int64
	triggered [][2]int64
	deployed  []*manmanpb.DeployGameConfigRequest
	deployErr error
	startErr  error
	listErr   error
	patchReqs []*manmanpb.ListConfigurationPatchesRequest
}

// ListConfigurationPatches serves deployment overrides: deployment 100
// overrides two env vars and one config file.
func (f *fakeGamesTreeAPIClient) ListConfigurationPatches(ctx context.Context, in *manmanpb.ListConfigurationPatchesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationPatchesResponse, error) {
	f.patchReqs = append(f.patchReqs, in)
	return &manmanpb.ListConfigurationPatchesResponse{Patches: []*manmanpb.ConfigurationPatch{
		{PatchId: 1, PatchLevel: "server_game_config", EntityId: 100, PatchFormat: "properties", PatchContent: "SERVER_PUBLIC=true\nMAX_PLAYERS=10\n"},
		{PatchId: 2, PatchLevel: "server_game_config", EntityId: 100, PatchFormat: "yaml_merge", PatchContent: "a: 1"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) DeployGameConfig(ctx context.Context, in *manmanpb.DeployGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.DeployGameConfigResponse, error) {
	f.deployed = append(f.deployed, in)
	if f.deployErr != nil {
		return nil, f.deployErr
	}
	return &manmanpb.DeployGameConfigResponse{Config: &manmanpb.ServerGameConfig{ServerGameConfigId: 100, ServerId: in.ServerId, GameConfigId: in.GameConfigId}}, nil
}

func (f *fakeGamesTreeAPIClient) ListGames(ctx context.Context, in *manmanpb.ListGamesRequest, opts ...grpc.CallOption) (*manmanpb.ListGamesResponse, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return &manmanpb.ListGamesResponse{Games: []*manmanpb.Game{
		{GameId: 1, Name: "Ark"},
		{GameId: 2, Name: "Valheim"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) ListGameConfigs(ctx context.Context, in *manmanpb.ListGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigsResponse, error) {
	return &manmanpb.ListGameConfigsResponse{Configs: []*manmanpb.GameConfig{
		{ConfigId: 10, GameId: 1, Name: "Vanilla"},
		{ConfigId: 20, GameId: 2, Name: "Hardcore"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	return &manmanpb.ListServerGameConfigsResponse{Configs: []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 100, ServerId: 7, GameConfigId: 10},
		{ServerGameConfigId: 200, ServerId: 7, GameConfigId: 20},
		{ServerGameConfigId: 201, ServerId: 8, GameConfigId: 20},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{Servers: []*manmanpb.Server{
		{ServerId: 7, Name: "alpha-box"},
		{ServerId: 8, Name: "zeta-box"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) ListSessions(ctx context.Context, in *manmanpb.ListSessionsRequest, opts ...grpc.CallOption) (*manmanpb.ListSessionsResponse, error) {
	return &manmanpb.ListSessionsResponse{Sessions: []*manmanpb.Session{
		{SessionId: 1, ServerGameConfigId: 100, Status: "running", StartedAt: 100},
		{SessionId: 2, ServerGameConfigId: 200, Status: "running", StartedAt: 100},
		{SessionId: 3, ServerGameConfigId: 201, Status: "crashed", StartedAt: 100},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) ListBackupConfigs(ctx context.Context, in *manmanpb.ListBackupConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupConfigsResponse, error) {
	return &manmanpb.ListBackupConfigsResponse{Items: []*manmanpb.BackupConfigListItem{
		{Config: &manmanpb.BackupConfig{BackupConfigId: 900}, GameConfigId: 10, VolumeName: "saves"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) StartSession(ctx context.Context, in *manmanpb.StartSessionRequest, opts ...grpc.CallOption) (*manmanpb.StartSessionResponse, error) {
	f.started = append(f.started, in.GetServerGameConfigId())
	if f.startErr != nil {
		return nil, f.startErr
	}
	return &manmanpb.StartSessionResponse{Session: &manmanpb.Session{SessionId: 9, ServerGameConfigId: in.GetServerGameConfigId(), Status: "pending"}}, nil
}

func (f *fakeGamesTreeAPIClient) TriggerBackup(ctx context.Context, in *manmanpb.TriggerBackupRequest, opts ...grpc.CallOption) (*manmanpb.TriggerBackupResponse, error) {
	f.triggered = append(f.triggered, [2]int64{in.GetServerGameConfigId(), in.GetBackupConfigId()})
	return &manmanpb.TriggerBackupResponse{BackupId: 1}, nil
}

func newGamesTreeFixture(t *testing.T) (*fakeGamesTreeAPIClient, *http.ServeMux) {
	t.Helper()
	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "games-tree-test-secret-at-least-32-bytes-long",
		SessionName:   "manmanv2_ui_games_tree_test_session",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	api := &fakeGamesTreeAPIClient{}
	app := &App{auth: auth, grpc: &ControlClient{api: api}}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return api, mux
}

func serve(mux *http.ServeMux, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestGamesTree_RootRedirectsToGames(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	w := serve(mux, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/games" {
		t.Fatalf("GET / = %d Location=%q, want 302 /games", w.Code, w.Header().Get("Location"))
	}
	if w := serve(mux, httptest.NewRequest(http.MethodGet, "/no-such-page", nil)); w.Code != http.StatusNotFound {
		t.Errorf("unknown path = %d, want 404", w.Code)
	}
}

func TestGamesTree_FullPageRendersTreeInWorkspace(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	w := serve(mux, httptest.NewRequest(http.MethodGet, "/games", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /games = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	for _, want := range []string{`<html`, `id="games-workspace"`, `id="games-tree"`, `id="quick-look-pane"`, `data-quick-look="hint"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in full Games page", want)
		}
	}
	valheim := strings.Index(body, `data-row="game" data-id="2"`)
	ark := strings.Index(body, `data-row="game" data-id="1"`)
	if valheim < 0 || ark < 0 || valheim > ark {
		t.Errorf("expected Valheim (crashed deployment) before Ark; valheim=%d ark=%d", valheim, ark)
	}
	if !strings.Contains(body, `data-row="config" data-id="10" data-paired="true"`) {
		t.Errorf("expected Vanilla paired row")
	}
	if !strings.Contains(body, `data-row="config" data-id="20" data-paired="false"`) {
		t.Errorf("expected Hardcore split row")
	}
}

func TestGamesTree_PaneFragmentForSelection(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	w := serve(mux, httptest.NewRequest(http.MethodGet, "/games?sel=deployment:100&pane=1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("pane GET = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "<html") || strings.Contains(body, `id="games-tree"`) {
		t.Errorf("pane=1 must return only the quick look pane, got: %s", body)
	}
	for _, want := range []string{
		`id="quick-look-pane"`,
		`data-ancestor="game"`,
		`data-ancestor="config" data-paired="true"`,
		`data-expanded="deployment"`,
		`data-host-badge`,
		">alpha-box<",
		`action="/sgc/100/backup/trigger"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in deployment quick look, got: %s", want, body)
		}
	}
}

var controlURLRe = regexp.MustCompile(`(?:href|action)="(/[^"]*)"`)

// TestGamesTree_ControlsTargetRegisteredRoutes checks every link and form in
// the tree and each quick look resolves to a real route, not the "/" catch-all.
func TestGamesTree_ControlsTargetRegisteredRoutes(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	required := map[string]bool{
		"/games/new": false, "/games/1/configs/new": false, "/games/2/configs/20/deploy": false,
		"/sessions/deployments/100/stop": false, "/sessions/deployments/100/restart": false,
		"/sessions/deployments/201/start": false, "/sgc/100/backup/trigger": false,
		"/deployments/100": false, "/games/2/configs/20": false, "/games/2": false,
	}
	for _, sel := range []string{"", "game:2", "config:20", "deployment:100", "deployment:201"} {
		w := serve(mux, httptest.NewRequest(http.MethodGet, "/games?sel="+url.QueryEscape(sel), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /games?sel=%s = %d", sel, w.Code)
		}
		for _, m := range controlURLRe.FindAllStringSubmatch(w.Body.String(), -1) {
			raw := strings.ReplaceAll(m[1], "&amp;", "&")
			u, err := url.Parse(raw)
			if err != nil {
				t.Errorf("bad URL %q: %v", raw, err)
				continue
			}
			if _, ok := required[u.Path]; ok {
				required[u.Path] = true
			}
			_, pattern := mux.Handler(httptest.NewRequest(http.MethodGet, u.Path, nil))
			if pattern == "" || pattern == "/" {
				t.Errorf("control %q (sel=%s) does not target a registered route (pattern %q)", raw, sel, pattern)
			}
		}
	}
	for path, seen := range required {
		if !seen {
			t.Errorf("expected a control targeting %s", path)
		}
	}
}

// A quick look action swaps the workspace back and reports via toast.
func TestGamesTree_PaneActionSwapsWorkspaceBack(t *testing.T) {
	api, mux := newGamesTreeFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/sessions/deployments/201/start", strings.NewReader("from=games-tree"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := serve(mux, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST start = %d: %s", w.Code, w.Body.String())
	}
	if len(api.started) != 1 || api.started[0] != 201 {
		t.Errorf("StartSession calls = %v, want [201]", api.started)
	}
	body := w.Body.String()
	for _, want := range []string{`id="games-workspace"`, `data-expanded="deployment"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in swapped workspace, got: %s", want, body)
		}
	}
	assertToast(t, w, "success", "Start requested.")
	if got := w.Header().Get("HX-Push-Url"); got != "/games?sel=deployment%3A201" {
		t.Errorf("HX-Push-Url = %q, want /games?sel=deployment%%3A201", got)
	}
}

func TestGamesTree_BackUpNowSwapsWorkspaceBack(t *testing.T) {
	api, mux := newGamesTreeFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/sgc/100/backup/trigger", strings.NewReader("from=games-tree&backup_config_id=900"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := serve(mux, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST backup = %d: %s", w.Code, w.Body.String())
	}
	if len(api.triggered) != 1 || api.triggered[0] != [2]int64{100, 900} {
		t.Errorf("TriggerBackup calls = %v, want [[100 900]]", api.triggered)
	}
	assertToast(t, w, "success", "Backup started.")
}

// Deploying from a config's quick look keeps the user in the tree, with the
// new deployment selected or the reason shown.
func TestGamesTree_DeployStaysInTree(t *testing.T) {
	api, mux := newGamesTreeFixture(t)
	post := func(form string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/games/1/configs/10/deploy", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		return serve(mux, req)
	}

	w := post("from=games-tree&server_id=7")
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != "" {
		t.Fatalf("deploy = %d, HX-Redirect %q: %s", w.Code, w.Header().Get("HX-Redirect"), w.Body.String())
	}
	if len(api.deployed) != 1 || api.deployed[0].ServerId != 7 || api.deployed[0].GameConfigId != 10 {
		t.Errorf("DeployGameConfig calls = %v", api.deployed)
	}
	for _, want := range []string{`id="games-workspace"`, `data-expanded="deployment"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("expected %q after deploy, got: %s", want, w.Body.String())
		}
	}
	assertToast(t, w, "success", "Deployed. Start it from here when you are ready.")
	if got := w.Header().Get("HX-Push-Url"); got != "/games?sel=deployment%3A100" {
		t.Errorf("HX-Push-Url = %q", got)
	}

	api.deployErr = status.Error(codes.FailedPrecondition, "port 2456/udp is already allocated on alpha-box")
	w = post("from=games-tree&server_id=7")
	assertErrorToastNoSwap(t, w, "Deploy failed: port 2456/udp is already allocated on alpha-box")

	w = post("from=games-tree&server_id=")
	assertErrorToastNoSwap(t, w, "Pick a server to deploy to.")
	if len(api.deployed) != 2 {
		t.Errorf("a missing server must not call DeployGameConfig, calls = %d", len(api.deployed))
	}
}

// assertToast checks the response carries a showToast trigger.
func assertToast(t *testing.T, w *httptest.ResponseRecorder, kind, message string) {
	t.Helper()
	var trig struct {
		ShowToast struct{ Type, Message string } `json:"showToast"`
	}
	if err := json.Unmarshal([]byte(w.Header().Get("HX-Trigger")), &trig); err != nil {
		t.Fatalf("HX-Trigger %q: %v", w.Header().Get("HX-Trigger"), err)
	}
	if trig.ShowToast.Type != kind || trig.ShowToast.Message != message {
		t.Errorf("toast = %+v, want %s %q", trig.ShowToast, kind, message)
	}
}

// assertErrorToastNoSwap checks a failure is an error toast that swaps nothing
// into the tree.
func assertErrorToastNoSwap(t *testing.T, w *httptest.ResponseRecorder, message string) {
	t.Helper()
	assertToast(t, w, "error", message)
	if got := w.Header().Get("HX-Reswap"); got != "none" {
		t.Errorf("HX-Reswap = %q, want none", got)
	}
	if strings.Contains(w.Body.String(), `id="games-workspace"`) || strings.Contains(w.Body.String(), "hx-swap-oob") {
		t.Errorf("an error must not swap tree markup, got: %s", w.Body.String())
	}
}

func postTreeRowAction(mux *http.ServeMux, path, currentURL string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("from=games-tree-row"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", currentURL)
	return serve(mux, req)
}

// A tree row action keeps the tree in place: the rows come back out of band
// with a success toast, and a failure is only an error toast.
func TestGamesTree_RowActionRefreshesRowsWithToast(t *testing.T) {
	api, mux := newGamesTreeFixture(t)
	w := postTreeRowAction(mux, "/sessions/deployments/201/start", "http://ui/games?filter=attention&sel=config:20")
	if w.Code != http.StatusOK {
		t.Fatalf("POST start = %d: %s", w.Code, w.Body.String())
	}
	if len(api.started) != 1 || api.started[0] != 201 {
		t.Errorf("StartSession calls = %v, want [201]", api.started)
	}
	assertToast(t, w, "success", "Start requested.")
	body := w.Body.String()
	if strings.Contains(body, `id="games-workspace"`) || strings.Contains(body, "<html") {
		t.Errorf("a row action must not re-render the workspace, got: %s", body)
	}
	for _, want := range []string{
		`id="tree-dep-201"`,
		`id="tree-attention-count" hx-swap-oob="true"`,
		`id="games-tree-live"`,
		`hx-get="/games?filter=attention&amp;live=1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in row refresh, got: %s", want, body)
		}
	}
	if w.Header().Get("HX-Push-Url") != "" {
		t.Errorf("a row action must not change the URL")
	}

	api.startErr = status.Error(codes.FailedPrecondition, "active session exists")
	w = postTreeRowAction(mux, "/sessions/deployments/201/start", "http://ui/games")
	assertErrorToastNoSwap(t, w, "A session is already active for this deployment.")
}

// GET /games?filter= narrows the tree to the top-bar count's group.
func TestGamesTree_FilterQueryParam(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	cases := map[string]struct{ want, notWant []string }{
		"attention": {
			want:    []string{`id="tree-dep-201"`, `data-filter="attention" aria-current="page"`},
			notWant: []string{`id="tree-dep-100"`, `id="tree-dep-200"`, `data-row="game" data-id="1"`},
		},
		"running": {
			want:    []string{`id="tree-dep-100"`, `id="tree-dep-200"`, `data-filter="running" aria-current="page"`},
			notWant: []string{`id="tree-dep-201"`},
		},
		"bogus": {
			want: []string{`id="tree-dep-100"`, `id="tree-dep-200"`, `id="tree-dep-201"`, `data-filter="all" aria-current="page"`},
		},
	}
	for filter, tc := range cases {
		w := serve(mux, httptest.NewRequest(http.MethodGet, "/games?filter="+filter, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("filter=%s: %d", filter, w.Code)
		}
		body := w.Body.String()
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("filter=%s: expected %q", filter, want)
			}
		}
		for _, nw := range tc.notWant {
			if strings.Contains(body, nw) {
				t.Errorf("filter=%s: unexpected %q", filter, nw)
			}
		}
	}
}

// The live refresh re-renders rows out of band, keeping the page's selection.
func TestGamesTree_LiveRefreshFragment(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/games?live=1", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", "http://ui/games?sel=deployment:200")
	w := serve(mux, req)
	if w.Code != http.StatusOK {
		t.Fatalf("live GET = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "<html") || strings.Contains(body, `id="quick-look-pane"`) {
		t.Errorf("live refresh must return only out-of-band rows, got: %s", body)
	}
	for _, id := range []string{"tree-dep-100", "tree-dep-200", "tree-dep-201", "tree-rollup-game-1", "tree-rollup-game-2", "tree-rollup-config-20", "tree-attention-count", "games-tree-live"} {
		if !regexp.MustCompile(`id="` + id + `"[^>]*hx-swap-oob="true"`).MatchString(body) {
			t.Errorf("expected %s swapped out of band", id)
		}
	}
	sel := regexp.MustCompile(`<a href="/games\?sel=deployment%3A200"[^>]*aria-current="page"`)
	if !sel.MatchString(body) {
		t.Errorf("expected deployment 200 still selected in the refresh")
	}

	api, mux := newGamesTreeFixture(t)
	api.listErr = status.Error(codes.Unavailable, "down")
	w = serve(mux, req)
	if w.Header().Get("HX-Reswap") != "none" || strings.Contains(w.Body.String(), "games-tree") {
		t.Errorf("a failed refresh must not swap anything, got %d %v: %s", w.Code, w.Header(), w.Body.String())
	}
}

// Override counts come from one fleet-wide deployment-level patch listing.
func TestGamesTree_OverrideCountFromPatches(t *testing.T) {
	api, mux := newGamesTreeFixture(t)
	w := serve(mux, httptest.NewRequest(http.MethodGet, "/games", nil))
	if len(api.patchReqs) != 1 || api.patchReqs[0].GetPatchLevel() != "server_game_config" || api.patchReqs[0].EntityId != nil {
		t.Fatalf("expected one fleet-wide deployment patch listing, got %v", api.patchReqs)
	}
	row := regexp.MustCompile(`(?s)id="tree-dep-100".*?</form>`).FindString(w.Body.String())
	if !strings.Contains(row, ">3 overrides<") {
		t.Errorf("expected deployment 100 to show 3 overrides (2 env + 1 file), got: %s", row)
	}
}

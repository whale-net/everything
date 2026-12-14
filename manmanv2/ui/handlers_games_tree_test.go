package main

import (
	"context"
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
}

func (f *fakeGamesTreeAPIClient) DeployGameConfig(ctx context.Context, in *manmanpb.DeployGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.DeployGameConfigResponse, error) {
	f.deployed = append(f.deployed, in)
	if f.deployErr != nil {
		return nil, f.deployErr
	}
	return &manmanpb.DeployGameConfigResponse{Config: &manmanpb.ServerGameConfig{ServerGameConfigId: 100, ServerId: in.ServerId, GameConfigId: in.GameConfigId}}, nil
}

func (f *fakeGamesTreeAPIClient) ListGames(ctx context.Context, in *manmanpb.ListGamesRequest, opts ...grpc.CallOption) (*manmanpb.ListGamesResponse, error) {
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

func TestGamesTree_RowActionSwapsWorkspaceBack(t *testing.T) {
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
	for _, want := range []string{`id="games-workspace"`, "Start requested.", `data-expanded="deployment"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in swapped workspace, got: %s", want, body)
		}
	}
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
	if !strings.Contains(w.Body.String(), "Backup started.") {
		t.Errorf("expected Backup started notice, got: %s", w.Body.String())
	}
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
	for _, want := range []string{`id="games-workspace"`, "Deployed.", `data-expanded="deployment"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("expected %q after deploy, got: %s", want, w.Body.String())
		}
	}
	if got := w.Header().Get("HX-Push-Url"); got != "/games?sel=deployment%3A100" {
		t.Errorf("HX-Push-Url = %q", got)
	}

	api.deployErr = status.Error(codes.FailedPrecondition, "port 2456/udp is already allocated on alpha-box")
	w = post("from=games-tree&server_id=7")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Deploy failed: port 2456/udp is already allocated on alpha-box") || !strings.Contains(body, `data-expanded="config"`) {
		t.Errorf("expected the reason inline with the config still selected, got %d: %s", w.Code, body)
	}

	w = post("from=games-tree&server_id=")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Pick a server to deploy to.") {
		t.Errorf("expected inline validation for a missing server, got %d: %s", w.Code, w.Body.String())
	}
	if len(api.deployed) != 2 {
		t.Errorf("a missing server must not call DeployGameConfig, calls = %d", len(api.deployed))
	}
}

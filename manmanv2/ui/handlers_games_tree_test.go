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
	created   []*manmanpb.CreateGameConfigRequest
	createErr error
}

// ListConfigurationPatches serves deployment overrides: deployment 100
// overrides two env vars and one config file.
func (f *fakeGamesTreeAPIClient) ListConfigurationPatches(ctx context.Context, in *manmanpb.ListConfigurationPatchesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationPatchesResponse, error) {
	f.patchReqs = append(f.patchReqs, in)
	all := []*manmanpb.ConfigurationPatch{
		{PatchId: 1, StrategyId: gamesTreeEnvStrategyID, PatchLevel: "server_game_config", EntityId: 100, PatchFormat: "properties", PatchContent: "SERVER_PUBLIC=true\nMAX_PLAYERS=10\n"},
		{PatchId: 2, PatchLevel: "server_game_config", EntityId: 100, PatchFormat: "yaml_merge", PatchContent: "a: 1"},
	}
	var out []*manmanpb.ConfigurationPatch
	for _, p := range all {
		if (in.PatchLevel == nil || in.GetPatchLevel() == p.GetPatchLevel()) &&
			(in.EntityId == nil || in.GetEntityId() == p.GetEntityId()) &&
			(in.StrategyId == nil || in.GetStrategyId() == p.GetStrategyId()) {
			out = append(out, p)
		}
	}
	return &manmanpb.ListConfigurationPatchesResponse{Patches: out}, nil
}

// gamesTreeEnvStrategyID is the fake games' env_vars strategy.
const gamesTreeEnvStrategyID = 5

// ListConfigurationStrategies gives every game an env strategy with two
// default variables, one of them the join password.
func (f *fakeGamesTreeAPIClient) ListConfigurationStrategies(ctx context.Context, in *manmanpb.ListConfigurationStrategiesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationStrategiesResponse, error) {
	return &manmanpb.ListConfigurationStrategiesResponse{Strategies: []*manmanpb.ConfigurationStrategy{
		{StrategyId: gamesTreeEnvStrategyID, GameId: in.GetGameId(), StrategyType: "env_vars", BaseTemplate: "SERVER_NAME=fleet\nSERVER_PASS=hunter2\n"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) ListGameConfigVolumes(ctx context.Context, in *manmanpb.ListGameConfigVolumesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigVolumesResponse, error) {
	return &manmanpb.ListGameConfigVolumesResponse{Volumes: []*manmanpb.GameConfigVolume{
		{VolumeId: 50, ConfigId: in.GetConfigId(), Name: "saves"},
		{VolumeId: 51, ConfigId: in.GetConfigId(), Name: "install"},
	}}, nil
}

// ListActionDefinitions: each game has two commands (one disabled), each
// config one of its own.
func (f *fakeGamesTreeAPIClient) ListActionDefinitions(ctx context.Context, in *manmanpb.ListActionDefinitionsRequest, opts ...grpc.CallOption) (*manmanpb.ListActionDefinitionsResponse, error) {
	switch {
	case in.GameId != nil:
		return &manmanpb.ListActionDefinitionsResponse{Actions: []*manmanpb.ActionDefinition{
			{ActionId: 1, DefinitionLevel: "game", EntityId: in.GetGameId(), Label: "Save world", Enabled: true},
			{ActionId: 2, DefinitionLevel: "game", EntityId: in.GetGameId(), Label: "Wipe", Enabled: false},
		}}, nil
	case in.ConfigId != nil:
		return &manmanpb.ListActionDefinitionsResponse{Actions: []*manmanpb.ActionDefinition{
			{ActionId: 3, DefinitionLevel: "game_config", EntityId: in.GetConfigId(), Label: "Broadcast", Enabled: true},
		}}, nil
	}
	return &manmanpb.ListActionDefinitionsResponse{}, nil
}

func (f *fakeGamesTreeAPIClient) GetSessionActions(ctx context.Context, in *manmanpb.GetSessionActionsRequest, opts ...grpc.CallOption) (*manmanpb.GetSessionActionsResponse, error) {
	return &manmanpb.GetSessionActionsResponse{Actions: []*manmanpb.ActionDefinition{
		{ActionId: 1, DefinitionLevel: "game", Label: "Save world", Enabled: true},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) GetGame(ctx context.Context, in *manmanpb.GetGameRequest, opts ...grpc.CallOption) (*manmanpb.GetGameResponse, error) {
	return &manmanpb.GetGameResponse{Game: &manmanpb.Game{GameId: in.GetGameId(), Name: "Ark"}}, nil
}

func (f *fakeGamesTreeAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	return &manmanpb.GetGameConfigResponse{Config: &manmanpb.GameConfig{
		ConfigId: in.GetConfigId(), GameId: 1, Name: "Vanilla", Image: "ark:latest", ArgsTemplate: "-map island",
		EnvTemplate: map[string]string{"MAX_PLAYERS": "20"},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) CreateGameConfig(ctx context.Context, in *manmanpb.CreateGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.CreateGameConfigResponse, error) {
	f.created = append(f.created, in)
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &manmanpb.CreateGameConfigResponse{Config: &manmanpb.GameConfig{ConfigId: 30, GameId: in.GetGameId(), Name: in.GetName()}}, nil
}

func (f *fakeGamesTreeAPIClient) GetServer(ctx context.Context, in *manmanpb.GetServerRequest, opts ...grpc.CallOption) (*manmanpb.GetServerResponse, error) {
	return &manmanpb.GetServerResponse{Server: &manmanpb.Server{ServerId: in.GetServerId(), Name: "alpha-box", Status: "online"}}, nil
}

func (f *fakeGamesTreeAPIClient) ListBackups(ctx context.Context, in *manmanpb.ListBackupsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupsResponse, error) {
	return &manmanpb.ListBackupsResponse{Backups: []*manmanpb.Backup{
		{BackupId: 70, ServerGameConfigId: in.GetServerGameConfigId(), Status: "completed", CreatedAt: 50},
		{BackupId: 71, ServerGameConfigId: in.GetServerGameConfigId(), Status: "failed", CreatedAt: 90},
	}}, nil
}

func (f *fakeGamesTreeAPIClient) GetHistoricalLogs(ctx context.Context, in *manmanpb.GetHistoricalLogsRequest, opts ...grpc.CallOption) (*manmanpb.GetHistoricalLogsResponse, error) {
	return &manmanpb.GetHistoricalLogsResponse{Batches: []*manmanpb.HistoricalLogBatch{
		{MinuteTimestamp: 60, Content: "Game server connected\nWorld saved\n"},
		{MinuteTimestamp: 120, Content: "Player joined\nNew connection\n"},
	}}, nil
}

// fakeGamesTreeWorkshopClient attaches one library of two addons to every
// config and lists three libraries per game.
type fakeGamesTreeWorkshopClient struct {
	manmanpb.WorkshopServiceClient
}

func (f *fakeGamesTreeWorkshopClient) ListGameConfigLibraries(ctx context.Context, in *manmanpb.ListGameConfigLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigLibrariesResponse, error) {
	return &manmanpb.ListGameConfigLibrariesResponse{Libraries: []*manmanpb.WorkshopLibrary{{LibraryId: 8, Name: "QoL Plugins"}}}, nil
}

func (f *fakeGamesTreeWorkshopClient) GetLibraryAddons(ctx context.Context, in *manmanpb.GetLibraryAddonsRequest, opts ...grpc.CallOption) (*manmanpb.GetLibraryAddonsResponse, error) {
	return &manmanpb.GetLibraryAddonsResponse{Addons: []*manmanpb.WorkshopAddon{{AddonId: 1}, {AddonId: 2}}}, nil
}

func (f *fakeGamesTreeWorkshopClient) ListLibraries(ctx context.Context, in *manmanpb.ListLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListLibrariesResponse, error) {
	return &manmanpb.ListLibrariesResponse{Libraries: []*manmanpb.WorkshopLibrary{{LibraryId: 8}, {LibraryId: 9}, {LibraryId: 10}}}, nil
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
	all := []*manmanpb.Session{
		{SessionId: 1, ServerGameConfigId: 100, Status: "running", StartedAt: 100},
		{SessionId: 2, ServerGameConfigId: 200, Status: "running", StartedAt: 100},
		{SessionId: 3, ServerGameConfigId: 201, Status: "crashed", StartedAt: 100, EndedAt: 200, ExitCode: 137},
	}
	var out []*manmanpb.Session
	for _, s := range all {
		if (in.GetServerGameConfigId() == 0 || in.GetServerGameConfigId() == s.GetServerGameConfigId()) &&
			(!in.GetLiveOnly() || s.GetStatus() == "running") {
			out = append(out, s)
		}
	}
	return &manmanpb.ListSessionsResponse{Sessions: out}, nil
}

func (f *fakeGamesTreeAPIClient) ListBackupConfigs(ctx context.Context, in *manmanpb.ListBackupConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupConfigsResponse, error) {
	if in.GetVolumeId() == 50 {
		return &manmanpb.ListBackupConfigsResponse{Configs: []*manmanpb.BackupConfig{{BackupConfigId: 900, VolumeId: 50, CadenceMinutes: 60, Enabled: true}}}, nil
	}
	if in.GetVolumeId() != 0 {
		return &manmanpb.ListBackupConfigsResponse{}, nil
	}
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
	app := &App{auth: auth, grpc: &ControlClient{api: api, workshop: &fakeGamesTreeWorkshopClient{}}}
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
		"/sessions/deployments/201/restart": false, "/sgc/100/backup/trigger": false,
		"/games/2/configs/20/duplicate": false,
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
	for _, id := range []string{"tree-dep-100", "tree-dep-200", "tree-dep-201", "tree-rollup-game-1", "tree-rollup-game-2", "tree-attention-count", "games-tree-live"} {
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

func getPane(mux *http.ServeMux, path, currentURL string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("HX-Request", "true")
	if currentURL != "" {
		req.Header.Set("HX-Current-URL", currentURL)
	}
	return serve(mux, req)
}

// Selecting a row keeps the tree's ?filter= in the pushed URL, whether the
// pane URL carries it or only the page URL does.
func TestGamesTree_PaneSelectionKeepsFilterInPushedURL(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	w := getPane(mux, "/games?sel=deployment%3A201&pane=1", "http://ui.test/games?filter=attention&sel=config%3A20")
	if w.Code != http.StatusOK {
		t.Fatalf("pane GET = %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("HX-Push-Url"); got != "/games?filter=attention&sel=deployment%3A201" {
		t.Errorf("HX-Push-Url = %q, want the filter kept", got)
	}
	w = getPane(mux, "/games?filter=running&sel=game%3A1&pane=1", "http://ui.test/games")
	if got := w.Header().Get("HX-Push-Url"); got != "/games?filter=running&sel=game%3A1" {
		t.Errorf("HX-Push-Url = %q, want the pane URL's filter kept", got)
	}
	if !strings.Contains(w.Body.String(), `hx-push-url="/games?filter=running"`) {
		t.Errorf("the pane's close control must keep the filter, got: %s", w.Body.String())
	}
}

func TestGamesTree_DeploymentPaneDetail(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	body := getPane(mux, "/games?sel=deployment%3A100&pane=1", "").Body.String()
	for _, want := range []string{
		"data-password", "hunter2", // join password from the game's default env
		"Up for",
		`href="/backups?run=71"`, ">Failed<", // newest backup run
		"data-pane-console", "Player joined", "New connection", // last 3 log lines
		"data-pane-commands", "Save world",
		"data-differs", "SERVER_PUBLIC", "MAX_PLAYERS", // deployment overrides
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in deployment pane, got: %s", want, body)
		}
	}
	if strings.Contains(body, "Game server connected") {
		t.Errorf("console tail keeps only the last 3 lines")
	}
}

func TestGamesTree_CrashedDeploymentPaneShowsLastLog(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	body := getPane(mux, "/games?sel=deployment%3A201&pane=1", "").Body.String()
	for _, want := range []string{"Last log", "New connection", "Exited with code 137", `action="/sessions/deployments/201/restart"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in crashed deployment pane, got: %s", want, body)
		}
	}
	if strings.Contains(body, "data-pane-console") {
		t.Errorf("a stopped deployment has no live console")
	}
}

func TestGamesTree_ConfigPaneDetail(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	body := getPane(mux, "/games?sel=config%3A20&pane=1", "").Body.String()
	for _, want := range []string{
		"2 variables",                           // the game's defaults; the config adds none
		"2 volumes", "saves backed up every 60m", // volumes with their backup schedule
		"3 actions", "2 from game, 1 own, 1 hidden",
		"QoL Plugins", "2 addons",
		`data-child="deployment"`, ">zeta-box<",
		"Changes here reach both deployments on their next start.",
		`data-control="duplicate"`, `action="/games/2/configs/20/deploy"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in config pane, got: %s", want, body)
		}
	}
}

func TestGamesTree_GamePaneDetail(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	body := getPane(mux, "/games?sel=game%3A2&pane=1", "").Body.String()
	for _, want := range []string{"2 variables", "1 action, shared by every config", "3 in Workshop", `data-child="config"`, ">Hardcore<"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in game pane, got: %s", want, body)
		}
	}
}

func TestGamesTree_EmptyPaneShowsFleetTiles(t *testing.T) {
	_, mux := newGamesTreeFixture(t)
	body := getPane(mux, "/games?pane=1", "").Body.String()
	for _, want := range []string{`data-quick-look="fleet"`, `stat-value text-success">2<`, `stat-value text-error">1<`, ">0 of 2<"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in empty pane, got: %s", want, body)
		}
	}
}

func postDuplicate(mux *http.ServeMux) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/games/1/configs/10/duplicate", strings.NewReader("from=games-tree"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", "http://ui.test/games?filter=running&sel=config%3A10")
	return serve(mux, req)
}

// Duplicate copies the config's own fields and keeps the user in the pane.
func TestGamesTree_DuplicateConfig(t *testing.T) {
	api, mux := newGamesTreeFixture(t)
	w := postDuplicate(mux)
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != "" {
		t.Fatalf("duplicate = %d, HX-Redirect %q: %s", w.Code, w.Header().Get("HX-Redirect"), w.Body.String())
	}
	if len(api.created) != 1 {
		t.Fatalf("CreateGameConfig calls = %d, want 1", len(api.created))
	}
	c := api.created[0]
	if c.GetName() != "Vanilla copy" || c.GetImage() != "ark:latest" || c.GetArgsTemplate() != "-map island" || c.GetEnvTemplate()["MAX_PLAYERS"] != "20" || c.GetGameId() != 1 {
		t.Errorf("CreateGameConfig = %+v", c)
	}
	assertToast(t, w, "success", "Duplicated as Vanilla copy. Volumes, commands and mods stay on the original.")
	if got := w.Header().Get("HX-Push-Url"); got != "/games?filter=running&sel=config%3A30" {
		t.Errorf("HX-Push-Url = %q", got)
	}
	if !strings.Contains(w.Body.String(), `id="games-workspace"`) {
		t.Errorf("expected the workspace back, got: %s", w.Body.String())
	}

	api.createErr = status.Error(codes.AlreadyExists, "a config named Vanilla copy already exists")
	assertErrorToastNoSwap(t, postDuplicate(mux), "Could not duplicate this config: a config named Vanilla copy already exists")
}

func TestContainerPortRanges(t *testing.T) {
	udp := func(p int32) *manmanpb.PortBinding { return &manmanpb.PortBinding{ContainerPort: p, HostPort: p, Protocol: "UDP"} }
	got := containerPortRanges([]*manmanpb.PortBinding{udp(2458), udp(2456), udp(2457), udp(2456), {ContainerPort: 27015}})
	if got != "27015/tcp, 2456-2458/udp" {
		t.Errorf("containerPortRanges = %q", got)
	}
}

func TestLogTail(t *testing.T) {
	got := logTail([]*manmanpb.HistoricalLogBatch{
		{MinuteTimestamp: 120, Content: "c\nd\n"},
		{MinuteTimestamp: 60, Content: "a\nb\n\n"},
	}, 3)
	var msgs []string
	for _, l := range got {
		msgs = append(msgs, l.Message)
	}
	if strings.Join(msgs, ",") != "b,c,d" {
		t.Errorf("logTail = %v, want the last 3 lines in time order", msgs)
	}
}

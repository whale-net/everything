package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// This file guards task #2270 (root plan #2266): the Games page's flat
// list, in-place client-side expansion, and collapsed-row run
// state/connect address. NFR7's bounded fetch is the headline concern --
// TestHandleGames_NFR7_ConstantCallCount below -- because a regression that
// moved any of the five fleet-wide list calls into a per-game or
// per-deployment loop would compile and render fine, and only show up as a
// silent RPC-count blowup at real fleet size.
//
// fakeGamesAPIClient backs the game page handlers: ListGames,
// ListGameConfigs, ListServerGameConfigs, ListServers, ListSessions,
// ListPendingRestarts. Any
// call to an un-overridden ManManAPIClient method panics on the nil
// embedded interface, deliberately -- see handlers_sgc_test.go's
// fakeManManAPIClient / handlers_home_test.go's fakeDashboardAPIClient for
// the same convention.
type fakeGamesAPIClient struct {
	manmanpb.ManManAPIClient
	manmanpb.WorkshopServiceClient

	games       []*manmanpb.Game
	configs     []*manmanpb.GameConfig
	deployments []*manmanpb.ServerGameConfig
	servers     []*manmanpb.Server
	sessions    []*manmanpb.Session

	// pendingRestartStates backs ListPendingRestarts' positive path (task
	// #2372's validation gap: every other test in this file leaves this nil,
	// which only ever exercises the "no restart record" branch -- see
	// TestHandleGames_RestartStateBadge_RendersOnDeploymentRow below for the
	// case that actually populates it).
	pendingRestartStates []*manmanpb.PendingRestartState

	// strategies backs ListConfigurationStrategies (the Game page's default
	// environment).
	strategies []*manmanpb.ConfigurationStrategy

	calls map[string]int
}

func newFakeGamesAPIClient() *fakeGamesAPIClient {
	return &fakeGamesAPIClient{calls: map[string]int{}}
}

func (f *fakeGamesAPIClient) ListGames(ctx context.Context, in *manmanpb.ListGamesRequest, opts ...grpc.CallOption) (*manmanpb.ListGamesResponse, error) {
	f.calls["ListGames"]++
	return &manmanpb.ListGamesResponse{Games: f.games}, nil
}

func (f *fakeGamesAPIClient) ListGameConfigs(ctx context.Context, in *manmanpb.ListGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigsResponse, error) {
	f.calls["ListGameConfigs"]++
	return &manmanpb.ListGameConfigsResponse{Configs: f.configs}, nil
}

func (f *fakeGamesAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	f.calls["ListServerGameConfigs"]++
	return &manmanpb.ListServerGameConfigsResponse{Configs: f.deployments}, nil
}

func (f *fakeGamesAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	f.calls["ListServers"]++
	return &manmanpb.ListServersResponse{Servers: f.servers}, nil
}

func (f *fakeGamesAPIClient) ListSessions(ctx context.Context, in *manmanpb.ListSessionsRequest, opts ...grpc.CallOption) (*manmanpb.ListSessionsResponse, error) {
	f.calls["ListSessions"]++
	if in.LiveOnly {
		var live []*manmanpb.Session
		for _, s := range f.sessions {
			if (in.ServerGameConfigId == 0 || s.ServerGameConfigId == in.ServerGameConfigId) && (s.Status == "running" || components.IsTransientStatus(s.Status)) {
				live = append(live, s)
			}
		}
		return &manmanpb.ListSessionsResponse{Sessions: live}, nil
	}
	return &manmanpb.ListSessionsResponse{Sessions: f.sessions}, nil
}

func (f *fakeGamesAPIClient) StartSession(ctx context.Context, in *manmanpb.StartSessionRequest, opts ...grpc.CallOption) (*manmanpb.StartSessionResponse, error) {
	f.calls["StartSession"]++
	return &manmanpb.StartSessionResponse{
		Session: &manmanpb.Session{
			SessionId:          999,
			ServerGameConfigId: in.ServerGameConfigId,
			Status:             "starting",
		},
	}, nil
}

func (f *fakeGamesAPIClient) StopSession(ctx context.Context, in *manmanpb.StopSessionRequest, opts ...grpc.CallOption) (*manmanpb.StopSessionResponse, error) {
	f.calls["StopSession"]++
	return &manmanpb.StopSessionResponse{
		Session: &manmanpb.Session{
			SessionId: in.SessionId,
			Status:    "stopping",
		},
	}, nil
}

func (f *fakeGamesAPIClient) RestartDeployment(ctx context.Context, in *manmanpb.RestartDeploymentRequest, opts ...grpc.CallOption) (*manmanpb.RestartDeploymentResponse, error) {
	f.calls["RestartDeployment"]++
	return &manmanpb.RestartDeploymentResponse{
		StoppingSession: &manmanpb.Session{
			ServerGameConfigId: in.ServerGameConfigId,
			Status:             "stopping",
		},
	}, nil
}

// ListPendingRestarts backs the FR12/#1735 batched restart-state
// fetch (task #2372's retained-capability verification). This fake never
// models an in-flight/failed/expired pending_restarts row (that is
// restart_state_test.go's job) -- it always reports "no restart record" for
// every requested sgc, matching control-api's own contract for a caller
// that queries any sgc set, and, critically, returns a non-nil response so
// a caller's for _, state := range resp.States loop has something to
// range over instead of dereferencing a nil resp.
func (f *fakeGamesAPIClient) ListPendingRestarts(ctx context.Context, in *manmanpb.ListPendingRestartsRequest, opts ...grpc.CallOption) (*manmanpb.ListPendingRestartsResponse, error) {
	f.calls["ListPendingRestarts"]++
	return &manmanpb.ListPendingRestartsResponse{States: f.pendingRestartStates}, nil
}

func (f *fakeGamesAPIClient) GetGame(ctx context.Context, in *manmanpb.GetGameRequest, opts ...grpc.CallOption) (*manmanpb.GetGameResponse, error) {
	f.calls["GetGame"]++
	for _, g := range f.games {
		if g.GameId == in.GameId {
			return &manmanpb.GetGameResponse{Game: g}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "game not found")
}

func (f *fakeGamesAPIClient) ListAddonPathPresets(ctx context.Context, in *manmanpb.ListAddonPathPresetsRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonPathPresetsResponse, error) {
	f.calls["ListAddonPathPresets"]++
	return &manmanpb.ListAddonPathPresetsResponse{}, nil
}

func (f *fakeGamesAPIClient) ListGameConfigVolumes(ctx context.Context, in *manmanpb.ListGameConfigVolumesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigVolumesResponse, error) {
	f.calls["ListGameConfigVolumes"]++
	return &manmanpb.ListGameConfigVolumesResponse{}, nil
}

func (f *fakeGamesAPIClient) ListActionDefinitions(ctx context.Context, in *manmanpb.ListActionDefinitionsRequest, opts ...grpc.CallOption) (*manmanpb.ListActionDefinitionsResponse, error) {
	f.calls["ListActionDefinitions"]++
	return &manmanpb.ListActionDefinitionsResponse{}, nil
}

func (f *fakeGamesAPIClient) ListConfigurationStrategies(ctx context.Context, in *manmanpb.ListConfigurationStrategiesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationStrategiesResponse, error) {
	f.calls["ListConfigurationStrategies"]++
	return &manmanpb.ListConfigurationStrategiesResponse{Strategies: f.strategies}, nil
}

// The Game page's extra reads, empty by default (gamePageAPI fills them).
func (f *fakeGamesAPIClient) GetActionScope(ctx context.Context, in *manmanpb.GetActionScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetActionScopeResponse, error) {
	return &manmanpb.GetActionScopeResponse{Scope: &manmanpb.ActionScope{Level: in.Level, EntityId: in.EntityId}}, nil
}

func (f *fakeGamesAPIClient) ListLibraries(ctx context.Context, in *manmanpb.ListLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListLibrariesResponse, error) {
	return &manmanpb.ListLibrariesResponse{}, nil
}

func (f *fakeGamesAPIClient) ListGameConfigLibraries(ctx context.Context, in *manmanpb.ListGameConfigLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigLibrariesResponse, error) {
	return &manmanpb.ListGameConfigLibrariesResponse{}, nil
}

func (f *fakeGamesAPIClient) ListBackupConfigs(ctx context.Context, in *manmanpb.ListBackupConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupConfigsResponse, error) {
	return &manmanpb.ListBackupConfigsResponse{}, nil
}

type fakeGamesWorkshopClient struct {
	manmanpb.WorkshopServiceClient
}

func (f *fakeGamesWorkshopClient) ListAddonPathPresets(ctx context.Context, in *manmanpb.ListAddonPathPresetsRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonPathPresetsResponse, error) {
	return &manmanpb.ListAddonPathPresetsResponse{}, nil
}
// buildFakeGamesData constructs n games, each with one config and one
// running, resolvable-address deployment -- enough to exercise the full
// join/rollup while staying cheap to generate at n=20 for the NFR7 size
// comparison.
func buildFakeGamesData(n int) *fakeGamesAPIClient {
	f := newFakeGamesAPIClient()
	f.servers = []*manmanpb.Server{
		{ServerId: 1, HostPublicAddress: "host-01"},
	}
	for i := 0; i < n; i++ {
		gameID := int64(i + 1)
		configID := int64(i + 1)
		sgcID := int64(i + 1)

		f.games = append(f.games, &manmanpb.Game{
			GameId: gameID,
			Name:   fmt.Sprintf("Game-%03d", i),
		})
		f.configs = append(f.configs, &manmanpb.GameConfig{
			ConfigId: configID,
			GameId:   gameID,
			Name:     fmt.Sprintf("Config-%03d", i),
		})
		f.deployments = append(f.deployments, &manmanpb.ServerGameConfig{
			ServerGameConfigId: sgcID,
			ServerId:           1,
			GameConfigId:       configID,
			PortBindings: []*manmanpb.PortBinding{
				{HostPort: int32(25000 + i), Protocol: "TCP"},
			},
			Status: "active",
		})
		f.sessions = append(f.sessions, &manmanpb.Session{
			SessionId:          sgcID,
			ServerGameConfigId: sgcID,
			StartedAt:          1000,
			Status:             "running",
		})
	}
	return f
}

func devAuth(t *testing.T) *htmxauth.Authenticator {
	t.Helper()
	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "test-secret-at-least-32-bytes-long!!",
		SessionName:   "test_session",
	})
	if err != nil {
		t.Fatalf("failed to create dev authenticator: %v", err)
	}
	return auth
}

func renderGameDetailHTTP(t *testing.T, api *fakeGamesAPIClient, target string, asAdmin ...bool) (int, string) {
	t.Helper()
	admin := true
	if len(asAdmin) > 0 {
		admin = asAdmin[0]
	}
	app := &App{grpc: &ControlClient{api: api, workshop: api}}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	if admin {
		auth := devAuth(t)
		app.auth = auth
		auth.RequireAuthFunc(app.handleGameDetail)(w, req)
	} else {
		app.handleGameDetail(w, req)
	}
	return w.Code, w.Body.String()
}

func newGamesDetailTestApp(api *fakeGamesAPIClient) *App {
	return &App{grpc: &ControlClient{api: api, workshop: api}}
}

func TestHandleGameDetail_NotFound(t *testing.T) {
	api := buildFakeGamesData(1)
	code, _ := renderGameDetailHTTP(t, api, "/games/999", true)
	if code != http.StatusNotFound {
		t.Errorf("expected 404 for nonexistent game, got %d", code)
	}
}


// TestHandleGameDetail_GamePage covers /games/{id} rendering the workspace
// Game page: level path, configs linking to Config pages, default env from
// the env strategy's base template, and isolation from other games.
func TestHandleGameDetail_GamePage(t *testing.T) {
	api := buildFakeGamesData(3)
	api.strategies = []*manmanpb.ConfigurationStrategy{
		{StrategyId: 7, GameId: 1, StrategyType: "env_vars", BaseTemplate: "TZ=UTC\nSERVER_PUBLIC=1\n"},
	}

	code, body := renderGameDetailHTTP(t, api, "/games/1", true)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	for _, want := range []string{
		`aria-label="Level path"`,
		"Game-000",
		`href="/games/1/configs/1"`,
		"SERVER_PUBLIC",
		`aria-label="Default value for SERVER_PUBLIC"`,
		`id="danger-zone"`,
		`href="/games/1/actions"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Game page, got body: %s", want, body)
		}
	}
	if strings.Contains(body, "Game-001") || strings.Contains(body, "Game-002") {
		t.Errorf("Game page for game 1 must not show other games, got body: %s", body)
	}
}


// --- Game page wiring, default environment editor, forms and delete ---

type gamePageFakes struct {
	actionScopes   map[string]*manmanpb.ActionScope
	configLibs     map[int64][]*manmanpb.WorkshopLibrary
	libraries      []*manmanpb.WorkshopLibrary
	backupItems    []*manmanpb.BackupConfigListItem
	strategyUpdate []*manmanpb.UpdateConfigurationStrategyRequest
	strategyCreate []*manmanpb.CreateConfigurationStrategyRequest
	gameCreates    []*manmanpb.CreateGameRequest
	gameUpdates    []*manmanpb.UpdateGameRequest
	gameDeletes    []int64
}

// gamePageAPI is fakeGamesAPIClient plus the Game page's extra reads and writes.
type gamePageAPI struct {
	*fakeGamesAPIClient
	gamePageFakes
}

func newGamePageAPI() *gamePageAPI {
	base := buildFakeGamesData(1)
	base.games[0].Name = "Valheim"
	base.configs[0].Name = "vanilla"
	base.configs[0].EnvTemplate = map[string]string{"SERVER_PUBLIC": "true"}
	base.strategies = []*manmanpb.ConfigurationStrategy{
		{StrategyId: 9, GameId: 1, StrategyType: "env_vars", BaseTemplate: "TZ=Etc/UTC\nSERVER_PUBLIC=false\n"},
	}
	return &gamePageAPI{fakeGamesAPIClient: base, gamePageFakes: gamePageFakes{
		actionScopes: map[string]*manmanpb.ActionScope{
			"game:1": {Level: "game", EntityId: 1, OwnActions: []*manmanpb.ActionDefinition{
				{ActionId: 2, Label: "Broadcast message", CommandTemplate: "say {{.message}}", DisplayOrder: 2, Enabled: true},
				{ActionId: 1, Label: "Save world", CommandTemplate: "save", DisplayOrder: 1, Enabled: true},
				{ActionId: 3, Label: "Enable dev commands", CommandTemplate: "devcommands", DisplayOrder: 3, Enabled: true, RequiresConfirmation: true},
			}},
			"game_config:1": {Level: "game_config", EntityId: 1, Inherited: []*manmanpb.InheritedActionOverlay{
				{GameActionId: 2, OverrideAction: &manmanpb.ActionDefinition{Label: "Broadcast"}},
				{GameActionId: 3, Hidden: true},
			}},
		},
		configLibs:  map[int64][]*manmanpb.WorkshopLibrary{1: {{LibraryId: 5, Name: "QoL Plugins"}}},
		libraries:   []*manmanpb.WorkshopLibrary{{LibraryId: 5}, {LibraryId: 6}, {LibraryId: 7}},
		backupItems: []*manmanpb.BackupConfigListItem{{GameId: 1}, {GameId: 1}, {GameId: 2}},
	}}
}

func (f *gamePageAPI) GetActionScope(ctx context.Context, in *manmanpb.GetActionScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetActionScopeResponse, error) {
	sc, ok := f.actionScopes[fmt.Sprintf("%s:%d", in.Level, in.EntityId)]
	if !ok {
		sc = &manmanpb.ActionScope{Level: in.Level, EntityId: in.EntityId}
	}
	return &manmanpb.GetActionScopeResponse{Scope: sc}, nil
}

func (f *gamePageAPI) ListGameConfigLibraries(ctx context.Context, in *manmanpb.ListGameConfigLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigLibrariesResponse, error) {
	return &manmanpb.ListGameConfigLibrariesResponse{Libraries: f.configLibs[in.ConfigId]}, nil
}

func (f *gamePageAPI) ListLibraries(ctx context.Context, in *manmanpb.ListLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListLibrariesResponse, error) {
	return &manmanpb.ListLibrariesResponse{Libraries: f.libraries}, nil
}

func (f *gamePageAPI) ListBackupConfigs(ctx context.Context, in *manmanpb.ListBackupConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupConfigsResponse, error) {
	return &manmanpb.ListBackupConfigsResponse{Items: f.backupItems}, nil
}

func (f *gamePageAPI) UpdateConfigurationStrategy(ctx context.Context, in *manmanpb.UpdateConfigurationStrategyRequest, opts ...grpc.CallOption) (*manmanpb.UpdateConfigurationStrategyResponse, error) {
	f.strategyUpdate = append(f.strategyUpdate, in)
	for _, s := range f.strategies {
		if s.StrategyId == in.StrategyId {
			s.BaseTemplate = in.BaseTemplate
			return &manmanpb.UpdateConfigurationStrategyResponse{Strategy: s}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "strategy not found")
}

func (f *gamePageAPI) CreateConfigurationStrategy(ctx context.Context, in *manmanpb.CreateConfigurationStrategyRequest, opts ...grpc.CallOption) (*manmanpb.CreateConfigurationStrategyResponse, error) {
	f.strategyCreate = append(f.strategyCreate, in)
	s := &manmanpb.ConfigurationStrategy{StrategyId: 99, GameId: in.GameId, StrategyType: in.StrategyType, BaseTemplate: in.BaseTemplate}
	f.strategies = append(f.strategies, s)
	return &manmanpb.CreateConfigurationStrategyResponse{Strategy: s}, nil
}

func (f *gamePageAPI) CreateGame(ctx context.Context, in *manmanpb.CreateGameRequest, opts ...grpc.CallOption) (*manmanpb.CreateGameResponse, error) {
	f.gameCreates = append(f.gameCreates, in)
	return &manmanpb.CreateGameResponse{Game: &manmanpb.Game{GameId: 77, Name: in.Name}}, nil
}

func (f *gamePageAPI) UpdateGame(ctx context.Context, in *manmanpb.UpdateGameRequest, opts ...grpc.CallOption) (*manmanpb.UpdateGameResponse, error) {
	f.gameUpdates = append(f.gameUpdates, in)
	return &manmanpb.UpdateGameResponse{Game: &manmanpb.Game{GameId: in.GameId, Name: in.Name}}, nil
}

func (f *gamePageAPI) DeleteGame(ctx context.Context, in *manmanpb.DeleteGameRequest, opts ...grpc.CallOption) (*manmanpb.DeleteGameResponse, error) {
	f.gameDeletes = append(f.gameDeletes, in.GameId)
	return &manmanpb.DeleteGameResponse{}, nil
}

// gamePageRequest runs one request through handleGameDetail (or create/new).
func gamePageRequest(t *testing.T, api *gamePageAPI, method, target string, form url.Values, handler func(*App) http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api, workshop: api}}
	auth := devAuth(t)
	app.auth = auth
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	h := app.handleGameDetail
	if handler != nil {
		h = handler(app)
	}
	auth.RequireAuthFunc(h)(w, req)
	return w
}

// The Game page wires the game's actions, config rollups, mods and rail counts.
func TestGamePage_Wiring(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodGet, "/games/1", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	save := strings.Index(body, ">Save world<")
	broadcast := strings.Index(body, ">Broadcast message<")
	if save < 0 || broadcast < 0 || save > broadcast {
		t.Errorf("expected game actions in display order, got: %s", body)
	}
	for _, want := range []string{
		"say {message}",
		"overridden by vanilla",
		"hidden by vanilla",
		">Confirms</span>",
		`data-testid="game-rollup">1 running</span>`,
		">1 running</span>",
		"QoL Plugins",
		`hx-post="/games/1/configs/1/duplicate"`,
		"3 in Workshop",
		"2 schedules",
		`name="env.0.key" value="TZ"`,
		`name="env.1.key" value="SERVER_PUBLIC"`,
		`href="/games/1/configs/1" class="link">vanilla</a>`,
		"I understand 1 running server stop now",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q on the Game page, got: %s", want, body)
		}
	}
}

func gameEnvForm(api *gamePageAPI, extra url.Values) url.Values {
	v := url.Values{
		"env_base":    {envFingerprint(api.strategies[0].BaseTemplate)},
		"env.0.key":   {"TZ"},
		"env.0.value": {"Europe/Oslo"},
		"env.1.key":   {"SERVER_PUBLIC"},
		"env.1.value": {"false"},
	}
	for k, vs := range extra {
		v[k] = vs
	}
	return v
}

func TestGameDefaultEnv_SaveWritesBaseTemplateAndToasts(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodPost, "/games/1/default-env", gameEnvForm(api, url.Values{"new_key": {"MAX_PLAYERS"}, "new_value": {"10"}}), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if len(api.strategyUpdate) != 1 {
		t.Fatalf("UpdateConfigurationStrategy calls = %d, want 1", len(api.strategyUpdate))
	}
	got := api.strategyUpdate[0]
	if want := "TZ=Europe/Oslo\nSERVER_PUBLIC=false\nMAX_PLAYERS=10\n"; got.BaseTemplate != want || got.StrategyId != 9 || !reflect.DeepEqual(got.UpdatePaths, []string{"base_template"}) {
		t.Errorf("update = %+v, want base %q on strategy 9", got, want)
	}
	if trig := w.Header().Get("HX-Trigger"); !strings.Contains(trig, `"type":"success"`) {
		t.Errorf("expected a success toast, got HX-Trigger %q", trig)
	}
	body := w.Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), "<form") || !strings.Contains(body, `value="Europe/Oslo"`) || !strings.Contains(body, `value="MAX_PLAYERS"`) {
		t.Errorf("expected the saved editor swapped back in place, got: %s", body)
	}
	if strings.Contains(body, "<html") || strings.Contains(body, `aria-label="Workspace"`) {
		t.Errorf("expected only the editor fragment, got: %s", body)
	}
}

func TestGameDefaultEnv_CreatesStrategyWhenMissing(t *testing.T) {
	api := newGamePageAPI()
	api.strategies = nil
	form := url.Values{"env_base": {envFingerprint("")}, "new_key": {"TZ"}, "new_value": {"UTC"}}
	w := gamePageRequest(t, api, http.MethodPost, "/games/1/default-env", form, nil)
	if w.Code != http.StatusOK || len(api.strategyCreate) != 1 {
		t.Fatalf("status = %d, creates = %d; body: %s", w.Code, len(api.strategyCreate), w.Body.String())
	}
	if c := api.strategyCreate[0]; c.GameId != 1 || c.StrategyType != "env_vars" || c.BaseTemplate != "TZ=UTC\n" {
		t.Errorf("create = %+v", c)
	}
}

func TestGameDefaultEnv_AddOpKeepsDraftWithoutSaving(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodPost, "/games/1/default-env", gameEnvForm(api, url.Values{"op": {"env-add"}, "new_key": {"MAX_PLAYERS"}, "new_value": {"10"}}), nil)
	if w.Code != http.StatusOK || len(api.strategyUpdate) != 0 {
		t.Fatalf("status = %d, updates = %d", w.Code, len(api.strategyUpdate))
	}
	body := w.Body.String()
	for _, want := range []string{`name="env.2.key" value="MAX_PLAYERS"`, `value="Europe/Oslo"`, "data-editor-unsaved-bar", "2 changes"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the dirty draft, got: %s", want, body)
		}
	}
}

// Errors keep the typed input on screen (200, no write).
func TestGameDefaultEnv_InvalidKeyKeepsInput(t *testing.T) {
	for _, tc := range []struct{ name, key string }{
		{"bad name", "1BAD"},
		{"duplicate", "TZ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newGamePageAPI()
			w := gamePageRequest(t, api, http.MethodPost, "/games/1/default-env", gameEnvForm(api, url.Values{"new_key": {tc.key}, "new_value": {"typed"}}), nil)
			if w.Code != http.StatusOK || len(api.strategyUpdate) != 0 {
				t.Fatalf("status = %d, updates = %d", w.Code, len(api.strategyUpdate))
			}
			body := w.Body.String()
			for _, want := range []string{`value="` + tc.key + `"`, `value="typed"`, `value="Europe/Oslo"`, "input-error", "data-editor-validation-errors"} {
				if !strings.Contains(body, want) {
					t.Errorf("expected %q in the rejected draft, got: %s", want, body)
				}
			}
			if trig := w.Header().Get("HX-Trigger"); !strings.Contains(trig, `"type":"error"`) {
				t.Errorf("expected an error toast, got HX-Trigger %q", trig)
			}
		})
	}
}

func TestGameDefaultEnv_StaleSaveRefusedKeepsDraft(t *testing.T) {
	api := newGamePageAPI()
	form := gameEnvForm(api, nil)
	api.strategies[0].BaseTemplate = "TZ=Asia/Tokyo\n"
	w := gamePageRequest(t, api, http.MethodPost, "/games/1/default-env", form, nil)
	if w.Code != http.StatusOK || len(api.strategyUpdate) != 0 {
		t.Fatalf("status = %d, updates = %d", w.Code, len(api.strategyUpdate))
	}
	body := w.Body.String()
	if !strings.Contains(body, `value="Europe/Oslo"`) || !strings.Contains(body, "Someone else changed these defaults") {
		t.Errorf("expected the draft kept with the stale-save reason, got: %s", body)
	}
}

func TestGameDefaultEnv_GetDiscardsToSaved(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodGet, "/games/1/default-env", nil, nil)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `value="Etc/UTC"`) || strings.Contains(body, "data-editor-unsaved-bar class") && !strings.Contains(body, "<template") {
		t.Errorf("expected the saved editor, got %d: %s", w.Code, body)
	}
}

func TestGameDelete_RequiresAcknowledgement(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodPost, "/games/1/delete", url.Values{}, nil)
	if w.Code != http.StatusBadRequest || len(api.gameDeletes) != 0 {
		t.Fatalf("unacknowledged delete: status = %d, deletes = %v", w.Code, api.gameDeletes)
	}
	w = gamePageRequest(t, api, http.MethodPost, "/games/1/delete", url.Values{"acknowledge": {"1"}}, nil)
	if w.Code != http.StatusOK || !reflect.DeepEqual(api.gameDeletes, []int64{1}) {
		t.Fatalf("acknowledged delete: status = %d, deletes = %v", w.Code, api.gameDeletes)
	}
	if got := w.Header().Get("HX-Redirect"); got != "/games" {
		t.Errorf("HX-Redirect = %q, want /games", got)
	}
}

func TestGameForms_RenderInWorkspaceShell(t *testing.T) {
	api := newGamePageAPI()
	for _, tc := range []struct {
		target  string
		handler func(*App) http.HandlerFunc
		want    string
	}{
		{"/games/new", func(a *App) http.HandlerFunc { return a.handleGameNew }, `hx-post="/games/create"`},
		{"/games/1/edit", nil, `hx-post="/games/1/edit"`},
	} {
		w := gamePageRequest(t, api, http.MethodGet, tc.target, nil, tc.handler)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, tc.want) || !strings.Contains(body, `aria-label="Workspace"`) || !strings.Contains(body, `class="fieldset"`) {
			t.Errorf("%s: expected the form in the workspace shell, got %d: %s", tc.target, w.Code, body)
		}
	}
}

func TestGameCreate_MissingNameKeepsInput(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodPost, "/games/create", url.Values{"name": {"  "}, "steam_app_id": {"892970"}},
		func(a *App) http.HandlerFunc { return a.handleGameCreate })
	if w.Code != http.StatusOK || len(api.gameCreates) != 0 {
		t.Fatalf("status = %d, creates = %d", w.Code, len(api.gameCreates))
	}
	if body := w.Body.String(); !strings.Contains(body, `value="892970"`) || !strings.Contains(body, "Name the game.") {
		t.Errorf("expected typed input and inline error, got: %s", body)
	}
}

func TestGameCreateAndEdit_SaveAndRedirect(t *testing.T) {
	api := newGamePageAPI()
	w := gamePageRequest(t, api, http.MethodPost, "/games/create", url.Values{"name": {"Palworld"}, "tags": {"co-op, , survival"}},
		func(a *App) http.HandlerFunc { return a.handleGameCreate })
	if w.Code != http.StatusOK || len(api.gameCreates) != 1 || w.Header().Get("HX-Redirect") != "/games/77" {
		t.Fatalf("create: status = %d, creates = %d, redirect %q", w.Code, len(api.gameCreates), w.Header().Get("HX-Redirect"))
	}
	if tags := api.gameCreates[0].GetMetadata().GetTags(); !reflect.DeepEqual(tags, []string{"co-op", "survival"}) {
		t.Errorf("tags = %v", tags)
	}
	w = gamePageRequest(t, api, http.MethodPost, "/games/1/edit", url.Values{"name": {"Valheim 2"}}, nil)
	if w.Code != http.StatusOK || len(api.gameUpdates) != 1 || api.gameUpdates[0].GetName() != "Valheim 2" || w.Header().Get("HX-Redirect") != "/games/1" {
		t.Fatalf("edit: status = %d, updates = %v, redirect %q", w.Code, api.gameUpdates, w.Header().Get("HX-Redirect"))
	}
}

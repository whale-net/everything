package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/manmanv2/envlayers"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeDeploymentPageAPIClient is a stateful fake for the Deployment page:
// patch writes mutate the patch list so a re-render reflects them.
// Un-overridden RPCs panic on the nil embedded interface.
type fakeDeploymentPageAPIClient struct {
	manmanpb.ManManAPIClient

	sgc        *manmanpb.ServerGameConfig
	gc         *manmanpb.GameConfig
	strategies []*manmanpb.ConfigurationStrategy
	patches    []*manmanpb.ConfigurationPatch
	sessions   []*manmanpb.Session
	volumes    []*manmanpb.GameConfigVolume

	createPatchReqs []*manmanpb.CreateConfigurationPatchRequest
	updatePatchReqs []*manmanpb.UpdateConfigurationPatchRequest
	deletePatchIDs  []int64
	listSessionReqs []*manmanpb.ListSessionsRequest

	actions     []*manmanpb.ActionDefinition
	definitions []*manmanpb.ActionDefinition
	backups     []*manmanpb.Backup

	sendInputs   []*manmanpb.SendInputRequest
	sendInputErr error
	executeReqs  []*manmanpb.ExecuteActionRequest
	executeResp  *manmanpb.ExecuteActionResponse
	triggerReqs  []*manmanpb.TriggerBackupRequest
	triggerErr   error
	restartReqs  []*manmanpb.RestartDeploymentRequest
	restartErr   error

	// Settings editor: the server's allowed ranges, the env override
	// scope version (bumped by every patch write) and port updates.
	ranges        []*manmanpb.PortRange
	envVersion    int64
	sgcUpdateReqs []*manmanpb.UpdateServerGameConfigRequest
	sgcUpdateErr  error
}

func (f *fakeDeploymentPageAPIClient) GetConfigurationPatchScope(ctx context.Context, in *manmanpb.GetConfigurationPatchScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetConfigurationPatchScopeResponse, error) {
	return &manmanpb.GetConfigurationPatchScopeResponse{Scope: &manmanpb.ConfigurationPatchScope{
		StrategyId: in.StrategyId, Level: in.Level, EntityId: in.EntityId, Version: f.envVersion,
	}}, nil
}

func (f *fakeDeploymentPageAPIClient) ListAllocatedPorts(ctx context.Context, in *manmanpb.ListAllocatedPortsRequest, opts ...grpc.CallOption) (*manmanpb.ListAllocatedPortsResponse, error) {
	return &manmanpb.ListAllocatedPortsResponse{}, nil
}

func (f *fakeDeploymentPageAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	return &manmanpb.ListServerGameConfigsResponse{Configs: []*manmanpb.ServerGameConfig{f.sgc}}, nil
}

func (f *fakeDeploymentPageAPIClient) UpdateServerGameConfig(ctx context.Context, in *manmanpb.UpdateServerGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.UpdateServerGameConfigResponse, error) {
	f.sgcUpdateReqs = append(f.sgcUpdateReqs, in)
	if f.sgcUpdateErr != nil {
		return nil, f.sgcUpdateErr
	}
	f.sgc.PortBindings = in.PortBindings
	return &manmanpb.UpdateServerGameConfigResponse{Config: f.sgc}, nil
}

func (f *fakeDeploymentPageAPIClient) GetServerGameConfig(ctx context.Context, in *manmanpb.GetServerGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetServerGameConfigResponse, error) {
	return &manmanpb.GetServerGameConfigResponse{Config: f.sgc}, nil
}

func (f *fakeDeploymentPageAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	return &manmanpb.GetGameConfigResponse{Config: f.gc}, nil
}

func (f *fakeDeploymentPageAPIClient) GetGame(ctx context.Context, in *manmanpb.GetGameRequest, opts ...grpc.CallOption) (*manmanpb.GetGameResponse, error) {
	return &manmanpb.GetGameResponse{Game: &manmanpb.Game{GameId: in.GameId, Name: "Valheim"}}, nil
}

func (f *fakeDeploymentPageAPIClient) GetServer(ctx context.Context, in *manmanpb.GetServerRequest, opts ...grpc.CallOption) (*manmanpb.GetServerResponse, error) {
	return &manmanpb.GetServerResponse{Server: &manmanpb.Server{ServerId: in.ServerId, Name: "host-01", AllowedPortRanges: f.ranges}}, nil
}

func (f *fakeDeploymentPageAPIClient) ListSessions(ctx context.Context, in *manmanpb.ListSessionsRequest, opts ...grpc.CallOption) (*manmanpb.ListSessionsResponse, error) {
	f.listSessionReqs = append(f.listSessionReqs, in)
	if in.LiveOnly {
		var live []*manmanpb.Session
		for _, s := range f.sessions {
			if s.Status == "running" {
				live = append(live, s)
			}
		}
		return &manmanpb.ListSessionsResponse{Sessions: live}, nil
	}
	// Like the API: newest first, status-filtered, offset page tokens.
	var matched []*manmanpb.Session
	for _, s := range f.sessions {
		if len(in.StatusFilter) == 0 || slices.Contains(in.StatusFilter, s.Status) {
			matched = append(matched, s)
		}
	}
	sort.SliceStable(matched, func(i, j int) bool { return matched[i].SessionId > matched[j].SessionId })
	offset, _ := strconv.Atoi(in.PageToken)
	matched = matched[min(offset, len(matched)):]
	resp := &manmanpb.ListSessionsResponse{Sessions: matched}
	if size := int(in.PageSize); size > 0 && len(matched) > size {
		resp.Sessions = matched[:size]
		resp.NextPageToken = strconv.Itoa(offset + size)
	}
	return resp, nil
}

func (f *fakeDeploymentPageAPIClient) ListPendingRestarts(ctx context.Context, in *manmanpb.ListPendingRestartsRequest, opts ...grpc.CallOption) (*manmanpb.ListPendingRestartsResponse, error) {
	return &manmanpb.ListPendingRestartsResponse{}, nil
}

func (f *fakeDeploymentPageAPIClient) GetSessionActions(ctx context.Context, in *manmanpb.GetSessionActionsRequest, opts ...grpc.CallOption) (*manmanpb.GetSessionActionsResponse, error) {
	if f.actions != nil {
		return &manmanpb.GetSessionActionsResponse{Actions: f.actions}, nil
	}
	return &manmanpb.GetSessionActionsResponse{Actions: []*manmanpb.ActionDefinition{
		{ActionId: 9, Name: "save", Label: "Save world", Enabled: true},
	}}, nil
}

// ListActionDefinitions returns the definitions at the requested level.
func (f *fakeDeploymentPageAPIClient) ListActionDefinitions(ctx context.Context, in *manmanpb.ListActionDefinitionsRequest, opts ...grpc.CallOption) (*manmanpb.ListActionDefinitionsResponse, error) {
	level, id := "game", in.GetGameId()
	switch {
	case in.ConfigId != nil:
		level, id = "game_config", in.GetConfigId()
	case in.SgcId != nil:
		level, id = "server_game_config", in.GetSgcId()
	}
	var out []*manmanpb.ActionDefinition
	for _, d := range f.definitions {
		if d.DefinitionLevel == level && d.EntityId == id {
			out = append(out, d)
		}
	}
	return &manmanpb.ListActionDefinitionsResponse{Actions: out}, nil
}

func (f *fakeDeploymentPageAPIClient) ListBackups(ctx context.Context, in *manmanpb.ListBackupsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupsResponse, error) {
	return &manmanpb.ListBackupsResponse{Backups: f.backups}, nil
}

func (f *fakeDeploymentPageAPIClient) TriggerBackup(ctx context.Context, in *manmanpb.TriggerBackupRequest, opts ...grpc.CallOption) (*manmanpb.TriggerBackupResponse, error) {
	f.triggerReqs = append(f.triggerReqs, in)
	if f.triggerErr != nil {
		return nil, f.triggerErr
	}
	f.backups = append([]*manmanpb.Backup{{BackupId: 999, ServerGameConfigId: in.ServerGameConfigId, Status: "pending", CreatedAt: time.Now().Unix()}}, f.backups...)
	return &manmanpb.TriggerBackupResponse{BackupId: 999}, nil
}

func (f *fakeDeploymentPageAPIClient) SendInput(ctx context.Context, in *manmanpb.SendInputRequest, opts ...grpc.CallOption) (*manmanpb.SendInputResponse, error) {
	f.sendInputs = append(f.sendInputs, in)
	if f.sendInputErr != nil {
		return nil, f.sendInputErr
	}
	return &manmanpb.SendInputResponse{}, nil
}

func (f *fakeDeploymentPageAPIClient) ExecuteAction(ctx context.Context, in *manmanpb.ExecuteActionRequest, opts ...grpc.CallOption) (*manmanpb.ExecuteActionResponse, error) {
	f.executeReqs = append(f.executeReqs, in)
	if f.executeResp != nil {
		return f.executeResp, nil
	}
	return &manmanpb.ExecuteActionResponse{Success: true, RenderedCommand: "say " + in.InputValues["message"]}, nil
}

func (f *fakeDeploymentPageAPIClient) RestartDeployment(ctx context.Context, in *manmanpb.RestartDeploymentRequest, opts ...grpc.CallOption) (*manmanpb.RestartDeploymentResponse, error) {
	f.restartReqs = append(f.restartReqs, in)
	if f.restartErr != nil {
		return nil, f.restartErr
	}
	return &manmanpb.RestartDeploymentResponse{}, nil
}

func (f *fakeDeploymentPageAPIClient) ListGameConfigVolumes(ctx context.Context, in *manmanpb.ListGameConfigVolumesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigVolumesResponse, error) {
	return &manmanpb.ListGameConfigVolumesResponse{Volumes: f.volumes}, nil
}

func (f *fakeDeploymentPageAPIClient) ListBackupConfigs(ctx context.Context, in *manmanpb.ListBackupConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupConfigsResponse, error) {
	return &manmanpb.ListBackupConfigsResponse{Configs: []*manmanpb.BackupConfig{{BackupConfigId: 44, VolumeId: in.VolumeId}}}, nil
}

func (f *fakeDeploymentPageAPIClient) ListConfigurationStrategies(ctx context.Context, in *manmanpb.ListConfigurationStrategiesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationStrategiesResponse, error) {
	return &manmanpb.ListConfigurationStrategiesResponse{Strategies: f.strategies}, nil
}

func (f *fakeDeploymentPageAPIClient) ListConfigurationPatches(ctx context.Context, in *manmanpb.ListConfigurationPatchesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationPatchesResponse, error) {
	var out []*manmanpb.ConfigurationPatch
	for _, p := range f.patches {
		if in.StrategyId != nil && p.StrategyId != *in.StrategyId {
			continue
		}
		if in.PatchLevel != nil && p.PatchLevel != *in.PatchLevel {
			continue
		}
		if in.EntityId != nil && p.EntityId != *in.EntityId {
			continue
		}
		out = append(out, p)
	}
	return &manmanpb.ListConfigurationPatchesResponse{Patches: out}, nil
}

func (f *fakeDeploymentPageAPIClient) CreateConfigurationPatch(ctx context.Context, in *manmanpb.CreateConfigurationPatchRequest, opts ...grpc.CallOption) (*manmanpb.CreateConfigurationPatchResponse, error) {
	f.createPatchReqs = append(f.createPatchReqs, in)
	f.envVersion++
	p := &manmanpb.ConfigurationPatch{
		PatchId: int64(300 + len(f.createPatchReqs)), StrategyId: in.StrategyId, PatchLevel: in.PatchLevel,
		EntityId: in.EntityId, PatchContent: in.PatchContent, PatchFormat: in.PatchFormat, PatchOrder: in.PatchOrder,
	}
	f.patches = append(f.patches, p)
	return &manmanpb.CreateConfigurationPatchResponse{Patch: p}, nil
}

func (f *fakeDeploymentPageAPIClient) UpdateConfigurationPatch(ctx context.Context, in *manmanpb.UpdateConfigurationPatchRequest, opts ...grpc.CallOption) (*manmanpb.UpdateConfigurationPatchResponse, error) {
	f.updatePatchReqs = append(f.updatePatchReqs, in)
	f.envVersion++
	for _, p := range f.patches {
		if p.PatchId == in.PatchId {
			p.PatchContent = in.PatchContent
			return &manmanpb.UpdateConfigurationPatchResponse{Patch: p}, nil
		}
	}
	return &manmanpb.UpdateConfigurationPatchResponse{}, nil
}

func (f *fakeDeploymentPageAPIClient) DeleteConfigurationPatch(ctx context.Context, in *manmanpb.DeleteConfigurationPatchRequest, opts ...grpc.CallOption) (*manmanpb.DeleteConfigurationPatchResponse, error) {
	f.deletePatchIDs = append(f.deletePatchIDs, in.PatchId)
	f.envVersion++
	kept := f.patches[:0]
	for _, p := range f.patches {
		if p.PatchId != in.PatchId {
			kept = append(kept, p)
		}
	}
	f.patches = kept
	return &manmanpb.DeleteConfigurationPatchResponse{}, nil
}

// newDeploymentPageFixtures: deployment 7 (server 2) on config 3 of game 1.
// BASE_ONLY comes only from the env strategy base template, CFG_VAR from
// the config template, CFG_PATCHED from a config-level patch, and
// OVR_VAR from a deployment-level patch; SHARED is set at every layer.
func newDeploymentPageFixtures() *fakeDeploymentPageAPIClient {
	return &fakeDeploymentPageAPIClient{
		sgc: &manmanpb.ServerGameConfig{ServerGameConfigId: 7, ServerId: 2, GameConfigId: 3, Status: "active",
			PortBindings: []*manmanpb.PortBinding{{ContainerPort: 2456, HostPort: 32456, Protocol: "UDP"}}},
		gc: &manmanpb.GameConfig{ConfigId: 3, GameId: 1, Name: "vanilla",
			EnvTemplate: map[string]string{"CFG_VAR": "from-config", "SHARED": "config"}},
		strategies: []*manmanpb.ConfigurationStrategy{
			{StrategyId: 55, GameId: 1, StrategyType: "env_vars", Name: "Environment Variables",
				BaseTemplate: "BASE_ONLY=from-game\nSHARED=game"},
			{StrategyId: 56, GameId: 1, StrategyType: "file_properties", Name: "Server Properties",
				BaseTemplate: "NOT_ENV=x"},
		},
		patches: []*manmanpb.ConfigurationPatch{
			{PatchId: 10, StrategyId: 55, PatchLevel: "game_config", EntityId: 3, PatchContent: "CFG_PATCHED=patched", PatchFormat: "properties"},
			{PatchId: 11, StrategyId: 55, PatchLevel: "server_game_config", EntityId: 7, PatchContent: "OVR_VAR=mine\nSHARED=deployment", PatchFormat: "properties"},
			{PatchId: 12, StrategyId: 56, PatchLevel: "server_game_config", EntityId: 7, PatchContent: "NOT_ENV=y", PatchFormat: "properties"},
		},
		sessions: []*manmanpb.Session{
			{SessionId: 90, ServerGameConfigId: 7, Status: "stopped", StartedAt: 1700000000, EndedAt: 1700003600},
			{SessionId: 91, ServerGameConfigId: 7, Status: "crashed", StartedAt: 1700010000, EndedAt: 1700010100},
		},
		volumes: []*manmanpb.GameConfigVolume{
			{VolumeId: 4, ConfigId: 3, Name: "world", VolumeType: "bind", ContainerPath: "/data", HostSubpath: "world"},
		},
		ranges:     []*manmanpb.PortRange{{Start: 32000, End: 33000, Protocol: "UDP"}},
		envVersion: 4,
	}
}

func deploymentPageTestApp(api *fakeDeploymentPageAPIClient) *App {
	return &App{grpc: &ControlClient{api: api}}
}

func getDeploymentPage(t *testing.T, app *App, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	app.handleDeploymentRoutes(w, req)
	return w
}

func postDeploymentPage(t *testing.T, app *App, target string, form map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(formEncode(form)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	app.handleDeploymentRoutes(w, req)
	return w
}

// envRowSources maps each rendered env row's key to its data-source.
func envRowSources(body string) map[string]string {
	re := regexp.MustCompile(`data-env-key="([^"]+)" data-source="([^"]+)"`)
	out := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// envRowHTML returns one env row's markup.
func envRowHTML(t *testing.T, body, key string) string {
	t.Helper()
	start := strings.Index(body, `data-env-key="`+key+`"`)
	if start < 0 {
		t.Fatalf("no env row for %s", key)
	}
	end := strings.Index(body[start:], "</tr>")
	return body[start : start+end]
}

func TestDeploymentPage_SettingsBadgePerLayer(t *testing.T) {
	api := newDeploymentPageFixtures()
	w := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7?tab=settings")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	want := map[string]string{
		"BASE_ONLY":   "game",
		"CFG_VAR":     "config",
		"CFG_PATCHED": "config",
		"OVR_VAR":     "deployment",
		"SHARED":      "deployment",
	}
	got := envRowSources(body)
	for k, src := range want {
		if got[k] != src {
			t.Errorf("%s source = %q, want %q (all: %v)", k, got[k], src, got)
		}
	}
	if _, ok := got["NOT_ENV"]; ok {
		t.Errorf("non-env strategy content leaked into env rows: %v", got)
	}

	for key, label := range map[string]string{"BASE_ONLY": "Game default", "CFG_VAR": "Config", "OVR_VAR": "Deployment override"} {
		if row := envRowHTML(t, body, key); !strings.Contains(row, label) {
			t.Errorf("%s row missing %q badge: %s", key, label, row)
		}
	}
	if row := envRowHTML(t, body, "SHARED"); !strings.Contains(row, "deployment") {
		t.Errorf("SHARED effective value should be the deployment value: %s", row)
	}
	if row := envRowHTML(t, body, "CFG_VAR"); !strings.Contains(row, `href="`+configEnvFieldURL(1, 3, "CFG_VAR")+`"`) {
		t.Errorf("Config-sourced row should link to the Config page field: %s", row)
	}
	if row := envRowHTML(t, body, "BASE_ONLY"); !strings.Contains(row, ">Override</button>") {
		t.Errorf("Game default row should offer Override: %s", row)
	}
	if row := envRowHTML(t, body, "OVR_VAR"); !strings.Contains(row, ">Remove override</button>") || strings.Contains(row, ">Override</button>") {
		t.Errorf("Deployment-only override row should offer Remove override only: %s", row)
	}
	if row := envRowHTML(t, body, "SHARED"); !strings.Contains(row, ">Revert to config</button>") || !strings.Contains(row, `Config value: <span class="font-mono">config</span>`) {
		t.Errorf("SHARED override should show the config value it replaces and Revert to config: %s", row)
	}
}

func TestDeploymentPage_LevelPathAndPorts(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7?tab=settings").Body.String()
	for _, needle := range []string{"Valheim", "vanilla", "host-01", "vanilla on host-01", `name="port.0.host" value="32456"`, "2456/udp", `Allowed on <a href="/servers/2" class="link">host-01</a>: 32000-33000/udp.`} {
		if !strings.Contains(body, needle) {
			t.Errorf("page missing %q", needle)
		}
	}
}

func TestDeploymentPage_OverrideHereCreatesPatchAndReRenders(t *testing.T) {
	api := newDeploymentPageFixtures()
	// Drop the existing deployment env patch so Override here must create one.
	api.patches = api.patches[:1]
	app := deploymentPageTestApp(api)

	w := postDeploymentPage(t, app, "/deployments/7/env/override", map[string]string{"key": "BASE_ONLY", "value": "tuned"})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != pages.DeploymentTabURL(7, pages.DeploymentTabSettings) {
		t.Errorf("redirect = %q", loc)
	}
	if len(api.createPatchReqs) != 1 {
		t.Fatalf("CreateConfigurationPatch calls = %d, want 1", len(api.createPatchReqs))
	}
	req := api.createPatchReqs[0]
	if req.StrategyId != 55 || req.PatchLevel != "server_game_config" || req.EntityId != 7 || req.PatchContent != "BASE_ONLY=tuned" {
		t.Errorf("unexpected create request: %+v", req)
	}

	body := getDeploymentPage(t, app, "/deployments/7?tab=settings").Body.String()
	if src := envRowSources(body)["BASE_ONLY"]; src != "deployment" {
		t.Errorf("after override BASE_ONLY source = %q, want deployment", src)
	}
	row := envRowHTML(t, body, "BASE_ONLY")
	if !strings.Contains(row, "tuned") || !strings.Contains(row, "Deployment override") {
		t.Errorf("after override row = %s", row)
	}
}

func TestDeploymentPage_OverrideHereHTMXRedirect(t *testing.T) {
	api := newDeploymentPageFixtures()
	app := deploymentPageTestApp(api)
	req := httptest.NewRequest(http.MethodPost, "/deployments/7/env/override", strings.NewReader("key=CFG_VAR&value=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	app.handleDeploymentRoutes(w, req)
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("htmx override: status=%d HX-Redirect=%q", w.Code, w.Header().Get("HX-Redirect"))
	}
	if len(api.updatePatchReqs) != 1 || api.updatePatchReqs[0].PatchId != 11 {
		t.Fatalf("expected update of existing patch 11, got %+v", api.updatePatchReqs)
	}
}

func TestDeploymentPage_RevertFallsBack(t *testing.T) {
	api := newDeploymentPageFixtures()
	app := deploymentPageTestApp(api)
	w := postDeploymentPage(t, app, "/deployments/7/env/revert", map[string]string{"key": "SHARED"})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := getDeploymentPage(t, app, "/deployments/7?tab=settings").Body.String()
	if src := envRowSources(body)["SHARED"]; src != "config" {
		t.Errorf("after revert SHARED source = %q, want config", src)
	}
}

func TestDeploymentPage_OverrideRejectsInvalidKey(t *testing.T) {
	api := newDeploymentPageFixtures()
	w := postDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7/env/override", map[string]string{"key": "bad key", "value": "v"})
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
	if len(api.createPatchReqs)+len(api.updatePatchReqs) != 0 {
		t.Errorf("invalid key must not write")
	}
}

func TestDeploymentPage_TabsRender(t *testing.T) {
	api := newDeploymentPageFixtures()
	app := deploymentPageTestApp(api)

	overview := getDeploymentPage(t, app, "/deployments/7").Body.String()
	if !strings.Contains(overview, `data-testid="deployment-overview-tab"`) || strings.Contains(overview, `data-testid="deployment-settings-tab"`) || strings.Contains(overview, `data-testid="deployment-sessions-tab"`) {
		t.Errorf("default tab should be Overview only")
	}
	if !strings.Contains(overview, `class="tab tab-active" aria-selected="true" href="/deployments/7"`) {
		t.Errorf("Overview tab should be active by default")
	}
	for _, href := range []string{`href="/deployments/7?tab=settings"`, `href="/deployments/7?tab=sessions"`} {
		if !strings.Contains(overview, href) {
			t.Errorf("tab link %s missing", href)
		}
	}
	if !strings.Contains(overview, ">3 overrides</span>") {
		t.Errorf("Settings tab should badge the deployment's 2 env overrides and 1 port binding")
	}

	settings := getDeploymentPage(t, app, "/deployments/7?tab=settings").Body.String()
	if !strings.Contains(settings, `data-testid="deployment-settings-tab"`) || strings.Contains(settings, `data-testid="deployment-overview-tab"`) {
		t.Errorf("?tab=settings should render the Settings tab only")
	}

	sessions := getDeploymentPage(t, app, "/deployments/7?tab=sessions").Body.String()
	if !strings.Contains(sessions, `data-testid="deployment-sessions-tab"`) || strings.Contains(sessions, `data-testid="deployment-settings-tab"`) {
		t.Fatalf("?tab=sessions should render the Sessions tab only")
	}
	i91, i90 := strings.Index(sessions, `data-session="91"`), strings.Index(sessions, `data-session="90"`)
	if i91 < 0 || i90 < 0 || i91 > i90 {
		t.Errorf("sessions should list newest first (91 before 90)")
	}
	if !strings.Contains(sessions, `href="/sessions/91"`) {
		t.Errorf("session row should link to the Session page")
	}
}

// sessionRowHTML returns the Sessions tab row for one session.
func sessionRowHTML(t *testing.T, body string, id int64) string {
	t.Helper()
	marker := fmt.Sprintf(`data-session="%d"`, id)
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("no row for session %d", id)
	}
	return body[start : start+strings.Index(body[start:], "</tr>")]
}

// Each row reads as a start time (absolute on hover) rather than an id,
// with ran-for in human units, crash notes and a Logs link.
func TestDeploymentSessionsTab_Rows(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7?tab=sessions").Body.String()
	tab := testIDSection(t, body, "deployment-sessions-tab")
	if strings.Contains(tab, "Session 90") || strings.Contains(tab, "Session 91") {
		t.Errorf("rows should not be titled by raw id:\n%s", tab)
	}

	stopped := sessionRowHTML(t, body, 90)
	started := time.Unix(1700000000, 0)
	for _, want := range []string{
		`datetime="` + started.UTC().Format(time.RFC3339) + `"`,
		`title="` + started.Local().Format("2 Jan 2006, 15:04 MST") + `"`,
		`aria-label="Session, `,
		`<td data-ran-for>1h</td>`,
		`href="/sessions/90" class="btn btn-sm btn-ghost">Logs</a>`,
		">Stopped<",
	} {
		if !strings.Contains(stopped, want) {
			t.Errorf("stopped row missing %s:\n%s", want, stopped)
		}
	}
	if !strings.Contains(stopped, `<td class="text-sm text-base-content/70" data-notes></td>`) {
		t.Errorf("a clean stop has no notes:\n%s", stopped)
	}

	crashed := sessionRowHTML(t, body, 91)
	for _, want := range []string{`<td data-ran-for>1m</td>`, `data-notes>crashed without an exit code</td>`, ">Crashed<"} {
		if !strings.Contains(crashed, want) {
			t.Errorf("crashed row missing %s:\n%s", want, crashed)
		}
	}
}

// The Sessions tab sits beside the shared deployment rail.
func TestDeploymentSessionsTab_Rail(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7?tab=sessions").Body.String()
	tab := body[strings.Index(body, `data-testid="deployment-sessions-tab"`):]
	if !strings.Contains(tab, `data-deployment-rail`) {
		t.Errorf("Sessions tab should render the shared rail")
	}
}

// Pages are 25 rows; « and » step between them and are disabled at the ends.
func TestDeploymentSessionsTab_Paginates(t *testing.T) {
	api := newDeploymentPageFixtures()
	api.sessions = nil
	for id := int64(1); id <= 30; id++ {
		api.sessions = append(api.sessions, &manmanpb.Session{SessionId: id, ServerGameConfigId: 7, Status: "stopped", StartedAt: 1700000000 + id*3600, EndedAt: 1700000000 + id*3600 + 60})
	}
	app := deploymentPageTestApp(api)

	first := getDeploymentPage(t, app, "/deployments/7?tab=sessions").Body.String()
	if n := strings.Count(first, `<tr class="hover" data-session=`); n != 25 {
		t.Errorf("page 1 rows = %d, want 25", n)
	}
	if !strings.Contains(first, `data-session="30"`) || strings.Contains(first, `data-session="5"`) {
		t.Errorf("page 1 should hold the newest 25 sessions")
	}
	if !strings.Contains(first, `href="/deployments/7?tab=sessions&amp;page=2" aria-label="Next page"`) {
		t.Errorf("page 1 should link to page 2")
	}
	if strings.Contains(first, `aria-label="Previous page"`) {
		t.Errorf("page 1 should not link back")
	}

	api.listSessionReqs = nil
	second := getDeploymentPage(t, app, "/deployments/7?tab=sessions&page=2").Body.String()
	if n := strings.Count(second, `<tr class="hover" data-session=`); n != 5 {
		t.Errorf("page 2 rows = %d, want 5", n)
	}
	if !strings.Contains(second, `data-session="5"`) || strings.Contains(second, `data-session="6"`) {
		t.Errorf("page 2 should hold sessions 5..1")
	}
	if !strings.Contains(second, `href="/deployments/7?tab=sessions" aria-label="Previous page"`) || strings.Contains(second, `aria-label="Next page"`) {
		t.Errorf("page 2 should link back and have no next page")
	}
	if !strings.Contains(second, `aria-current="page">2</span>`) {
		t.Errorf("pager should mark page 2 current")
	}
	var tokened bool
	for _, req := range api.listSessionReqs {
		tokened = tokened || req.PageToken != ""
	}
	if !tokened {
		t.Errorf("page 2 should follow the API's page token")
	}

	past := getDeploymentPage(t, app, "/deployments/7?tab=sessions&page=9").Body.String()
	if !strings.Contains(past, `aria-current="page">2</span>`) {
		t.Errorf("a page past the end should serve the last page")
	}
}

// Status chips narrow the list server-side; an unknown status means All.
func TestDeploymentSessionsTab_StatusFilter(t *testing.T) {
	api := newDeploymentPageFixtures()
	app := deploymentPageTestApp(api)

	api.listSessionReqs = nil
	body := getDeploymentPage(t, app, "/deployments/7?tab=sessions&status=crashed").Body.String()
	if !strings.Contains(body, `data-session="91"`) || strings.Contains(body, `data-session="90"`) {
		t.Errorf("crashed filter should list only session 91")
	}
	var filtered bool
	for _, req := range api.listSessionReqs {
		filtered = filtered || slices.Equal(req.StatusFilter, []string{"crashed"})
	}
	if !filtered {
		t.Errorf("crashed filter should be sent to the API")
	}
	if !regexp.MustCompile(`class="btn btn-sm join-item btn-active" href="/deployments/7\?tab=sessions&amp;status=crashed" aria-current="true"`).MatchString(body) {
		t.Errorf("Crashed chip should be active")
	}

	none := getDeploymentPage(t, app, "/deployments/7?tab=sessions&status=completed").Body.String()
	if !strings.Contains(none, "This deployment has no completed sessions.") {
		t.Errorf("empty filter should say so")
	}

	bogus := getDeploymentPage(t, app, "/deployments/7?tab=sessions&status=bogus").Body.String()
	if !strings.Contains(bogus, `data-session="90"`) || !strings.Contains(bogus, `data-session="91"`) {
		t.Errorf("unknown status should list all sessions")
	}
}

func TestDeploymentPage_VolumesShowOneNote(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7?tab=settings").Body.String()
	if n := strings.Count(body, `data-testid="deployment-volume-note"`); n != 1 {
		t.Errorf("volume notes = %d, want 1", n)
	}
	for _, label := range []string{"Location", "Size", "Restore from backup", "Wipe"} {
		if strings.Contains(body, ">"+label+"</button>") {
			t.Errorf("volume placeholder %q should be folded into the note", label)
		}
	}
	if !strings.Contains(body, `name="backup_config_id" value="44"`) {
		t.Errorf("Back up now for backup config 44 missing")
	}
}

func TestDeploymentPage_LiveSessionControls(t *testing.T) {
	api := newDeploymentPageFixtures()
	api.sessions = append(api.sessions, &manmanpb.Session{SessionId: 92, ServerGameConfigId: 7, Status: "running", StartedAt: 1700020000})
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	commands := testIDSection(t, body, "deployment-commands")
	if !strings.Contains(commands, "Save world") || !strings.Contains(commands, `hx-post="/sgc/7/actions/run"`) || !strings.Contains(commands, `name="action_id" value="9"`) {
		t.Errorf("live game command should post its action to /sgc/7/actions/run:\n%s", commands)
	}
	if strings.Contains(commands, "disabled") {
		t.Errorf("commands must be enabled while the server runs:\n%s", commands)
	}
}

func TestDeploymentPage_BadRequests(t *testing.T) {
	app := deploymentPageTestApp(newDeploymentPageFixtures())
	if w := getDeploymentPage(t, app, "/deployments/abc"); w.Code != http.StatusBadRequest {
		t.Errorf("non-numeric id status = %d, want 400", w.Code)
	}
	if w := postDeploymentPage(t, app, "/deployments/7", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST page status = %d, want 405", w.Code)
	}
	if w := getDeploymentPage(t, app, "/deployments/7/env/override"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET override status = %d, want 405", w.Code)
	}
}

// The header badge follows the latest session, not the record's active flag.
func TestDeploymentPage_HeaderStatusFollowsLiveSession(t *testing.T) {
	api := newDeploymentPageFixtures()
	statusRe := regexp.MustCompile(`data-deployment-status>\s*<span[^>]*>([^<]+)</span>`)
	headerStatus := func() string {
		body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
		m := statusRe.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no header status badge")
		}
		return m[1]
	}
	if got := headerStatus(); got != "Crashed" {
		t.Errorf("header status = %q, want the latest session's Crashed", got)
	}
	api.sessions = append(api.sessions, &manmanpb.Session{SessionId: 92, ServerGameConfigId: 7, Status: "running", StartedAt: 1700020000})
	if got := headerStatus(); got != "Running" {
		t.Errorf("header status = %q, want Running for a live session", got)
	}
	api.sessions = nil
	if got := headerStatus(); got != "Never deployed" {
		t.Errorf("header status = %q, want Never deployed with no sessions", got)
	}
}

// testIDSection returns the markup from data-testid=id up to the next
// data-testid (or the end of the page).
func testIDSection(t *testing.T, body, id string) string {
	t.Helper()
	marker := `data-testid="` + id + `"`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("no %s in page", marker)
	}
	rest := body[start+len(marker):]
	if end := strings.Index(rest, `data-testid="`); end >= 0 {
		return marker + rest[:end]
	}
	return marker + rest
}

// postSGC posts a form to an /sgc/ route as htmx (or plain when htmx is false).
func postSGC(t *testing.T, app *App, target string, form map[string]string, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(formEncode(form)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	app.handleSGCRoutes(w, req)
	return w
}

func withLiveSession(api *fakeDeploymentPageAPIClient) *fakeDeploymentPageAPIClient {
	api.sessions = append(api.sessions, &manmanpb.Session{SessionId: 92, ServerGameConfigId: 7, Status: "running", StartedAt: time.Now().Add(-(3*time.Hour + 12*time.Minute)).Unix()})
	return api
}

// The Overview tab holds the console, game commands, recent backups,
// recent sessions and the shared rail, under the shared header.
func TestDeploymentOverview_Sections(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	now := time.Now()
	api.backups = []*manmanpb.Backup{
		{BackupId: 70, ServerGameConfigId: 7, Status: "completed", SizeBytes: 212 << 20, CreatedAt: now.Add(-74 * time.Minute).Unix()},
		{BackupId: 71, ServerGameConfigId: 7, Status: "failed", CreatedAt: now.Add(-14 * time.Minute).Unix()},
	}
	w := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	console := testIDSection(t, body, "deployment-console")
	for _, want := range []string{`data-session-id="92"`, `hx-post="/sgc/7/console"`, `name="command"`, `hx-indicator="#deployment-console-pending"`, ">Live<", ">Warnings<", ">Errors<"} {
		if !strings.Contains(console, want) {
			t.Errorf("console missing %s:\n%s", want, console)
		}
	}
	if !strings.Contains(body, `id="deployment-console-pending"`) {
		t.Errorf("console pending indicator missing")
	}

	backups := testIDSection(t, body, "deployment-recent-backups")
	for _, want := range []string{`hx-post="/deployments/7/backup"`, `name="backup_config_id" value="44"`, `name="from" value="overview"`, `hx-indicator="#deployment-backup-pending"`, ">Back up now<", "14m ago", "1h 14m ago", ">212 MB<", ">None<", `href="/backups?run=71"`} {
		if !strings.Contains(backups, want) {
			t.Errorf("recent backups missing %s:\n%s", want, backups)
		}
	}
	if strings.Index(backups, "run=71") > strings.Index(backups, "run=70") {
		t.Errorf("recent backups should list newest first")
	}

	sessions := testIDSection(t, body, "deployment-recent-sessions")
	for _, want := range []string{`href="/sessions/92"`, `href="/sessions/91"`, `href="/sessions/90"`, ">Running<", ">Crashed<", `href="/deployments/7?tab=sessions"`} {
		if !strings.Contains(sessions, want) {
			t.Errorf("recent sessions missing %s:\n%s", want, sessions)
		}
	}

	rail := body[strings.Index(body, "data-deployment-rail"):]
	for _, want := range []string{"Up for", "3h 12m", "Last backup", "14m ago", `href="/backups?run=71"`, ">host-01</a>", ">vanilla</a>"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail missing %s", want)
		}
	}
}

// Restart is a ghost button and Stop is red; both confirm first and post
// from the header so the handler swaps the header back.
func TestDeploymentOverview_HeaderActionsConfirm(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	header := body[strings.Index(body, `id="deployment-header-7"`):strings.Index(body, `role="tablist"`)]
	for verb, class := range map[string]string{"restart": `class="btn btn-ghost">Restart<`, "stop": `class="btn btn-error">Stop<`} {
		re := regexp.MustCompile(`(?s)<form[^>]*hx-post="/sessions/deployments/7/` + verb + `"[^>]*hx-confirm="[^"]+"[^>]*>.*?name="from" value="deployment-header".*?</form>`)
		form := re.FindString(header)
		if form == "" {
			t.Fatalf("%s form missing, not confirmed, or not posting from the header:\n%s", verb, header)
		}
		if !strings.Contains(form, class) {
			t.Errorf("%s button should be %s:\n%s", verb, class, form)
		}
	}
	if !strings.Contains(header, `hx-target="#deployment-header-7"`) {
		t.Errorf("header actions should swap the header")
	}
}

// Game commands with arguments render them inline as shared fields.
func TestDeploymentOverview_CommandInputsUseSharedFields(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	api.actions = []*manmanpb.ActionDefinition{
		{ActionId: 5, Name: "broadcast", Label: "Broadcast message", Description: "Shows a message to everyone online.", DefinitionLevel: "game_config", Enabled: true,
			CommandTemplate: "say {{.message}}",
			InputFields: []*manmanpb.ActionInputField{
				{Name: "message", Label: "Message", FieldType: "text", Required: true, DefaultValue: "Restarting soon", HelpText: "Shown to every player."},
				{Name: "color", Label: "Colour", FieldType: "select", DisplayOrder: 1, Options: []*manmanpb.ActionInputOption{{Value: "red", Label: "Red"}, {Value: "blue", Label: "Blue", IsDefault: true}}},
			}},
		{ActionId: 6, Name: "reset", Label: "Reset raids", Enabled: true, RequiresConfirmation: true, ConfirmationMessage: "Reset every raid?"},
		{ActionId: 7, Name: "off", Label: "Disabled one", Enabled: false},
	}
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	commands := testIDSection(t, body, "deployment-commands")

	row := commands[strings.Index(commands, `data-command="5"`):strings.Index(commands, `data-command="6"`)]
	for _, want := range []string{
		`<label class="fieldset" for="command-5-message"><span class="fieldset-legend">Message</span>`,
		`name="message" value="Restarting soon"`,
		"Shown to every player.",
		`<span class="fieldset-legend">Colour</span>`,
		`<option value="blue" selected>Blue</option>`,
		`hx-post="/sgc/7/actions/run"`, `name="action_id" value="5"`,
		">Config<", "say {{.message}}", ">Run…<",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("broadcast row missing %s:\n%s", want, row)
		}
	}
	reset := commands[strings.Index(commands, `data-command="6"`):]
	if !strings.Contains(reset, `hx-confirm="Reset every raid?"`) || !strings.Contains(reset, ">Confirms<") {
		t.Errorf("confirming command should ask first:\n%s", reset)
	}
	if strings.Contains(commands, "Disabled one") {
		t.Errorf("disabled actions must not be listed")
	}
}

// With no live session commands are listed from their definitions but
// disabled with a reason, and the console can't send.
func TestDeploymentOverview_NotRunningDisablesCommandsAndConsole(t *testing.T) {
	api := newDeploymentPageFixtures()
	api.definitions = []*manmanpb.ActionDefinition{
		{ActionId: 1, Label: "Save world", DefinitionLevel: "game", EntityId: 1, Enabled: true},
		{ActionId: 2, Label: "Kick all", DefinitionLevel: "server_game_config", EntityId: 7, Enabled: true},
	}
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	commands := testIDSection(t, body, "deployment-commands")
	for _, want := range []string{"Save world", "Kick all", ">Game default<", ">Deployment override<", `disabled title="The server is not running"`} {
		if !strings.Contains(commands, want) {
			t.Errorf("commands missing %s:\n%s", want, commands)
		}
	}
	if strings.Contains(commands, "hx-post") {
		t.Errorf("commands must not post while the server is stopped:\n%s", commands)
	}
	console := testIDSection(t, body, "deployment-console")
	if strings.Contains(console, "data-session-id") || !strings.Contains(console, ">Not running<") || !strings.Contains(console, "Start the server to send console commands.") {
		t.Errorf("console should be idle while stopped:\n%s", console)
	}
}

func TestDeploymentConsole_SendsToLiveSession(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	w := postSGC(t, deploymentPageTestApp(api), "/sgc/7/console", map[string]string{"command": "say hello"}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if len(api.sendInputs) != 1 || api.sendInputs[0].SessionId != 92 || string(api.sendInputs[0].Input) != "say hello\n" {
		t.Fatalf("SendInput calls = %+v, want one to session 92 with a trailing newline", api.sendInputs)
	}
	trigger := w.Header().Get("HX-Trigger")
	if !strings.Contains(trigger, `"type":"success"`) || !strings.Contains(trigger, "Sent: say hello") {
		t.Errorf("success toast missing: %s", trigger)
	}
	body := w.Body.String()
	if !strings.Contains(body, `id="deployment-console-form"`) || strings.Contains(body, "say hello") {
		t.Errorf("response should be the empty console form: %s", body)
	}
}

func TestDeploymentConsole_Failures(t *testing.T) {
	t.Run("not running", func(t *testing.T) {
		api := newDeploymentPageFixtures()
		w := postSGC(t, deploymentPageTestApp(api), "/sgc/7/console", map[string]string{"command": "say hi"}, true)
		if w.Code != http.StatusConflict || w.Header().Get("HX-Reswap") != "none" || !strings.Contains(w.Header().Get("HX-Trigger"), "not running") {
			t.Errorf("status=%d reswap=%q trigger=%q", w.Code, w.Header().Get("HX-Reswap"), w.Header().Get("HX-Trigger"))
		}
		if len(api.sendInputs) != 0 {
			t.Errorf("must not send without a live session")
		}
	})
	t.Run("empty command", func(t *testing.T) {
		api := withLiveSession(newDeploymentPageFixtures())
		w := postSGC(t, deploymentPageTestApp(api), "/sgc/7/console", map[string]string{"command": "  "}, true)
		if w.Code != http.StatusBadRequest || len(api.sendInputs) != 0 {
			t.Errorf("status=%d sends=%d", w.Code, len(api.sendInputs))
		}
	})
	t.Run("send fails", func(t *testing.T) {
		api := withLiveSession(newDeploymentPageFixtures())
		api.sendInputErr = status.Error(codes.Unavailable, "host is offline")
		w := postSGC(t, deploymentPageTestApp(api), "/sgc/7/console", map[string]string{"command": "say hi"}, true)
		trigger := w.Header().Get("HX-Trigger")
		if w.Header().Get("HX-Reswap") != "none" || !strings.Contains(trigger, `"type":"error"`) || !strings.Contains(trigger, "Could not send the command") {
			t.Errorf("status=%d reswap=%q trigger=%q", w.Code, w.Header().Get("HX-Reswap"), trigger)
		}
	})
	t.Run("GET", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sgc/7/console", nil)
		w := httptest.NewRecorder()
		deploymentPageTestApp(newDeploymentPageFixtures()).handleSGCRoutes(w, req)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET status = %d, want 405", w.Code)
		}
	})
}

func TestDeploymentRunAction(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	w := postSGC(t, deploymentPageTestApp(api), "/sgc/7/actions/run", map[string]string{"action_id": "5", "message": "Restarting in 5 minutes"}, true)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if len(api.executeReqs) != 1 {
		t.Fatalf("ExecuteAction calls = %d", len(api.executeReqs))
	}
	req := api.executeReqs[0]
	if req.SessionId != 92 || req.ActionId != 5 || req.InputValues["message"] != "Restarting in 5 minutes" || len(req.InputValues) != 1 {
		t.Errorf("unexpected execute request: %+v", req)
	}
	if trigger := w.Header().Get("HX-Trigger"); !strings.Contains(trigger, "Sent: say Restarting in 5 minutes") {
		t.Errorf("success toast missing: %s", trigger)
	}

	api.executeResp = &manmanpb.ExecuteActionResponse{Success: false, ErrorMessage: "message is required"}
	w = postSGC(t, deploymentPageTestApp(api), "/sgc/7/actions/run", map[string]string{"action_id": "5"}, true)
	if w.Header().Get("HX-Reswap") != "none" || !strings.Contains(w.Header().Get("HX-Trigger"), "message is required") {
		t.Errorf("failed run should toast the reason: status=%d trigger=%q", w.Code, w.Header().Get("HX-Trigger"))
	}

	stopped := newDeploymentPageFixtures()
	w = postSGC(t, deploymentPageTestApp(stopped), "/sgc/7/actions/run", map[string]string{"action_id": "5"}, true)
	if w.Code != http.StatusConflict || len(stopped.executeReqs) != 0 {
		t.Errorf("run without a live session: status=%d calls=%d", w.Code, len(stopped.executeReqs))
	}
}

// Back up now from the Overview swaps the Recent backups card with a toast.
func TestDeploymentOverview_BackUpNowSwapsCard(t *testing.T) {
	api := newDeploymentPageFixtures()
	req := httptest.NewRequest(http.MethodPost, "/deployments/7/backup", strings.NewReader("backup_config_id=44&from=overview"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	deploymentPageTestApp(api).handleDeploymentRoutes(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if len(api.triggerReqs) != 1 || api.triggerReqs[0].BackupConfigId != 44 || api.triggerReqs[0].ServerGameConfigId != 7 {
		t.Fatalf("TriggerBackup calls = %+v", api.triggerReqs)
	}
	if w.Header().Get("HX-Redirect") != "" {
		t.Errorf("Overview backup must swap in place, not redirect")
	}
	if trigger := w.Header().Get("HX-Trigger"); !strings.Contains(trigger, "Backup started.") || !strings.Contains(trigger, `"type":"success"`) {
		t.Errorf("success toast missing: %s", trigger)
	}
	body := w.Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), `<div id="deployment-recent-backups"`) || !strings.Contains(body, `data-backup="999"`) || !strings.Contains(body, ">Pending<") {
		t.Errorf("response should be the refreshed card with the new run: %s", body)
	}

	api.triggerErr = status.Error(codes.FailedPrecondition, "a backup is already running")
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/deployments/7/backup", strings.NewReader("backup_config_id=44&from=overview"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	deploymentPageTestApp(api).handleDeploymentRoutes(w, req)
	if w.Header().Get("HX-Reswap") != "none" || !strings.Contains(w.Header().Get("HX-Trigger"), `"type":"error"`) {
		t.Errorf("failed backup should toast an error without swapping: status=%d trigger=%q", w.Code, w.Header().Get("HX-Trigger"))
	}
}

// A header Restart/Stop swaps the header back with a toast.
func TestDeploymentHeaderAction_ReRendersHeaderWithToast(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	app := deploymentPageTestApp(api)
	post := func(htmx bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/sessions/deployments/7/restart", strings.NewReader("from=deployment-header"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if htmx {
			req.Header.Set("HX-Request", "true")
		}
		w := httptest.NewRecorder()
		app.handleDeploymentAction(w, req)
		return w
	}

	w := post(true)
	if w.Code != http.StatusOK || len(api.restartReqs) != 1 {
		t.Fatalf("status=%d restarts=%d body=%s", w.Code, len(api.restartReqs), w.Body.String())
	}
	body := w.Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), `<div id="deployment-header-7" data-deployment-header>`) || !strings.Contains(body, "vanilla on host-01") {
		t.Errorf("response should be the deployment header: %s", body)
	}
	if strings.Contains(body, "<tr") {
		t.Errorf("header action must not answer with a deployment row")
	}
	if trigger := w.Header().Get("HX-Trigger"); !strings.Contains(trigger, "Restart requested.") || !strings.Contains(trigger, `"type":"success"`) {
		t.Errorf("success toast missing: %s", trigger)
	}

	api.restartErr = status.Error(codes.Unavailable, "down")
	w = post(true)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("HX-Trigger"), `"type":"error"`) || !strings.Contains(w.Header().Get("HX-Trigger"), "Failed to restart") {
		t.Errorf("failed restart: status=%d trigger=%q", w.Code, w.Header().Get("HX-Trigger"))
	}

	w = post(false)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/deployments/7" {
		t.Errorf("no-JS header action should return to the page: status=%d location=%q", w.Code, w.Header().Get("Location"))
	}
}

func TestDeploymentJoinPassword(t *testing.T) {
	env := func(kv ...string) map[string]envlayers.Entry {
		m := map[string]envlayers.Entry{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = envlayers.Entry{Value: kv[i+1]}
		}
		return m
	}
	cases := []struct {
		name string
		env  map[string]envlayers.Entry
		want string
	}{
		{"server pass", env("SERVER_PASS", "midgard42", "WORLD", "Midgard"), "midgard42"},
		{"password suffix", env("JOIN_PASSWORD", "secret"), "secret"},
		{"admin and rcon skipped", env("ADMIN_PASSWORD", "a", "RCON_PASSWORD", "r"), ""},
		{"empty value skipped", env("SERVER_PASS", " ", "GAME_PASSWORD", "g"), "g"},
		{"none", env("WORLD", "Midgard"), ""},
	}
	for _, c := range cases {
		if got := deploymentJoinPassword(c.env); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// The header shows the join password from the deployment's effective env.
func TestDeploymentOverview_HeaderShowsJoinPassword(t *testing.T) {
	api := withLiveSession(newDeploymentPageFixtures())
	api.patches = append(api.patches, &manmanpb.ConfigurationPatch{PatchId: 13, StrategyId: 55, PatchLevel: "server_game_config", EntityId: 7, PatchContent: "SERVER_PASS=midgard42", PatchFormat: "properties"})
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	header := body[strings.Index(body, `id="deployment-header-7"`):strings.Index(body, `role="tablist"`)]
	if !strings.Contains(header, "data-password") || !strings.Contains(header, "midgard42") {
		t.Errorf("header should offer the join password:\n%s", header)
	}
}

// savedSettingsForm is the Settings draft as rendered for the fixtures:
// OVR_VAR and SHARED overridden, one UDP binding, at env version 4.
func savedSettingsForm() url.Values {
	return url.Values{
		"expected_version": {"4"},
		"env.0.key":        {"OVR_VAR"}, "env.0.value": {"mine"},
		"env.1.key": {"SHARED"}, "env.1.value": {"deployment"},
		"port.0.container": {"2456"}, "port.0.protocol": {"UDP"}, "port.0.host": {"32456"},
	}
}

func postSettings(t *testing.T, app *App, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/deployments/7/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	app.handleDeploymentRoutes(w, req)
	return w
}

// assertNoSettingsWrites fails if the request wrote env patches or ports.
func assertNoSettingsWrites(t *testing.T, api *fakeDeploymentPageAPIClient) {
	t.Helper()
	if n := len(api.createPatchReqs) + len(api.updatePatchReqs) + len(api.deletePatchIDs); n != 0 {
		t.Errorf("draft change wrote %d env patch(es); nothing should be written before Save", n)
	}
	if len(api.sgcUpdateReqs) != 0 {
		t.Errorf("draft change wrote port bindings; nothing should be written before Save")
	}
}

func withOp(form url.Values, op string) url.Values {
	form.Set("op", op)
	return form
}

// Override, Revert and add-override change the draft only: each re-renders
// the editor (200) dirty with the change, and writes nothing.
func TestDeploymentSettings_DraftOpsWriteNothing(t *testing.T) {
	cases := []struct {
		name  string
		form  url.Values
		check func(t *testing.T, body string)
	}{
		{"override", withOp(savedSettingsForm(), "env-override:BASE_ONLY"), func(t *testing.T, body string) {
			row := envRowHTML(t, body, "BASE_ONLY")
			if envRowSources(body)["BASE_ONLY"] != "deployment" || !strings.Contains(row, `value="from-game"`) || !strings.Contains(row, "Revert to game default") {
				t.Errorf("Override should start the draft override at the inherited value: %s", row)
			}
		}},
		{"revert", withOp(savedSettingsForm(), "env-revert:SHARED"), func(t *testing.T, body string) {
			if got := envRowSources(body)["SHARED"]; got != "config" {
				t.Errorf("after Revert SHARED source = %q, want config", got)
			}
			if !strings.Contains(envRowHTML(t, body, "SHARED"), ">config<") {
				t.Errorf("reverted SHARED should show the config value")
			}
		}},
		{"add override", func() url.Values {
			f := withOp(savedSettingsForm(), "env-add")
			f.Set("new_key", "NEW_VAR")
			f.Set("new_value", "hello")
			return f
		}(), func(t *testing.T, body string) {
			row := envRowHTML(t, body, "NEW_VAR")
			if envRowSources(body)["NEW_VAR"] != "deployment" || !strings.Contains(row, `value="hello"`) || !strings.Contains(row, "Set only on this deployment.") {
				t.Errorf("added override row = %s", row)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newDeploymentPageFixtures()
			w := postSettings(t, deploymentPageTestApp(api), tc.form)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
			}
			body := w.Body.String()
			if !strings.Contains(body, `data-editor-dirty="true"`) || !strings.Contains(body, "1 change") {
				t.Errorf("draft should re-render dirty with 1 change")
			}
			if !strings.Contains(body, `name="expected_version" value="4"`) {
				t.Errorf("draft must keep the version it was loaded from")
			}
			tc.check(t, body)
			assertNoSettingsWrites(t, api)
		})
	}
}

// A rejected new variable name stays in the form with its error.
func TestDeploymentSettings_AddOverrideInvalidKeepsDraft(t *testing.T) {
	api := newDeploymentPageFixtures()
	f := withOp(savedSettingsForm(), "env-add")
	f.Set("new_key", "bad key")
	f.Set("new_value", "v")
	w := postSettings(t, deploymentPageTestApp(api), f)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `value="bad key"`) || !strings.Contains(body, "must not contain") {
		t.Errorf("invalid key should re-render with the typed key and its error")
	}
	assertNoSettingsWrites(t, api)
}

// Save writes only what changed, per key, then re-renders clean at the new
// version with a toast.
func TestDeploymentSettings_SaveWritesPerKeyAndToasts(t *testing.T) {
	api := newDeploymentPageFixtures()
	f := savedSettingsForm()
	f.Del("env.1.key")
	f.Del("env.1.value")
	f.Set("env.2.key", "NEW_VAR")
	f.Set("env.2.value", "1")
	w := postSettings(t, deploymentPageTestApp(api), f)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if len(api.updatePatchReqs) != 2 {
		t.Fatalf("env writes = %d, want 2 (one per changed key)", len(api.updatePatchReqs))
	}
	if got := api.patches[1].PatchContent; got != "NEW_VAR=1\nOVR_VAR=mine" {
		t.Errorf("override patch = %q", got)
	}
	if len(api.sgcUpdateReqs) != 0 {
		t.Errorf("unchanged ports must not be written")
	}
	if trig := w.Header().Get("HX-Trigger"); !strings.Contains(trig, "showToast") || !strings.Contains(trig, "Saved overrides on host-01") {
		t.Errorf("save should toast, HX-Trigger = %q", trig)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-editor-dirty="false"`) || !strings.Contains(body, `name="expected_version" value="6"`) {
		t.Errorf("saved editor should re-render clean at the new version")
	}
	if got := envRowSources(body)["SHARED"]; got != "config" {
		t.Errorf("after save SHARED source = %q, want config", got)
	}
}

// Save shows pending: the editor carries the shared in-flight spinner.
func TestDeploymentSettings_PendingIndicator(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7/settings").Body.String()
	if !strings.Contains(body, `id="deployment-settings-pending" class="htmx-indicator`) || !strings.Contains(body, `hx-post="/deployments/7/settings"`) {
		t.Errorf("Settings editor should post to /deployments/7/settings with a pending indicator")
	}
}

// Changed ports are saved in one update with the typed bindings.
func TestDeploymentSettings_SavePorts(t *testing.T) {
	api := newDeploymentPageFixtures()
	f := savedSettingsForm()
	f.Set("port.0.host", "32500")
	f.Set("port.1.container", "27015")
	f.Set("port.1.protocol", "UDP")
	f.Set("port.1.host", "32501")
	f.Set("port.1.new", "1")
	w := postSettings(t, deploymentPageTestApp(api), f)
	if w.Code != http.StatusOK || len(api.sgcUpdateReqs) != 1 {
		t.Fatalf("status = %d, port updates = %d", w.Code, len(api.sgcUpdateReqs))
	}
	req := api.sgcUpdateReqs[0]
	if len(req.UpdatePaths) != 1 || req.UpdatePaths[0] != "port_bindings" || len(req.PortBindings) != 2 ||
		req.PortBindings[0].HostPort != 32500 || req.PortBindings[1].ContainerPort != 27015 || req.PortBindings[1].Protocol != "UDP" {
		t.Errorf("unexpected port update: %+v", req)
	}
	if n := len(api.updatePatchReqs) + len(api.createPatchReqs) + len(api.deletePatchIDs); n != 0 {
		t.Errorf("unchanged env must not be written, got %d writes", n)
	}
}

// An invalid port shows inline and keeps the draft: a 200 re-render, never
// an error status, and nothing is written.
func TestDeploymentSettings_InvalidPortKeepsDraft(t *testing.T) {
	for name, host := range map[string]string{"outside ranges": "2500", "not a number": "abc"} {
		t.Run(name, func(t *testing.T) {
			api := newDeploymentPageFixtures()
			f := savedSettingsForm()
			f.Set("port.0.host", host)
			f.Set("env.0.value", "edited")
			w := postSettings(t, deploymentPageTestApp(api), f)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 re-render", w.Code)
			}
			body := w.Body.String()
			for _, want := range []string{
				`name="port.0.host" value="` + host + `" class="input input-sm font-mono w-28 input-error"`,
				`data-port-error>`, `name="env.0.value" value="edited"`,
				`data-editor-validation-errors`, `data-editor-dirty="true"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("invalid port re-render missing %s", want)
				}
			}
			if name == "outside ranges" && !strings.Contains(body, "Outside host-01&#39;s allowed ranges") {
				t.Errorf("outside-range error should name the host")
			}
			if !regexp.MustCompile(`data-editor-save disabled`).MatchString(body) {
				t.Errorf("Save should be disabled while the draft has errors")
			}
			assertNoSettingsWrites(t, api)
		})
	}
}

// Draft port ops add, randomize within the allowed ranges and remove.
func TestDeploymentSettings_PortOps(t *testing.T) {
	api := newDeploymentPageFixtures()
	app := deploymentPageTestApp(api)
	body := postSettings(t, app, withOp(savedSettingsForm(), "port-add")).Body.String()
	if !strings.Contains(body, `name="port.1.new" value="1"`) {
		t.Errorf("Add binding should append an editable row")
	}
	body = postSettings(t, app, withOp(savedSettingsForm(), "port-random:0")).Body.String()
	m := regexp.MustCompile(`name="port.0.host" value="(\d+)"`).FindStringSubmatch(body)
	if m == nil || m[1] < "32000" || m[1] > "33000" || len(m[1]) != 5 {
		t.Errorf("Random should pick a host port in 32000-33000, got %v", m)
	}
	body = postSettings(t, app, withOp(savedSettingsForm(), "port-remove:0")).Body.String()
	if strings.Contains(body, `name="port.0.host"`) || !strings.Contains(body, "No port bindings.") {
		t.Errorf("Remove should drop the binding from the draft")
	}
	assertNoSettingsWrites(t, api)
}

// A save against a stale version opens the conflict and writes nothing;
// Overwrite with my draft then saves over the newer version.
func TestDeploymentSettings_StaleVersionConflicts(t *testing.T) {
	api := newDeploymentPageFixtures()
	api.envVersion = 5
	app := deploymentPageTestApp(api)
	f := savedSettingsForm()
	f.Set("env.0.value", "changed")
	w := postSettings(t, app, f)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "data-editor-conflict") || !strings.Contains(body, `name="env.0.value" value="changed"`) {
		t.Errorf("stale save should show the conflict with the draft kept")
	}
	assertNoSettingsWrites(t, api)

	f.Set("overwrite_version", "5")
	if w := postSettings(t, app, f); w.Code != http.StatusOK || len(api.updatePatchReqs) != 1 {
		t.Errorf("overwrite: status = %d, env writes = %d, want 1", w.Code, len(api.updatePatchReqs))
	}
}

// A failed save keeps the draft with Retry.
func TestDeploymentSettings_SaveFailureKeepsDraft(t *testing.T) {
	api := newDeploymentPageFixtures()
	api.sgcUpdateErr = status.Error(codes.Unavailable, "down")
	f := savedSettingsForm()
	f.Set("port.0.host", "32600")
	w := postSettings(t, deploymentPageTestApp(api), f)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "data-editor-save-failed") || !strings.Contains(body, `name="port.0.host" value="32600"`) {
		t.Errorf("failed save should keep the draft with Retry")
	}
}

// Discard reloads the saved settings.
func TestDeploymentSettings_DiscardReloadsSaved(t *testing.T) {
	api := newDeploymentPageFixtures()
	w := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7/settings")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-editor-dirty="false"`) || !strings.Contains(body, `name="env.0.key" value="OVR_VAR"`) || !strings.Contains(body, `name="port.0.host" value="32456"`) {
		t.Errorf("Discard should render the saved overrides and ports clean")
	}
	if strings.Contains(body, "<html") {
		t.Errorf("Discard returns the editor form alone")
	}
}

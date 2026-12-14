package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	"google.golang.org/grpc"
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
	return &manmanpb.GetServerResponse{Server: &manmanpb.Server{ServerId: in.ServerId, Name: "host-01"}}, nil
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
	return &manmanpb.ListSessionsResponse{Sessions: f.sessions}, nil
}

func (f *fakeDeploymentPageAPIClient) ListPendingRestarts(ctx context.Context, in *manmanpb.ListPendingRestartsRequest, opts ...grpc.CallOption) (*manmanpb.ListPendingRestartsResponse, error) {
	return &manmanpb.ListPendingRestartsResponse{}, nil
}

func (f *fakeDeploymentPageAPIClient) GetSessionActions(ctx context.Context, in *manmanpb.GetSessionActionsRequest, opts ...grpc.CallOption) (*manmanpb.GetSessionActionsResponse, error) {
	return &manmanpb.GetSessionActionsResponse{Actions: []*manmanpb.ActionDefinition{
		{ActionId: 9, Name: "save", Label: "Save world", Enabled: true},
	}}, nil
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
	p := &manmanpb.ConfigurationPatch{
		PatchId: int64(300 + len(f.createPatchReqs)), StrategyId: in.StrategyId, PatchLevel: in.PatchLevel,
		EntityId: in.EntityId, PatchContent: in.PatchContent, PatchFormat: in.PatchFormat, PatchOrder: in.PatchOrder,
	}
	f.patches = append(f.patches, p)
	return &manmanpb.CreateConfigurationPatchResponse{Patch: p}, nil
}

func (f *fakeDeploymentPageAPIClient) UpdateConfigurationPatch(ctx context.Context, in *manmanpb.UpdateConfigurationPatchRequest, opts ...grpc.CallOption) (*manmanpb.UpdateConfigurationPatchResponse, error) {
	f.updatePatchReqs = append(f.updatePatchReqs, in)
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
	w := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7")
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
	if row := envRowHTML(t, body, "BASE_ONLY"); !strings.Contains(row, "Override here") {
		t.Errorf("Game default row should offer Override here: %s", row)
	}
	if row := envRowHTML(t, body, "OVR_VAR"); !strings.Contains(row, "Revert") || strings.Contains(row, "Override here") {
		t.Errorf("Deployment override row should offer Revert only: %s", row)
	}
}

func TestDeploymentPage_LevelPathAndPorts(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	for _, needle := range []string{"Valheim", "vanilla", "host-01", "vanilla on host-01", `&#34;container_port&#34;:2456,&#34;host_port&#34;:32456,&#34;protocol&#34;:&#34;UDP&#34;`} {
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

	body := getDeploymentPage(t, app, "/deployments/7").Body.String()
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
	body := getDeploymentPage(t, app, "/deployments/7").Body.String()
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

	settings := getDeploymentPage(t, app, "/deployments/7").Body.String()
	if !strings.Contains(settings, `data-testid="deployment-settings-tab"`) || strings.Contains(settings, `data-testid="deployment-sessions-tab"`) {
		t.Errorf("default tab should be Settings only")
	}
	if !strings.Contains(settings, `href="/deployments/7?tab=sessions"`) {
		t.Errorf("Sessions tab link missing")
	}

	sessions := getDeploymentPage(t, app, "/deployments/7?tab=sessions").Body.String()
	if !strings.Contains(sessions, `data-testid="deployment-sessions-tab"`) || strings.Contains(sessions, `data-testid="deployment-settings-tab"`) {
		t.Fatalf("?tab=sessions should render the Sessions tab only")
	}
	i91, i90 := strings.Index(sessions, "Session 91"), strings.Index(sessions, "Session 90")
	if i91 < 0 || i90 < 0 || i91 > i90 {
		t.Errorf("sessions should list newest first (91 before 90)")
	}
	if !strings.Contains(sessions, `href="/sessions/91"`) {
		t.Errorf("session row should link to the Session page")
	}
}

func TestDeploymentPage_UnsupportedVolumeOpsDisabled(t *testing.T) {
	api := newDeploymentPageFixtures()
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	for _, label := range []string{"Location", "Size", "Browse files", "Restore from backup", "Wipe", "Copy from another deployment"} {
		re := regexp.MustCompile(`<button[^>]*disabled[^>]*>` + regexp.QuoteMeta(label) + `</button>`)
		if !re.MatchString(body) {
			t.Errorf("volume op %q should render as a disabled control", label)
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
	if !strings.Contains(body, `data-testid="deployment-live-actions"`) || !strings.Contains(body, "Save world") {
		t.Errorf("live session game commands missing")
	}
	if !strings.Contains(body, "/sessions/92/actions/execute") {
		t.Errorf("run action should target the live session")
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
	body := getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	if !strings.Contains(body, `data-deployment-status>Crashed</span>`) {
		t.Errorf("expected the latest session's status (Crashed) in the header, got: %s", body)
	}
	if strings.Contains(body, `data-deployment-status>active`) || strings.Contains(body, `data-deployment-status>Active`) {
		t.Errorf("header must not show the deployment record's active flag")
	}

	api.sessions = append(api.sessions, &manmanpb.Session{SessionId: 92, ServerGameConfigId: 7, Status: "running", StartedAt: 1700020000})
	body = getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	if !strings.Contains(body, `data-deployment-status>Running</span>`) {
		t.Errorf("expected Running in the header for a live session")
	}

	api.sessions = nil
	body = getDeploymentPage(t, deploymentPageTestApp(api), "/deployments/7").Body.String()
	if !strings.Contains(body, `data-deployment-status>Never started</span>`) {
		t.Errorf("expected Never started in the header with no sessions")
	}
}

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// fakeConfigPageAPIClient extends the games fake with every read the Config
// page makes plus the settings save and deploy writes.
type fakeConfigPageAPIClient struct {
	*fakeGamesAPIClient
	patches      []*manmanpb.ConfigurationPatch
	volumeScope  *manmanpb.GameConfigVolumeScope
	patchScopes  map[int64]*manmanpb.ConfigurationPatchScope
	actionScope  *manmanpb.ActionScope
	libraries    []*manmanpb.WorkshopLibrary
	attachments  []*manmanpb.GameConfigWorkshopLibrary
	updates      []*manmanpb.UpdateGameConfigRequest
	updateErr    error
	deployErr    error
	deployedSGCs []*manmanpb.DeployGameConfigRequest
}

func (f *fakeConfigPageAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	f.calls["GetGameConfig"]++
	for _, c := range f.configs {
		if c.GetConfigId() == in.GetConfigId() {
			return &manmanpb.GetGameConfigResponse{Config: c}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "config not found")
}

func (f *fakeConfigPageAPIClient) UpdateGameConfig(ctx context.Context, in *manmanpb.UpdateGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.UpdateGameConfigResponse, error) {
	f.calls["UpdateGameConfig"]++
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	f.updates = append(f.updates, in)
	for _, c := range f.configs {
		if c.GetConfigId() == in.GetConfigId() {
			c.Name, c.Image, c.ArgsTemplate, c.EnvTemplate = in.Name, in.Image, in.ArgsTemplate, in.EnvTemplate
			c.Entrypoint, c.Command = in.Entrypoint, in.Command
			return &manmanpb.UpdateGameConfigResponse{Config: c}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "config not found")
}

func (f *fakeConfigPageAPIClient) DeployGameConfig(ctx context.Context, in *manmanpb.DeployGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.DeployGameConfigResponse, error) {
	f.calls["DeployGameConfig"]++
	if f.deployErr != nil {
		return nil, f.deployErr
	}
	f.deployedSGCs = append(f.deployedSGCs, in)
	sgc := &manmanpb.ServerGameConfig{ServerGameConfigId: 50, ServerId: in.ServerId, GameConfigId: in.GameConfigId, Status: "active"}
	f.deployments = append(f.deployments, sgc)
	return &manmanpb.DeployGameConfigResponse{Config: sgc}, nil
}

func (f *fakeConfigPageAPIClient) ListConfigurationPatches(ctx context.Context, in *manmanpb.ListConfigurationPatchesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationPatchesResponse, error) {
	f.calls["ListConfigurationPatches"]++
	var out []*manmanpb.ConfigurationPatch
	for _, p := range f.patches {
		if p.GetStrategyId() == in.GetStrategyId() && p.GetPatchLevel() == in.GetPatchLevel() && p.GetEntityId() == in.GetEntityId() {
			out = append(out, p)
		}
	}
	return &manmanpb.ListConfigurationPatchesResponse{Patches: out}, nil
}

func (f *fakeConfigPageAPIClient) GetGameConfigVolumeScope(ctx context.Context, in *manmanpb.GetGameConfigVolumeScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigVolumeScopeResponse, error) {
	return &manmanpb.GetGameConfigVolumeScopeResponse{Scope: f.volumeScope}, nil
}

func (f *fakeConfigPageAPIClient) GetConfigurationPatchScope(ctx context.Context, in *manmanpb.GetConfigurationPatchScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetConfigurationPatchScopeResponse, error) {
	return &manmanpb.GetConfigurationPatchScopeResponse{Scope: f.patchScopes[in.GetStrategyId()]}, nil
}

func (f *fakeConfigPageAPIClient) GetActionScope(ctx context.Context, in *manmanpb.GetActionScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetActionScopeResponse, error) {
	return &manmanpb.GetActionScopeResponse{Scope: f.actionScope}, nil
}

func (f *fakeConfigPageAPIClient) ListGameConfigLibraries(ctx context.Context, in *manmanpb.ListGameConfigLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigLibrariesResponse, error) {
	return &manmanpb.ListGameConfigLibrariesResponse{Libraries: f.libraries}, nil
}

func (f *fakeConfigPageAPIClient) GetGameConfigLibraryAttachments(ctx context.Context, in *manmanpb.GetGameConfigLibraryAttachmentsRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigLibraryAttachmentsResponse, error) {
	return &manmanpb.GetGameConfigLibraryAttachmentsResponse{Attachments: f.attachments}, nil
}

func (f *fakeConfigPageAPIClient) GetLibraryAddons(ctx context.Context, in *manmanpb.GetLibraryAddonsRequest, opts ...grpc.CallOption) (*manmanpb.GetLibraryAddonsResponse, error) {
	return &manmanpb.GetLibraryAddonsResponse{Addons: []*manmanpb.WorkshopAddon{{AddonId: 1}, {AddonId: 2}}}, nil
}

// configPageFake builds game 1 / config 1 with deployments 1 (alpha, ports,
// env override, running) and 2 (beta, as-is), plus a config of another game.
func configPageFake() *fakeConfigPageAPIClient {
	g := newFakeGamesAPIClient()
	g.games = []*manmanpb.Game{{GameId: 1, Name: "Valheim"}, {GameId: 2, Name: "Other"}}
	g.configs = []*manmanpb.GameConfig{
		{ConfigId: 1, GameId: 1, Name: "Survival", Image: "valheim:latest", ArgsTemplate: "-public 1",
			EnvTemplate: map[string]string{"WORLD": "Dedicated", "TZ": "Europe/Oslo"}},
		{ConfigId: 9, GameId: 2, Name: "OtherCfg"},
	}
	g.servers = []*manmanpb.Server{{ServerId: 1, Name: "alpha"}, {ServerId: 2, Name: "beta"}}
	g.deployments = []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 1, ServerId: 1, GameConfigId: 1, Status: "active",
			PortBindings: []*manmanpb.PortBinding{{HostPort: 3456, ContainerPort: 2456, Protocol: "udp"}}},
		{ServerGameConfigId: 2, ServerId: 2, GameConfigId: 1, Status: "active"},
		{ServerGameConfigId: 3, ServerId: 1, GameConfigId: 9, Status: "active"},
	}
	g.sessions = []*manmanpb.Session{{SessionId: 10, ServerGameConfigId: 1, Status: "running", StartedAt: 100}}
	g.strategies = []*manmanpb.ConfigurationStrategy{
		{StrategyId: 7, GameId: 1, StrategyType: manman.StrategyTypeEnvVars, BaseTemplate: "TZ=UTC\nSERVER_PUBLIC=1\n"},
		{StrategyId: 8, GameId: 1, StrategyType: "file_json", Name: "Server settings", TargetPath: "/data/settings.json"},
	}
	return &fakeConfigPageAPIClient{
		fakeGamesAPIClient: g,
		patches: []*manmanpb.ConfigurationPatch{
			{StrategyId: 7, PatchLevel: manman.PatchLevelServerGameConfig, EntityId: 1, PatchContent: "WORLD=AlphaWorld\n"},
		},
		volumeScope: &manmanpb.GameConfigVolumeScope{GameConfigId: 1, Version: 4, Volumes: []*manmanpb.ScopedGameConfigVolume{
			{VolumeId: 5, Name: "data", VolumeType: "bind", ContainerPath: "/data"},
			{VolumeId: 6, Name: "world", VolumeType: "bind", ContainerPath: "/data/world",
				Backup: &manmanpb.ScopedBackupSchedule{CadenceMinutes: 60, Enabled: true, PreBackupActionIds: []int64{40}}},
		}},
		patchScopes: map[int64]*manmanpb.ConfigurationPatchScope{8: {Patches: []*manmanpb.ScopedConfigurationPatch{
			{PatchContent: `{"maxPlayers": 16}`, VolumeId: 5},
		}}},
		actionScope: &manmanpb.ActionScope{
			Inherited: []*manmanpb.InheritedActionOverlay{
				{GameActionId: 40, GameAction: &manmanpb.ActionDefinition{ActionId: 40, Label: "Save world", CommandTemplate: "save"}, DisplayOrder: 1},
				{GameActionId: 41, GameAction: &manmanpb.ActionDefinition{ActionId: 41, Label: "Dev mode"}, Hidden: true, DisplayOrder: 3},
			},
			OwnActions: []*manmanpb.ActionDefinition{{ActionId: 42, Label: "Reset raids", CommandTemplate: "resetevents", RequiresConfirmation: true, DisplayOrder: 2}},
		},
		libraries:   []*manmanpb.WorkshopLibrary{{LibraryId: 3, Name: "QoL Plugins"}},
		attachments: []*manmanpb.GameConfigWorkshopLibrary{{LibraryId: 3, VolumeId: 5}},
	}
}

func configPageApp(t *testing.T, api *fakeConfigPageAPIClient) (*App, func(http.ResponseWriter, *http.Request)) {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api, workshop: api}}
	auth := devAuth(t)
	app.auth = auth
	return app, auth.RequireAuthFunc(app.handleGameDetail)
}

func renderConfigPageHTTP(t *testing.T, api *fakeConfigPageAPIClient, target string) (int, string) {
	t.Helper()
	_, h := configPageApp(t, api)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	h(w, req)
	return w.Code, w.Body.String()
}

// postConfig posts form to target as an htmx request.
func postConfig(t *testing.T, api *fakeConfigPageAPIClient, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	_, h := configPageApp(t, api)
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

// savedConfigForm is config 1's settings form as loaded.
func savedConfigForm(api *fakeConfigPageAPIClient) url.Values {
	cfg := api.configs[0]
	return url.Values{
		"expected_version":   {"0"},
		"config_fingerprint": {configFingerprint(cfg)},
		"name":               {cfg.Name},
		"image":              {cfg.Image},
		"args_template":      {cfg.ArgsTemplate},
		"entrypoint":         {""},
		"command":            {""},
		"env.0.key":          {"TZ"},
		"env.0.value":        {"Europe/Oslo"},
		"env.1.key":          {"WORLD"},
		"env.1.value":        {"Dedicated"},
	}
}

func TestHandleConfigPage_Render(t *testing.T) {
	code, body := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/1")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	for _, want := range []string{
		`aria-label="Level path"`,
		`aria-label="Config sections"`,
		`data-editor-scope="config:1:settings"`,
		`hx-post="/games/1/configs/1/settings"`,
		`href="` + components.ConfigActionsEditorURL(1, 1) + `"`,
		`id="config-volumes-link" href="` + components.ConfigVolumesEditorURL(1, 1) + `"`,
		`data-deployment="1"`,
		`data-deployment="2"`,
		`data-file-strategy="8"`,
		`href="` + components.ConfigPatchesEditorURL(1, 1, 8) + `"`,
		"2 deployments, 1 running",
		"I understand alpha is running and stops now",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Config page", want)
		}
	}
	if strings.Contains(body, `data-deployment="3"`) || strings.Contains(body, "OtherCfg") {
		t.Errorf("Config page must not list another config's deployments")
	}
}

func TestHandleConfigPage_Summaries(t *testing.T) {
	_, body := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/1")
	for _, want := range []string{
		`data-config-port="2456/UDP"`, `href="/deployments/1?tab=settings"`, // ports
		`{&#34;maxPlayers&#34;: 16}`,                             // file patch
		"Target of 1 config file patch.", "Install target for", // data volume
		"Inside data", "Backed up every 60m", "1 pre-backup action", // world volume
		"QoL Plugins", "2 addons", // mods
		`data-config-action="Save world"`, "Pre-backup 1", `data-config-action="Reset raids"`, "Confirms", "hidden on this config",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in summaries", want)
		}
	}
	save := strings.Index(body, `data-config-action="Save world"`)
	reset := strings.Index(body, `data-config-action="Reset raids"`)
	dev := strings.Index(body, `data-config-action="Dev mode"`)
	if !(save < reset && reset < dev) {
		t.Errorf("actions must follow display order: save=%d reset=%d dev=%d", save, reset, dev)
	}
}

func TestHandleConfigPage_EnvSourcesAndOverrides(t *testing.T) {
	_, body := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/1")
	row := func(key string) string {
		start := strings.Index(body, `data-env-key="`+key+`"`)
		if start < 0 {
			t.Fatalf("env row %s missing", key)
		}
		return body[start : start+strings.Index(body[start:], "</tr>")]
	}
	if r := row("SERVER_PUBLIC"); !strings.Contains(r, "Game default") || strings.Contains(r, "<input") {
		t.Errorf("expected read-only Game default SERVER_PUBLIC, got: %s", r)
	}
	if r := row("TZ"); !strings.Contains(r, `value="Europe/Oslo"`) || !strings.Contains(r, `data-source="config"`) {
		t.Errorf("expected config TZ (config wins over game default), got: %s", r)
	}
	if r := row("WORLD"); !strings.Contains(r, `href="/deployments/1?tab=settings"`) || !strings.Contains(r, "AlphaWorld") || strings.Contains(r, "/deployments/2") {
		t.Errorf("expected only alpha overriding WORLD, got: %s", r)
	}
}

func TestHandleConfigPage_NotFound(t *testing.T) {
	code, _ := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/404")
	if code != http.StatusNotFound {
		t.Errorf("expected 404 for missing config, got %d", code)
	}
}

func TestHandleConfigSettings_GetReturnsFormOnly(t *testing.T) {
	code, body := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/1/settings")
	if code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(body), "<form") || strings.Contains(body, "<html") {
		t.Fatalf("GET /settings must return the form fragment, got %d: %.200s", code, body)
	}
	if !strings.Contains(body, `data-editor-dirty="false"`) {
		t.Errorf("Discard must load a clean form")
	}
}

func TestHandleConfigSettings_EnvOpsKeepDraft(t *testing.T) {
	api := configPageFake()
	form := savedConfigForm(api)
	form.Set("image", "valheim:beta")
	form.Set("op", pages.ConfigOpEnvAdd)
	w := postConfig(t, api, "/games/1/configs/1/settings", form)
	body := w.Body.String()
	if w.Code != http.StatusOK || api.calls["UpdateGameConfig"] != 0 {
		t.Fatalf("op must re-render without saving, got %d, %d updates", w.Code, api.calls["UpdateGameConfig"])
	}
	for _, want := range []string{`value="valheim:beta"`, `name="env.2.new" value="1"`, `name="env.2.key"`, `data-editor-dirty="true"`, "2 changes"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q after env-add", want)
		}
	}

	form = savedConfigForm(api)
	form.Set("op", pages.ConfigOpEnvRemove+":0")
	body = postConfig(t, api, "/games/1/configs/1/settings", form).Body.String()
	if strings.Contains(body, `value="Europe/Oslo"`) || !strings.Contains(body, `data-env-key="TZ" data-source="game"`) {
		t.Errorf("removing TZ must fall back to the game default row")
	}

	form = savedConfigForm(api)
	form.Set("op", pages.ConfigOpEnvSet+":SERVER_PUBLIC")
	body = postConfig(t, api, "/games/1/configs/1/settings", form).Body.String()
	if !strings.Contains(body, `name="env.2.key" value="SERVER_PUBLIC"`) || !strings.Contains(body, `name="env.2.value" value="1"`) {
		t.Errorf("Set for config must copy the game default into the draft")
	}
}

func TestHandleConfigSettings_SaveWritesOneUpdate(t *testing.T) {
	api := configPageFake()
	form := savedConfigForm(api)
	form.Set("args_template", "")
	form.Set("command", "/start.sh\n--fast\n")
	form.Set("env.1.value", "Midgard")
	w := postConfig(t, api, "/games/1/configs/1/settings", form)
	if w.Code != http.StatusOK || len(api.updates) != 1 {
		t.Fatalf("save: status %d, %d updates; body: %s", w.Code, len(api.updates), w.Body.String())
	}
	req := api.updates[0]
	if strings.Join(req.UpdatePaths, ",") != "name,image,args_template,env_template,entrypoint,command" {
		t.Errorf("update paths = %v", req.UpdatePaths)
	}
	if req.ArgsTemplate != "" || req.EnvTemplate["WORLD"] != "Midgard" || req.EnvTemplate["TZ"] != "Europe/Oslo" || len(req.EnvTemplate) != 2 {
		t.Errorf("unexpected update: %+v", req)
	}
	if strings.Join(req.Command, "|") != "/start.sh|--fast" || len(req.Entrypoint) != 0 {
		t.Errorf("command/entrypoint = %v / %v", req.Command, req.Entrypoint)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-editor-dirty="false"`) || !strings.Contains(body, `id="config-header"`) || !strings.Contains(body, `hx-swap-oob="true"`) {
		t.Errorf("saved form must be clean with the header out of band")
	}
	if !strings.Contains(w.Header().Get("HX-Trigger"), "Saved Survival") {
		t.Errorf("expected a success toast, got %q", w.Header().Get("HX-Trigger"))
	}
}

func TestHandleConfigSettings_InvalidDraftKept(t *testing.T) {
	api := configPageFake()
	form := savedConfigForm(api)
	form.Set("name", "")
	form.Set("env.2.key", "1BAD")
	form.Set("env.2.value", "x")
	form.Set("env.2.new", "1")
	w := postConfig(t, api, "/games/1/configs/1/settings", form)
	body := w.Body.String()
	if w.Code != http.StatusOK || api.calls["UpdateGameConfig"] != 0 {
		t.Fatalf("invalid draft: status %d, %d updates", w.Code, api.calls["UpdateGameConfig"])
	}
	for _, want := range []string{"Name is required.", "Use letters, digits and underscores", `value="1BAD"`, "Fix 2 errors to save", `data-editor-save disabled`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in invalid form", want)
		}
	}
}

func TestHandleConfigSettings_StaleDraftConflicts(t *testing.T) {
	api := configPageFake()
	form := savedConfigForm(api)
	form.Set("image", "valheim:beta")
	api.configs[0].Image = "valheim:other" // saved by someone else meanwhile
	body := postConfig(t, api, "/games/1/configs/1/settings", form).Body.String()
	if api.calls["UpdateGameConfig"] != 0 {
		t.Fatalf("a stale draft must write nothing")
	}
	for _, want := range []string{"data-editor-conflict", "Image: valheim:other", `value="valheim:beta"`, "Overwrite with my draft"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in conflict form", want)
		}
	}

	form.Set(components.OverwriteVersionField, "0")
	postConfig(t, api, "/games/1/configs/1/settings", form)
	if len(api.updates) != 1 || api.updates[0].Image != "valheim:beta" {
		t.Errorf("overwrite must save the draft, got %+v", api.updates)
	}
}

func TestHandleConfigSettings_FailedSaveKeepsDraft(t *testing.T) {
	api := configPageFake()
	api.updateErr = status.Error(codes.Unavailable, "down")
	form := savedConfigForm(api)
	form.Set("image", "valheim:beta")
	body := postConfig(t, api, "/games/1/configs/1/settings", form).Body.String()
	for _, want := range []string{"data-editor-save-failed", "data-editor-retry", `value="valheim:beta"`, `data-editor-dirty="true"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q after a failed save", want)
		}
	}
}

func TestHandleConfigSettings_NonAdminRejected(t *testing.T) {
	api := configPageFake()
	app := &App{grpc: &ControlClient{api: api, workshop: api}}
	req := httptest.NewRequest(http.MethodPost, "/games/1/configs/1/settings", strings.NewReader(savedConfigForm(api).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	app.handleGameDetail(w, req)
	if w.Code != http.StatusForbidden || api.calls["UpdateGameConfig"] != 0 {
		t.Errorf("non-admin save: status %d, %d updates", w.Code, api.calls["UpdateGameConfig"])
	}
}

func TestHandleConfigDeploy_FromConfigPageSwapsCardWithToast(t *testing.T) {
	api := configPageFake()
	w := postConfig(t, api, "/games/1/configs/1/deploy", url.Values{"server_id": {"2"}, "from": {"config-page"}})
	body := w.Body.String()
	if w.Code != http.StatusOK || len(api.deployedSGCs) != 1 {
		t.Fatalf("deploy: status %d, %d deploys", w.Code, len(api.deployedSGCs))
	}
	if !strings.HasPrefix(strings.TrimSpace(body), `<div id="config-deployments"`) || !strings.Contains(body, `data-deployment="50"`) {
		t.Errorf("expected the deployments card with the new deployment, got: %.300s", body)
	}
	if !strings.Contains(body, `id="config-deployments-badge"`) || !strings.Contains(body, "3 deployments, 1 running") {
		t.Errorf("expected the header badge out of band")
	}
	if w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Header().Get("HX-Trigger"), "Deployed to beta") {
		t.Errorf("deploy must stay in place with a toast, headers: %v", w.Header())
	}

	api.deployErr = status.Error(codes.FailedPrecondition, "beta has no free port")
	w = postConfig(t, api, "/games/1/configs/1/deploy", url.Values{"server_id": {"2"}, "from": {"config-page"}})
	if w.Code < 400 || !strings.Contains(w.Header().Get("HX-Trigger"), "beta has no free port") {
		t.Errorf("deploy failure must toast the reason, got %d %v", w.Code, w.Header())
	}

	w = postConfig(t, api, "/games/1/configs/1/deploy", url.Values{"from": {"config-page"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Header().Get("HX-Trigger"), "Pick a server") {
		t.Errorf("missing server: %d %v", w.Code, w.Header())
	}
}

func TestHandleConfigCreate_RequiresNameAndImage(t *testing.T) {
	api := configPageFake()
	w := postConfig(t, api, "/games/1/configs/create", url.Values{"name": {" "}, "image": {"x"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Header().Get("HX-Trigger"), "Name and image are required") {
		t.Errorf("create without a name: %d %v", w.Code, w.Header())
	}
}

func TestValidateConfigDraft(t *testing.T) {
	d := configSettingsDraft{name: "a", image: "b", env: []configEnvDraft{
		{key: "OK", value: "1"}, {key: "OK", value: "2"}, {isNew: true}, {isNew: true, value: "orphan"}, {key: "has space"},
	}}
	errs := validateConfigDraft(d)
	if errs.env[1] == "" || errs.env[2] != "" || errs.env[3] == "" || errs.env[4] == "" || errs.env[0] != "" {
		t.Errorf("env errors = %v", errs.env)
	}
	if len(errs.list) != 3 {
		t.Errorf("want 3 listed errors, got %v", errs.list)
	}
}

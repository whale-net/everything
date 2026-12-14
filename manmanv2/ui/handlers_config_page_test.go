package main

import (
	"context"
	"net/http"
	"net/http/httptest"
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

// fakeConfigPageAPIClient extends the games fake with the Config page's
// GetGameConfig and deployment-level patch reads.
type fakeConfigPageAPIClient struct {
	*fakeGamesAPIClient
	patches []*manmanpb.ConfigurationPatch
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

// configPageFake builds game 1 / config 1 with deployments 1 (alpha, ports,
// env override) and 2 (beta, as-is), plus a config of another game.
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
	g.strategies = []*manmanpb.ConfigurationStrategy{
		{StrategyId: 7, GameId: 1, StrategyType: manman.StrategyTypeEnvVars, BaseTemplate: "TZ=UTC\nSERVER_PUBLIC=1\n"},
		{StrategyId: 8, GameId: 1, StrategyType: "file_json", Name: "Server settings", TargetPath: "/data/settings.json"},
	}
	return &fakeConfigPageAPIClient{
		fakeGamesAPIClient: g,
		patches: []*manmanpb.ConfigurationPatch{
			{StrategyId: 7, PatchLevel: manman.PatchLevelServerGameConfig, EntityId: 1, PatchContent: "WORLD=AlphaWorld\n"},
		},
	}
}

func renderConfigPageHTTP(t *testing.T, api *fakeConfigPageAPIClient, target string) (int, string) {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api, workshop: api}}
	auth := devAuth(t)
	app.auth = auth
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	auth.RequireAuthFunc(app.handleGameDetail)(w, req)
	return w.Code, w.Body.String()
}

func TestHandleConfigPage_Render(t *testing.T) {
	code, body := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/1")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", code, body)
	}
	for _, want := range []string{
		`aria-label="Level path"`,
		`href="/games/1"`,
		`href="` + components.ConfigActionsEditorURL(1, 1) + `"`,
		`id="config-volumes-link" href="` + components.ConfigVolumesEditorURL(1, 1) + `"`,
		`data-deployment="1"`,
		`data-deployment="2"`,
		`data-file-strategy="8"`,
		`href="` + components.ConfigPatchesEditorURL(1, 1, 8) + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Config page, got body: %s", want, body)
		}
	}
	if strings.Contains(body, `data-deployment="3"`) || strings.Contains(body, "OtherCfg") {
		t.Errorf("Config page must not list another config's deployments, got body: %s", body)
	}
}

func TestBuildConfigEnvSettings_SourcesAndOverrides(t *testing.T) {
	cfg := &manmanpb.GameConfig{EnvTemplate: map[string]string{"WORLD": "Dedicated", "TZ": "Europe/Oslo"}}
	deps := []configPageDeployment{
		{SGC: &manmanpb.ServerGameConfig{ServerGameConfigId: 1}, ServerName: "alpha", EnvPatch: map[string]string{"WORLD": "AlphaWorld"}},
		{SGC: &manmanpb.ServerGameConfig{ServerGameConfigId: 2}, ServerName: "beta"},
	}
	got := buildConfigEnvSettings(cfg, map[string]string{"TZ": "UTC", "SERVER_PUBLIC": "1"}, deps)

	byKey := map[string]pages.ConfigSetting{}
	for _, s := range got {
		byKey[s.Key] = s
	}
	if len(byKey) != 3 {
		t.Fatalf("expected SERVER_PUBLIC, TZ, WORLD, got %+v", got)
	}
	if s := byKey["SERVER_PUBLIC"]; s.Source != components.SourceGameDefault || s.Value != "1" {
		t.Errorf("SERVER_PUBLIC = %+v, want Game default 1", s)
	}
	if s := byKey["TZ"]; s.Source != components.SourceConfig || s.Value != "Europe/Oslo" {
		t.Errorf("TZ = %+v, want Config Europe/Oslo (config wins over game default)", s)
	}
	w := byKey["WORLD"]
	if w.Source != components.SourceConfig || len(w.Overrides) != 1 || w.Overrides[0].SGCID != 1 || w.Overrides[0].Value != "AlphaWorld" {
		t.Errorf("WORLD = %+v, want Config with one alpha override", w)
	}
	if len(byKey["TZ"].Overrides) != 0 {
		t.Errorf("TZ has no deployment overrides, got %+v", byKey["TZ"].Overrides)
	}
}

func TestHandleConfigPage_EnvBadgesAndOverrides(t *testing.T) {
	_, body := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/1")

	row := func(key string) string {
		start := strings.Index(body, `data-env-key="`+key+`"`)
		if start < 0 {
			t.Fatalf("env row %s missing, body: %s", key, body)
		}
		return body[start : start+strings.Index(body[start:], "</tr>")]
	}
	if r := row("SERVER_PUBLIC"); !strings.Contains(r, "Game default") {
		t.Errorf("expected Game default badge on SERVER_PUBLIC, got: %s", r)
	}
	if r := row("TZ"); !strings.Contains(r, ">Config</span>") || !strings.Contains(r, "Europe/Oslo") {
		t.Errorf("expected Config badge and config value on TZ, got: %s", r)
	}
	if r := row("WORLD"); !strings.Contains(r, `href="/deployments/1"`) || !strings.Contains(r, "AlphaWorld") || strings.Contains(r, `href="/deployments/2"`) {
		t.Errorf("expected only alpha overriding WORLD, got: %s", r)
	}

	start := strings.Index(body, `data-setting="Ports"`)
	ports := body[start : start+strings.Index(body[start:], "</tr>")]
	if !strings.Contains(ports, "2456/UDP") || !strings.Contains(ports, `href="/deployments/1"`) || !strings.Contains(ports, "3456-&gt;2456/UDP") {
		t.Errorf("expected container port and alpha's binding on Ports, got: %s", ports)
	}
}

func TestHandleConfigPage_NotFound(t *testing.T) {
	code, _ := renderConfigPageHTTP(t, configPageFake(), "/games/1/configs/404")
	if code != http.StatusNotFound {
		t.Errorf("expected 404 for missing config, got %d", code)
	}
}

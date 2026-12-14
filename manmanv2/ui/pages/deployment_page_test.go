package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

func renderDeploymentPage(t *testing.T, data DeploymentPageData) string {
	t.Helper()
	var sb strings.Builder
	if err := DeploymentPage(data).Render(context.Background(), &sb); err != nil {
		t.Fatalf("DeploymentPage render failed: %v", err)
	}
	return sb.String()
}

func deploymentPageFixture(tab DeploymentTab) DeploymentPageData {
	path := []components.LevelPathItem{
		{Level: components.LevelGame, Name: "Valheim", URL: components.GamePageURL(1)},
		{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 3)},
		{Level: components.LevelDeployment, Name: "host-01"},
	}
	return DeploymentPageData{
		Path:  path,
		SGCID: 7, GameID: 1, ConfigID: 3, ConfigName: "vanilla", ServerName: "host-01",
		DisplayName: "vanilla on host-01", Tab: tab,
		Header:        components.DeploymentHeaderData{SGCID: 7, Path: path, Name: "vanilla on host-01"},
		OverrideCount: 1,
		Env: []DeploymentEnvSetting{
			{Key: "BASE_ONLY", Value: "g", Source: components.SourceGameDefault},
			{Key: "CFG_VAR", Value: "c", Source: components.SourceConfig, ConfigURL: "/games/1/configs/3#env-CFG_VAR"},
			{Key: "OVR_VAR", Value: "d", Source: components.SourceDeploymentOverride},
		},
		Ports:    []DeploymentPortSetting{{ContainerPort: 2456, HostPort: 32456, Protocol: "UDP", Source: components.SourceDeploymentOverride}},
		Volumes:  []DeploymentVolume{{Name: "world", VolumeType: "bind", ContainerPath: "/data", HostSubpath: "world"}},
		Sessions: []DeploymentSessionRow{{SessionID: 91, Status: "crashed"}},
	}
}

func envRow(t *testing.T, body, key string) string {
	t.Helper()
	start := strings.Index(body, `data-env-key="`+key+`"`)
	if start < 0 {
		t.Fatalf("no row for %s", key)
	}
	return body[start : start+strings.Index(body[start:], "</tr>")]
}

func TestDeploymentPage_EnvRowsBadgeEachLayer(t *testing.T) {
	body := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSettings))
	cases := map[string]string{"BASE_ONLY": "Game default", "CFG_VAR": "Config", "OVR_VAR": "Deployment override"}
	for key, label := range cases {
		if row := envRow(t, body, key); !strings.Contains(row, ">"+label+"<") {
			t.Errorf("%s row missing %q badge: %s", key, label, row)
		}
	}
	if row := envRow(t, body, "CFG_VAR"); !strings.Contains(row, `href="/games/1/configs/3#env-CFG_VAR"`) {
		t.Errorf("Config row should link to the config field: %s", row)
	}
	if row := envRow(t, body, "OVR_VAR"); !strings.Contains(row, `action="/deployments/7/env/revert"`) {
		t.Errorf("override row should post Revert: %s", row)
	}
	if row := envRow(t, body, "BASE_ONLY"); !strings.Contains(row, `action="/deployments/7/env/override"`) || !strings.Contains(row, "Override here") {
		t.Errorf("game default row should post Override here: %s", row)
	}
	if !strings.Contains(body, "1 overrides") {
		t.Errorf("override count badge missing")
	}
}

func TestDeploymentPage_TabSelection(t *testing.T) {
	settings := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSettings))
	if !strings.Contains(settings, `data-testid="deployment-settings-tab"`) || strings.Contains(settings, `data-testid="deployment-sessions-tab"`) {
		t.Errorf("settings tab selection wrong")
	}
	if !strings.Contains(settings, `class="tab tab-active" aria-selected="true" href="/deployments/7?tab=settings"`) {
		t.Errorf("Settings tab should be active")
	}
	sessions := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSessions))
	if !strings.Contains(sessions, `data-testid="deployment-sessions-tab"`) || strings.Contains(sessions, `data-testid="deployment-settings-tab"`) {
		t.Errorf("sessions tab selection wrong")
	}
	if !strings.Contains(sessions, `href="/sessions/91"`) {
		t.Errorf("session link missing")
	}
}

func TestDeploymentPage_UnsupportedVolumeOpsAreDisabledPlaceholders(t *testing.T) {
	body := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSettings))
	start := strings.Index(body, `data-testid="deployment-volume"`)
	if start < 0 {
		t.Fatalf("volume card missing")
	}
	card := body[start:]
	for _, label := range []string{"Location", "Size", "Browse files", "Restore from backup", "Wipe", "Copy from another deployment"} {
		if !strings.Contains(card, `disabled aria-disabled="true">`+label+`</button>`) {
			t.Errorf("%q should be a disabled placeholder", label)
		}
	}
	if got := strings.Count(card, `data-unsupported="true"`); got != 6 {
		t.Errorf("unsupported placeholders = %d, want 6", got)
	}
}

func TestDeploymentPage_LevelPath(t *testing.T) {
	body := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSettings))
	for _, href := range []string{`href="/games/1"`, `href="/games/1/configs/3"`} {
		if !strings.Contains(body, href) {
			t.Errorf("level path missing %s", href)
		}
	}
}

// The Settings tab edits port bindings: seeded with the saved set, saved as
// one port_bindings_json write, with a random free-port suggestion.
func TestDeploymentPage_PortsEditor(t *testing.T) {
	body := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSettings))
	start := strings.Index(body, `data-testid="deployment-ports-editor"`)
	if start < 0 {
		t.Fatalf("no ports editor on the Settings tab")
	}
	editor := body[start : start+strings.Index(body[start:], "</form>")]
	for _, want := range []string{
		`action="/sgc/7/update-ports"`,
		`name="port_bindings_json"`,
		`data-random-url="/sgc/7/random-port"`,
		`&#34;container_port&#34;:2456,&#34;host_port&#34;:32456,&#34;protocol&#34;:&#34;UDP&#34;`,
		">Add binding<", ">Random<", ">Remove<", ">Save port bindings<",
	} {
		if !strings.Contains(editor, want) {
			t.Errorf("ports editor missing %s:\n%s", want, editor)
		}
	}
	if strings.Contains(editor, "disabled") {
		t.Errorf("ports editor controls must be enabled:\n%s", editor)
	}
}

// Overview is the bare page URL and the default tab; Settings carries the
// override count.
func TestDeploymentPage_OverviewTabDefault(t *testing.T) {
	if got := DeploymentTabURL(7, DeploymentTabOverview); got != "/deployments/7" {
		t.Errorf("Overview URL = %q, want /deployments/7", got)
	}
	data := deploymentPageFixture("")
	data.Overview = DeploymentOverview{LiveSessionID: 92}
	body := renderDeploymentPage(t, data)
	if !strings.Contains(body, `data-testid="deployment-overview-tab"`) {
		t.Fatalf("an unset tab should render Overview")
	}
	if !strings.Contains(body, `class="tab tab-active" aria-selected="true" href="/deployments/7"`) {
		t.Errorf("Overview tab should be active")
	}
	if !strings.Contains(body, ">1 override</span>") {
		t.Errorf("Settings tab should badge 1 override")
	}
	if !strings.Contains(body, "data-deployment-rail") || !strings.Contains(body, "data-deployment-header") {
		t.Errorf("Overview should render the shared header and rail")
	}
}

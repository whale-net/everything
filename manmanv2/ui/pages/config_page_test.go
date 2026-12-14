package pages

import (
	"regexp"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func configPageFixture(isAdmin bool) ConfigPageData {
	return ConfigPageData{
		Layout:  components.LayoutData{Title: "Survival - Valheim"},
		Game:    &manmanpb.Game{GameId: 7, Name: "Valheim"},
		Config:  &manmanpb.GameConfig{ConfigId: 11, GameId: 7, Name: "Survival", Image: "valheim:latest"},
		IsAdmin: isAdmin,
		Settings: []ConfigSetting{
			{Key: "Name", Value: "Survival", Source: components.SourceConfig},
			{Key: "Image", Value: "valheim:latest", Source: components.SourceConfig},
			{Key: "Args", Source: components.SourceConfig},
			{Key: "Ports", Value: "2456/UDP", Source: components.SourceConfig, Overrides: []ConfigOverride{
				{SGCID: 21, ServerName: "alpha", Value: "2456->2456/UDP"},
				{SGCID: 22, ServerName: "beta", Value: "3456->2456/UDP"},
			}},
		},
		EnvVars: []ConfigSetting{
			{Key: "SERVER_PUBLIC", Value: "1", Source: components.SourceGameDefault},
			{Key: "WORLD", Value: "Dedicated", Source: components.SourceConfig, Overrides: []ConfigOverride{
				{SGCID: 22, ServerName: "beta", Value: "BetaWorld"},
			}},
		},
		Deployments: []ConfigDeploymentRow{
			{SGCID: 21, ServerName: "alpha", Status: "active"},
			{SGCID: 22, ServerName: "beta", Status: "active", OverrideCount: 1},
		},
		Files: []ConfigFileEntry{
			{StrategyID: 31, Name: "Server settings", TargetPath: "/config/settings.json", Format: "json"},
		},
		Servers: []*manmanpb.Server{{ServerId: 1, Name: "alpha"}},
	}
}

// rowByAttr returns the HTML of the <tr>/<li> carrying attr="value".
func rowByAttr(t *testing.T, body, attr, value, closeTag string) string {
	t.Helper()
	start := strings.Index(body, attr+`="`+value+`"`)
	if start < 0 {
		t.Fatalf("%s=%q not found in body: %s", attr, value, body)
	}
	end := strings.Index(body[start:], closeTag)
	if end < 0 {
		t.Fatalf("%s=%q not closed by %s", attr, value, closeTag)
	}
	return body[start : start+end]
}

func TestConfigPage_LevelPath(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	start := strings.Index(body, `aria-label="Level path"`)
	if start < 0 {
		t.Fatalf("expected a level path nav, got: %s", body)
	}
	nav := body[start : start+strings.Index(body[start:], "</nav>")]
	if !strings.Contains(nav, `href="/games"`) || !strings.Contains(nav, `href="/games/7"`) {
		t.Errorf("expected Games and game links in level path, got: %s", nav)
	}
	if !regexp.MustCompile(`aria-current="page"[^>]*>.*<span>Survival</span>`).MatchString(nav) {
		t.Errorf("expected the config as the current level path item, got: %s", nav)
	}
	if strings.Count(nav, "<a ") != 2 {
		t.Errorf("expected Games and game linked in a config-level path, got: %s", nav)
	}
}

func TestConfigPage_SettingBadges(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	for _, key := range []string{"Name", "Image", "Args", "Ports"} {
		row := rowByAttr(t, body, "data-setting", key, "</tr>")
		if !strings.Contains(row, ">Config</span>") {
			t.Errorf("expected Config badge on setting %s, got: %s", key, row)
		}
	}
	if row := rowByAttr(t, body, "data-setting", "Args", "</tr>"); !strings.Contains(row, "Not set") {
		t.Errorf("expected empty Args to show Not set, got: %s", row)
	}
	pub := rowByAttr(t, body, "data-env-key", "SERVER_PUBLIC", "</tr>")
	if !strings.Contains(pub, ">Game default</span>") || strings.Contains(pub, ">Config</span>") {
		t.Errorf("expected only Game default badge on inherited env key, got: %s", pub)
	}
	world := rowByAttr(t, body, "data-env-key", "WORLD", "</tr>")
	if !strings.Contains(world, ">Config</span>") || strings.Contains(world, "Game default") {
		t.Errorf("expected only Config badge on config env key, got: %s", world)
	}
}

func TestConfigPage_OverridingDeploymentsPerField(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))

	ports := rowByAttr(t, body, "data-setting", "Ports", "</tr>")
	for _, want := range []string{`href="/deployments/21"`, `href="/deployments/22"`, "alpha", "beta", "3456-&gt;2456/UDP"} {
		if !strings.Contains(ports, want) {
			t.Errorf("expected %q in Ports overrides, got: %s", want, ports)
		}
	}
	world := rowByAttr(t, body, "data-env-key", "WORLD", "</tr>")
	if !strings.Contains(world, `href="/deployments/22"`) || !strings.Contains(world, "BetaWorld") {
		t.Errorf("expected beta override on WORLD, got: %s", world)
	}
	if strings.Contains(world, `/deployments/21"`) {
		t.Errorf("alpha does not override WORLD, got: %s", world)
	}
	pub := rowByAttr(t, body, "data-env-key", "SERVER_PUBLIC", "</tr>")
	if strings.Contains(pub, "/deployments/") || !strings.Contains(pub, "None") {
		t.Errorf("expected no overriding deployments on SERVER_PUBLIC, got: %s", pub)
	}
}

func TestConfigPage_DeploymentsListed(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	deps := sectionByID(t, body, "config-deployments")
	for _, want := range []string{`href="/deployments/21"`, `href="/deployments/22"`, "As-is", "1 override", `id="config-deploy"`} {
		if !strings.Contains(deps, want) {
			t.Errorf("expected %q in deployments section, got: %s", want, deps)
		}
	}

	empty := configPageFixture(false)
	empty.Deployments = nil
	deps = sectionByID(t, renderPage(t, ConfigPage(empty)), "config-deployments")
	if !strings.Contains(deps, "Not deployed yet.") || strings.Contains(deps, `id="config-deploy"`) {
		t.Errorf("expected empty state and no deploy form for non-admin, got: %s", deps)
	}
}

func TestConfigPage_EditorLinks(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	editors := sectionByID(t, body, "config-editors")
	wantActions := `id="config-actions-link" href="` + components.ConfigActionsEditorURL(7, 11) + `"`
	wantVolumes := `id="config-volumes-link" href="` + components.ConfigVolumesEditorURL(7, 11) + `"`
	if !strings.Contains(editors, wantActions) {
		t.Errorf("expected %s, got: %s", wantActions, editors)
	}
	if !strings.Contains(editors, wantVolumes) {
		t.Errorf("expected %s, got: %s", wantVolumes, editors)
	}
	if !strings.Contains(editors, `href="/games/7/configs/11/actions"`) {
		t.Errorf("expected actions editor at /games/7/configs/11/actions, got: %s", editors)
	}
}

func TestConfigPage_PatchEntriesLinkToEditor(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	files := sectionByID(t, body, "config-files")
	entry := rowByAttr(t, files, "data-file-strategy", "31", "</li>")
	wantLink := `href="` + components.ConfigPatchesEditorURL(7, 11, 31) + `"`
	for _, want := range []string{"/config/settings.json", "json", wantLink} {
		if !strings.Contains(entry, want) {
			t.Errorf("expected %q in file entry, got: %s", want, entry)
		}
	}
	if strings.Contains(entry, `data-unsupported="true"`) {
		t.Errorf("patch entry must be a live link, got: %s", entry)
	}
}

func TestConfigPage_DangerZoneAdminOnly(t *testing.T) {
	if body := renderPage(t, ConfigPage(configPageFixture(true))); !strings.Contains(body, `id="config-delete-confirm"`) {
		t.Errorf("expected delete confirm for admin")
	}
	if body := renderPage(t, ConfigPage(configPageFixture(false))); strings.Contains(body, `id="danger-zone"`) {
		t.Errorf("non-admin must not see danger zone")
	}
}

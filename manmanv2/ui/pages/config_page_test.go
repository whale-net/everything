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
		Settings: ConfigSettings{
			Frame: components.EditorFrameData{Scope: "config:11:settings", SaveURL: ConfigSettingsURL(7, 11), DiscardURL: ConfigSettingsURL(7, 11)},
			Name:  "Survival",
			Image: "valheim:latest",
			Env: []ConfigEnvRow{
				{Key: "WORLD", Value: "Dedicated", Source: components.SourceConfig, Overrides: []ConfigOverride{{SGCID: 22, ServerName: "beta", Value: "BetaWorld"}}},
				{Key: "SERVER_PUBLIC", Value: "1", Source: components.SourceGameDefault},
			},
		},
		Ports: []ConfigPortRow{{ContainerPort: 2456, Protocol: "UDP", Uses: []ConfigPortUse{
			{SGCID: 21, ServerName: "alpha", HostPort: 2456},
			{SGCID: 22, ServerName: "beta", HostPort: 3456},
		}}},
		Deployments: []ConfigDeploymentRow{
			{SGCID: 21, ServerName: "alpha", Status: "running"},
			{SGCID: 22, ServerName: "beta", Status: "stopped", OverrideCount: 1},
		},
		Files: []ConfigFileEntry{
			{StrategyID: 31, Name: "Server settings", TargetPath: "/config/settings.json", Format: "json", Patches: []ConfigFilePatch{{Content: `{"max": 16}`}}},
		},
		Volumes: []ConfigVolumeSummary{
			{Name: "config", VolumeType: "bind", ContainerPath: "/config", PatchTargets: 2},
			{Name: "world", VolumeType: "bind", ContainerPath: "/config/world", InsideOf: "config", BackupEveryMinutes: 60, PreBackupSteps: 2},
		},
		Mods: []ConfigModSummary{{ConfigLibraryRef: ConfigLibraryRef{ID: 3, Name: "QoL Plugins"}, AddonCount: 7}},
		Actions: []ConfigActionSummary{
			{Label: "Save world", Command: "save", Source: components.SourceGameDefault, PreBackup: 1},
			{Label: "Dev mode", Source: components.SourceGameDefault, Hidden: true},
		},
		Servers: []*manmanpb.Server{{ServerId: 1, Name: "alpha"}},
	}
}

// elementByID returns the outer HTML of the element with the given id,
// balancing nested tags of the same name.
func elementByID(t *testing.T, body, id string) string {
	t.Helper()
	at := strings.Index(body, `id="`+id+`"`)
	if at < 0 {
		t.Fatalf("element #%s not found in body: %s", id, body)
	}
	start := strings.LastIndex(body[:at], "<")
	name := body[start+1:]
	name = name[:strings.IndexAny(name, " \n\t>")]
	open, closeTag := regexp.MustCompile(`<`+name+`[\s>]`), "</"+name+">"
	depth, pos := 0, start
	for {
		o := open.FindStringIndex(body[pos:])
		c := strings.Index(body[pos:], closeTag)
		if c < 0 {
			t.Fatalf("element #%s not closed", id)
		}
		if o != nil && o[0] < c {
			depth++
			pos += o[1]
			continue
		}
		depth--
		pos += c + len(closeTag)
		if depth == 0 {
			return body[start:pos]
		}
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
}

func TestConfigPage_SectionMenu(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	start := strings.Index(body, `aria-label="Config sections"`)
	if start < 0 {
		t.Fatalf("expected a section menu, got: %s", body)
	}
	nav := body[start : start+strings.Index(body[start:], "</nav>")]
	for _, id := range []string{"config-runtime", "config-ports", "config-env", "config-files", "config-volumes", "config-mods", "config-actions", "danger-zone"} {
		if !strings.Contains(nav, `href="#`+id+`"`) {
			t.Errorf("section menu missing #%s: %s", id, nav)
		}
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("section #%s missing from page", id)
		}
	}
	if !regexp.MustCompile(`href="#config-env"[^>]*>\s*Environment\s*<span class="badge badge-sm badge-ghost">2</span>`).MatchString(nav) {
		t.Errorf("expected Environment count 2, got: %s", nav)
	}
	if nonAdmin := renderPage(t, ConfigPage(configPageFixture(false))); strings.Contains(nonAdmin, `href="#danger-zone"`) {
		t.Errorf("non-admin menu must not link the danger zone")
	}
}

func TestConfigPage_SettingsEditInPlaceWithLabelledFields(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	for _, want := range []string{
		`data-editor-scope="config:11:settings"`,
		`hx-post="/games/7/configs/11/settings"`,
		`name="expected_version"`,
		`name="config_fingerprint"`,
		`<span class="fieldset-legend">Name</span>`,
		`<span class="fieldset-legend">Image</span>`,
		`<span class="fieldset-legend">Args</span>`,
		`<span class="fieldset-legend">Entrypoint</span>`,
		`<span class="fieldset-legend">Command</span>`,
		`data-editor-unsaved-template`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in settings editor", want)
		}
	}
	if strings.Contains(body, `hx-swap="none"`) {
		t.Errorf("settings must swap in place, not hx-swap=none")
	}
	world := rowByAttr(t, body, "data-env-key", "WORLD", "</tr>")
	for _, want := range []string{`name="env.0.key" value="WORLD"`, `name="env.0.value" value="Dedicated"`, `aria-label="Value for WORLD"`, `value="env-remove:0"`, `href="/deployments/22?tab=settings"`, "BetaWorld", ">Override</span>"} {
		if !strings.Contains(world, want) {
			t.Errorf("expected %q in WORLD row, got: %s", want, world)
		}
	}
	pub := rowByAttr(t, body, "data-env-key", "SERVER_PUBLIC", "</tr>")
	if !strings.Contains(pub, ">Game default</span>") || strings.Contains(pub, "<input") || !strings.Contains(pub, `value="env-set:SERVER_PUBLIC"`) {
		t.Errorf("game default row must be read-only with Set for config, got: %s", pub)
	}
	if !strings.Contains(body, `value="env-add"`) {
		t.Errorf("expected Add variable op")
	}

	ro := renderPage(t, ConfigPage(configPageFixture(false)))
	if !regexp.MustCompile(`id="config-name"[^>]*disabled`).MatchString(ro) || strings.Contains(ro, `value="env-add"`) {
		t.Errorf("non-admin settings must be read-only")
	}
}

func TestConfigPage_NewEnvRowHasEditableName(t *testing.T) {
	data := configPageFixture(true)
	data.Settings.Env = append(data.Settings.Env[:1:1], ConfigEnvRow{Source: components.SourceConfig, New: true, Error: "Name the variable, or remove the row."})
	body := renderPage(t, ConfigSettingsForm(data))
	for _, want := range []string{`name="env.1.new" value="1"`, `name="env.1.key"`, `aria-label="Variable name"`, "input-error", "Name the variable, or remove the row."} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in new env row", want)
		}
	}
}

func TestConfigPage_InvalidDraftShowsInlineErrorsAndRedBar(t *testing.T) {
	data := configPageFixture(true)
	data.Settings.Name = ""
	data.Settings.NameError = "Name is required."
	data.Settings.Frame.State = components.EditorInvalid
	data.Settings.Frame.Changes = 1
	data.Settings.Frame.Errors = []components.FieldError{{Field: "Name", Message: "Name is required."}}
	body := renderPage(t, ConfigSettingsForm(data))
	for _, want := range []string{`data-editor-dirty="true"`, "border-error bg-error/10", "Fix 1 error to save", `class="label text-error">Name is required.`, "input w-full input-error"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in invalid settings form", want)
		}
	}
}

func TestConfigPage_Summaries(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))

	ports := elementByID(t, body, "config-ports")
	for _, want := range []string{"2456", "UDP", `href="/deployments/21?tab=settings"`, `href="/deployments/22?tab=settings"`, "3456"} {
		if !strings.Contains(ports, want) {
			t.Errorf("expected %q in ports summary, got: %s", want, ports)
		}
	}

	files := elementByID(t, body, "config-files")
	entry := rowByAttr(t, files, "data-file-strategy", "31", "</ul>")
	for _, want := range []string{"/config/settings.json", "json", `href="` + components.ConfigPatchesEditorURL(7, 11, 31) + `"`, "Patch 1:", "{&#34;max&#34;: 16}"} {
		if !strings.Contains(entry, want) {
			t.Errorf("expected %q in file entry, got: %s", want, entry)
		}
	}

	vols := elementByID(t, body, "config-volumes")
	for _, want := range []string{`id="config-volumes-link" href="` + components.ConfigVolumesEditorURL(7, 11) + `"`, "Target of 2 config file patches.", "Inside config", "Backed up every 60m", "2 pre-backup actions", "No backup."} {
		if !strings.Contains(vols, want) {
			t.Errorf("expected %q in volumes summary, got: %s", want, vols)
		}
	}

	mods := elementByID(t, body, "config-mods")
	if !strings.Contains(mods, "QoL Plugins") || !strings.Contains(mods, "7 addons") || !strings.Contains(mods, "Install status") {
		t.Errorf("expected library summary, got: %s", mods)
	}

	actions := elementByID(t, body, "config-actions")
	if !strings.Contains(actions, `id="config-actions-link" href="/games/7/configs/11/actions"`) {
		t.Errorf("expected actions editor link, got: %s", actions)
	}
	if !strings.Contains(rowByAttr(t, actions, "data-config-action", "Save world", "</li>"), "Pre-backup 1") {
		t.Errorf("expected pre-backup badge on Save world")
	}
	if dev := rowByAttr(t, actions, "data-config-action", "Dev mode", "</li>"); !strings.Contains(dev, "line-through") || !strings.Contains(dev, "hidden on this config") {
		t.Errorf("hidden action must be struck through, got: %s", dev)
	}
}

func TestConfigPage_EmptySummariesPointToAction(t *testing.T) {
	data := configPageFixture(true)
	data.Ports, data.Volumes, data.Mods, data.Actions, data.Deployments = nil, nil, nil, nil, nil
	body := renderPage(t, ConfigPage(data))
	for _, want := range []string{"data-config-ports-empty", "data-config-volumes-empty", "data-config-mods-empty", "data-config-actions-empty", "Not deployed yet."} {
		if !strings.Contains(body, want) {
			t.Errorf("expected empty state %q", want)
		}
	}
}

func TestConfigPage_HeaderDuplicateAndDeploy(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	header := elementByID(t, body, "config-header")
	for _, want := range []string{
		"2 deployments, 1 running",
		`hx-post="/games/7/configs/11/duplicate"`,
		`hx-indicator="#config-header-pending"`,
		`id="config-deploy"`,
		`hx-post="/games/7/configs/11/deploy"`,
		`hx-target="#config-deployments"`,
		`name="from" value="config-page"`,
		`hx-indicator="#config-deploy-pending"`,
		`id="config-deploy-pending"`,
		`<option value="1">alpha</option>`,
	} {
		if !strings.Contains(header, want) {
			t.Errorf("expected %q in header, got: %s", want, header)
		}
	}
	if !strings.Contains(header, `data-unsupported="true"`) {
		t.Errorf("History must render as not yet supported")
	}
	if ro := elementByID(t, renderPage(t, ConfigPage(configPageFixture(false))), "config-header"); strings.Contains(ro, "/duplicate") || strings.Contains(ro, `id="config-deploy"`) {
		t.Errorf("non-admin header must not offer Duplicate or Deploy, got: %s", ro)
	}
}

func TestConfigPage_DeploymentsRail(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	deps := elementByID(t, body, "config-deployments")
	for _, want := range []string{`href="/deployments/21"`, `href="/deployments/22"`, "As-is", "1 override", ">Running</span>", ">Stopped</span>", "Deploy to another server"} {
		if !strings.Contains(deps, want) {
			t.Errorf("expected %q in deployments rail, got: %s", want, deps)
		}
	}
}

func TestConfigPage_DeleteNeedsAcknowledgement(t *testing.T) {
	body := renderPage(t, ConfigPage(configPageFixture(true)))
	zone := elementByID(t, body, "danger-zone")
	btn := rowByAttr(t, zone, "hx-post", "/games/7/configs/11/delete", "</button>")
	start := strings.LastIndex(zone[:strings.Index(zone, `hx-post="/games/7/configs/11/delete"`)], "<button")
	tag := zone[start:strings.Index(zone, btn)+len(btn)]
	if !strings.Contains(tag, " disabled") || !strings.Contains(tag, `:disabled="!ack"`) || !strings.Contains(tag, `type="button"`) {
		t.Errorf("delete must start disabled and enable only on ack, got: %s", tag)
	}
	for _, want := range []string{`x-data="{ ack: false }"`, `x-model="ack"`, "I understand alpha is running and stops now", "(alpha, beta)"} {
		if !strings.Contains(zone, want) {
			t.Errorf("expected %q in danger zone, got: %s", want, zone)
		}
	}
	if strings.Contains(renderPage(t, ConfigPage(configPageFixture(false))), `id="danger-zone"`) {
		t.Errorf("non-admin must not see danger zone")
	}
}

func TestConfigDeleteAcknowledgement(t *testing.T) {
	d := configPageFixture(true)
	d.Deployments = []ConfigDeploymentRow{{ServerName: "a", Status: "stopped"}}
	if got := d.DeleteAcknowledgement(); got != "I understand its deployments are removed" {
		t.Errorf("stopped deployments: %q", got)
	}
	d.Deployments = nil
	if got := d.DeleteAcknowledgement(); got != "I understand this cannot be undone" {
		t.Errorf("no deployments: %q", got)
	}
}

func TestConfigForm_RendersInWorkspaceShell(t *testing.T) {
	game := &manmanpb.Game{GameId: 7, Name: "Valheim"}
	create := renderPage(t, ConfigForm(components.LayoutData{Title: "New config"}, game, nil, false))
	for _, want := range []string{`aria-label="Level path"`, `hx-post="/games/7/configs/create"`, `<span class="fieldset-legend">Name</span>`, `<span class="fieldset-legend">Image</span>`, "Create config", "novalidate"} {
		if !strings.Contains(create, want) {
			t.Errorf("expected %q in create form", want)
		}
	}
	if !strings.Contains(create, "Jump to a game, config, or deployment") || !strings.Contains(create, `id="toast"`) {
		t.Errorf("create form must render inside the workspace shell")
	}
	edit := renderPage(t, ConfigForm(components.LayoutData{Title: "Edit"}, game, &manmanpb.GameConfig{ConfigId: 11, Name: "Survival", Image: "valheim:latest"}, true))
	for _, want := range []string{`hx-post="/games/7/configs/11/edit"`, `value="Survival"`, "Save config", `href="/games/7/configs/11"`} {
		if !strings.Contains(edit, want) {
			t.Errorf("expected %q in edit form", want)
		}
	}
}

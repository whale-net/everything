package pages

import (
	"context"
	"strings"
	"testing"
	"time"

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
		OverrideCount: 2,
		Env: []DeploymentEnvSetting{
			{Key: "BASE_ONLY", Value: "g", Source: components.SourceGameDefault},
			{Key: "CFG_VAR", Value: "c", Source: components.SourceConfig, ConfigURL: "/games/1/configs/3#env-CFG_VAR"},
			{Key: "OVR_VAR", Value: "d", Source: components.SourceDeploymentOverride},
		},
		Settings: DeploymentSettings{
			Frame: components.EditorFrameData{Scope: "deployment:7:settings", Version: 4, SaveURL: DeploymentSettingsURL(7), DiscardURL: DeploymentSettingsURL(7)},
			Env: []DeploymentEnvRow{
				{Key: "OVR_VAR", Value: "d", Source: components.SourceDeploymentOverride, InheritedValue: "c0", InheritedSource: components.SourceConfig},
				{Key: "BASE_ONLY", Value: "g", Source: components.SourceGameDefault},
				{Key: "CFG_VAR", Value: "c", Source: components.SourceConfig, ConfigURL: "/games/1/configs/3#env-CFG_VAR"},
			},
			Ports:      []DeploymentPortRow{{ContainerPort: "2456", Protocol: "UDP", HostPort: "32456"}},
			PortRanges: []string{"32000-33000/udp"},
			ServerName: "host-01",
			ServerURL:  "/servers/2",
		},
		Volumes:  []DeploymentVolume{{Name: "world", VolumeType: "bind", ContainerPath: "/data", HostSubpath: "world"}},
		Sessions: DeploymentSessions{Rows: []DeploymentSessionRow{{SessionID: 91, Status: "crashed"}}},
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

// Env rows are read-only with a ghost Override; an override row edits its
// value in place, shows what it replaces and offers Revert. Every button is
// a draft op on the Settings editor, never a direct write.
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
	for _, key := range []string{"BASE_ONLY", "CFG_VAR"} {
		row := envRow(t, body, key)
		if !strings.Contains(row, `name="op" value="env-override:`+key+`" class="btn btn-sm btn-ghost">Override</button>`) {
			t.Errorf("%s should offer a ghost Override draft op: %s", key, row)
		}
		if strings.Contains(row, "<input") || !strings.Contains(row, `x-show="!overridesOnly"`) {
			t.Errorf("%s should be read-only and hidden by Overrides only: %s", key, row)
		}
	}
	row := envRow(t, body, "OVR_VAR")
	for _, want := range []string{
		`name="env.0.key" value="OVR_VAR"`, `name="env.0.value" value="d"`,
		`Config value: <span class="font-mono">c0</span>`,
		`value="env-revert:OVR_VAR" class="btn btn-sm btn-ghost">Revert to config</button>`,
	} {
		if !strings.Contains(row, want) {
			t.Errorf("override row missing %s: %s", want, row)
		}
	}
	for _, direct := range []string{"/env/override", "/env/revert"} {
		if strings.Contains(body, direct) {
			t.Errorf("Settings must change the draft only, found a direct write to %s", direct)
		}
	}
	if !strings.Contains(body, `data-testid="settings-filter-overrides"`) || !strings.Contains(body, `<span class="badge badge-sm badge-soft badge-accent">2</span>`) {
		t.Errorf("Overrides only filter should count the override and the port binding")
	}
}

// Revert names what the value falls back to.
func TestDeploymentEnvRow_RevertLabel(t *testing.T) {
	for src, want := range map[components.SettingSource]string{
		components.SourceConfig:      "Revert to config",
		components.SourceGameDefault: "Revert to game default",
		"":                           "Remove override",
	} {
		if got := (DeploymentEnvRow{Source: components.SourceDeploymentOverride, InheritedSource: src}).RevertLabel(); got != want {
			t.Errorf("RevertLabel(%q) = %q, want %q", src, got, want)
		}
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

// The Settings tab is cards beside the shared rail: the override editor
// (ports and env in one EditorFrame with a pending spinner), config files,
// inherited settings, volumes and the danger zone.
func TestDeploymentPage_SettingsCards(t *testing.T) {
	body := renderDeploymentPage(t, deploymentPageFixture(DeploymentTabSettings))
	for _, want := range []string{
		`data-editor-scope="deployment:7:settings"`,
		`hx-post="/deployments/7/settings"`,
		`name="expected_version" value="4"`,
		`id="` + DeploymentSettingsPendingID + `" class="htmx-indicator`,
		`data-testid="settings-filter-all"`,
		`id="deployment-ports"`, `id="deployment-env"`, `id="deployment-files"`,
		`data-testid="deployment-inherited"`, `id="deployment-volumes"`, `id="danger-zone"`,
		">Danger zone<", ">Inherited from config<",
		"data-deployment-rail",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Settings tab missing %s", want)
		}
	}
	if n := strings.Count(body, `class="card bg-base-100 border`); n < 6 {
		t.Errorf("Settings sections should render as cards, got %d", n)
	}
}

// The add-override form uses the shared text fields and adds to the draft.
func TestDeploymentPage_AddOverrideForm(t *testing.T) {
	data := deploymentPageFixture(DeploymentTabSettings)
	data.Settings.NewKey = "bad key"
	data.Settings.NewKeyError = "Variable name must not contain whitespace."
	body := renderDeploymentPage(t, data)
	add := testIDSection(t, body, "deployment-env-add")
	for _, want := range []string{
		`class="fieldset"`, `name="new_key"`, `value="bad key"`, `name="new_value"`,
		"Variable name must not contain whitespace.", `value="env-add"`,
	} {
		if !strings.Contains(add, want) {
			t.Errorf("add-override form missing %s:\n%s", want, add)
		}
	}
	if !strings.Contains(body, `x-data="{ adding: true }"`) {
		t.Errorf("a typed or rejected new override keeps the form open")
	}
}

// Volumes show one note in place of per-operation placeholders.
func TestDeploymentPage_VolumesCardSingleNote(t *testing.T) {
	body := renderDeploymentPage(t, deploymentWithBackupSchedule())
	card := testIDSection(t, body, "deployment-volume")
	if strings.Contains(card, `data-unsupported="true"`) {
		t.Errorf("volume rows should carry no placeholders:\n%s", card)
	}
	start := strings.Index(body, `id="deployment-volumes"`)
	end := strings.Index(body, `id="danger-zone"`)
	volumes := body[start:end]
	if n := strings.Count(volumes, `data-testid="deployment-volume-note"`); n != 1 {
		t.Errorf("volume notes = %d, want 1", n)
	}
	if strings.Count(volumes, `data-unsupported="true"`) != 0 {
		t.Errorf("Volumes card should have no unsupported placeholders")
	}
	if !strings.Contains(volumes, `name="backup_config_id" value="5"`) {
		t.Errorf("Back up now missing for the scheduled volume")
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

// Port bindings show their Source and the host's allowed ranges; an invalid
// host port is flagged inline with the typed value kept.
func TestDeploymentPage_PortsEditor(t *testing.T) {
	data := deploymentPageFixture(DeploymentTabSettings)
	data.Settings.Ports = append(data.Settings.Ports, DeploymentPortRow{ContainerPort: "27015", Protocol: "TCP", HostPort: "99", Error: "Outside host-01's allowed ranges"})
	body := renderDeploymentPage(t, data)
	start := strings.Index(body, `data-testid="deployment-ports-editor"`)
	if start < 0 {
		t.Fatalf("no ports editor on the Settings tab")
	}
	editor := body[start : start+strings.Index(body[start:], `id="deployment-env"`)]
	for _, want := range []string{
		"<th>Source</th>", ">Deployment override<",
		`name="port.0.container" value="2456"`, `name="port.0.protocol" value="UDP"`, `name="port.0.host" value="32456"`,
		"2456/udp",
		`Allowed on <a href="/servers/2" class="link">host-01</a>: 32000-33000/udp.`,
		`name="port.1.host" value="99" class="input input-sm font-mono w-28 input-error"`,
		`<div class="text-xs text-error mt-1" data-port-error>Outside host-01&#39;s allowed ranges</div>`,
		`value="port-add"`, `value="port-random:1"`, `value="port-remove:1"`,
	} {
		if !strings.Contains(editor, want) {
			t.Errorf("ports editor missing %s:\n%s", want, editor)
		}
	}
}

// A port binding added in the draft has an editable container port.
func TestDeploymentPage_NewPortRowEditable(t *testing.T) {
	data := deploymentPageFixture(DeploymentTabSettings)
	data.Settings.Ports = []DeploymentPortRow{{Protocol: "TCP", New: true}}
	body := renderDeploymentPage(t, data)
	for _, want := range []string{`name="port.0.new" value="1"`, `type="number" min="1" max="65535" name="port.0.container"`, `<select name="port.0.protocol"`} {
		if !strings.Contains(body, want) {
			t.Errorf("new port row missing %s", want)
		}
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
	if !strings.Contains(body, ">2 overrides</span>") {
		t.Errorf("Settings tab should badge 2 overrides")
	}
	if !strings.Contains(body, "data-deployment-rail") || !strings.Contains(body, "data-deployment-header") {
		t.Errorf("Overview should render the shared header and rail")
	}
}

// testIDSection returns the markup from data-testid=id up to the next testid.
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

// Ran-for runs to the end, or to now while live; unknown ends read blank.
func TestSessionRanFor(t *testing.T) {
	start := time.Date(2026, 12, 14, 14, 2, 0, 0, time.Local)
	now := start.Add(3*time.Hour + 12*time.Minute)
	cases := []struct {
		name string
		row  DeploymentSessionRow
		want string
	}{
		{"live runs to now", DeploymentSessionRow{Status: "running", Started: start}, "3h 12m"},
		{"ended", DeploymentSessionRow{Status: "stopped", Started: start, Ended: start.Add(2 * time.Minute)}, "2m"},
		{"multi-day", DeploymentSessionRow{Status: "completed", Started: start, Ended: start.Add(26 * time.Hour)}, "1d 2h"},
		{"never started", DeploymentSessionRow{Status: "pending"}, ""},
		{"ended without end time", DeploymentSessionRow{Status: "stopped", Started: start}, ""},
	}
	for _, c := range cases {
		if got := SessionRanFor(c.row, now); got != c.want {
			t.Errorf("%s: SessionRanFor = %q, want %q", c.name, got, c.want)
		}
	}
}

// Notes explain a crash; other sessions have none.
func TestSessionNotes(t *testing.T) {
	cases := map[DeploymentSessionRow]string{
		{Status: "crashed", ExitCode: 137}: "exit 137 (killed, out of memory)",
		{Status: "crashed", ExitCode: 2}:   "exit 2 (exited with code 2)",
		{Status: "crashed"}:                "crashed without an exit code",
		{Status: "stopped", ExitCode: 143}: "",
		{Status: "running"}:                "",
	}
	for row, want := range cases {
		if got := SessionNotes(row); got != want {
			t.Errorf("SessionNotes(%s, %d) = %q, want %q", row.Status, row.ExitCode, got, want)
		}
	}
}

func TestDeploymentSessionsURL(t *testing.T) {
	cases := []struct {
		status string
		page   int
		want   string
	}{
		{"", 1, "/deployments/7?tab=sessions"},
		{"crashed", 1, "/deployments/7?tab=sessions&status=crashed"},
		{"", 3, "/deployments/7?tab=sessions&page=3"},
		{"stopped", 2, "/deployments/7?tab=sessions&status=stopped&page=2"},
	}
	for _, c := range cases {
		if got := DeploymentSessionsURL(7, c.status, c.page); got != c.want {
			t.Errorf("DeploymentSessionsURL(%q, %d) = %q, want %q", c.status, c.page, got, c.want)
		}
	}
}

// Start times read as a day and clock time against the tab's clock, with
// the live session's duration running to that clock.
func TestDeploymentSessionsTab_Render(t *testing.T) {
	now := time.Date(2026, 12, 14, 17, 14, 0, 0, time.Local)
	data := deploymentPageFixture(DeploymentTabSessions)
	data.Sessions = DeploymentSessions{Now: now, Page: 1, Rows: []DeploymentSessionRow{
		{SessionID: 501, Status: "running", Started: time.Date(2026, 12, 14, 14, 2, 0, 0, time.Local)},
		{SessionID: 500, Status: "stopped", Started: time.Date(2026, 12, 13, 19, 40, 0, 0, time.Local), Ended: time.Date(2026, 12, 14, 0, 42, 0, 0, time.Local)},
	}}
	body := renderDeploymentPage(t, data)
	for _, want := range []string{
		">Today 14:02</time>", ">Yesterday 19:40</time>",
		"<td data-ran-for>3h 12m</td>", "<td data-ran-for>5h 2m</td>",
		`class="btn btn-sm join-item btn-active" href="/deployments/7?tab=sessions" aria-current="true"`,
		`<span class="btn btn-sm join-item btn-disabled" aria-disabled="true">«</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Sessions tab missing %s", want)
		}
	}
	empty := renderDeploymentPage(t, DeploymentPageData{SGCID: 7, Tab: DeploymentTabSessions})
	if !strings.Contains(empty, "This deployment has no sessions yet.") {
		t.Errorf("empty Sessions tab should say so")
	}
}

package components

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

func renderHeader(t *testing.T, d DeploymentHeaderData) string {
	t.Helper()
	var b strings.Builder
	if err := DeploymentHeader(d).Render(context.Background(), &b); err != nil {
		t.Fatalf("render header: %v", err)
	}
	return b.String()
}

func renderRail(t *testing.T, d DeploymentRailData) string {
	t.Helper()
	var b strings.Builder
	if err := DeploymentRail(d).Render(context.Background(), &b); err != nil {
		t.Fatalf("render rail: %v", err)
	}
	return b.String()
}

var submitButton = regexp.MustCompile(`<button type="submit" class="([^"]*)">([^<]*)</button>`)

// headerButtons returns "label|classes" for each action button, in order.
func headerButtons(html string) []string {
	var out []string
	for _, m := range submitButton.FindAllStringSubmatch(html, -1) {
		out = append(out, m[2]+"|"+m[1])
	}
	return out
}

func TestDeploymentHeader_ActionsByState(t *testing.T) {
	cases := []struct {
		name       string
		latest     *manmanpb.Session
		wantStatus string
		want       []string
		wantVerbs  []string
	}{
		{"running", &manmanpb.Session{Status: "running"}, "Running",
			[]string{"Restart|btn btn-ghost", "Stop|btn btn-error"}, []string{"restart", "stop"}},
		{"stopped", &manmanpb.Session{Status: "stopped"}, "Stopped",
			[]string{"Start|btn btn-primary"}, []string{"start"}},
		{"crashed", &manmanpb.Session{Status: "crashed"}, "Crashed",
			[]string{"Start|btn btn-primary"}, []string{"start"}},
		{"never deployed", nil, "Never deployed",
			[]string{"Deploy|btn btn-primary"}, []string{"start"}},
		{"starting", &manmanpb.Session{Status: "starting"}, "Starting", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			html := renderHeader(t, DeploymentHeaderData{SGCID: 42, Name: "vanilla on host-01", Latest: tc.latest})

			if !strings.Contains(html, ">"+tc.wantStatus+"</span>") {
				t.Errorf("status badge %q missing: %s", tc.wantStatus, html)
			}
			got := headerButtons(html)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("actions = %v, want %v", got, tc.want)
			}
			for _, verb := range tc.wantVerbs {
				if !strings.Contains(html, `hx-post="/sessions/deployments/42/`+verb+`"`) {
					t.Errorf("missing hx-post for %s: %s", verb, html)
				}
			}
			if n := strings.Count(html, "hx-confirm="); n != len(tc.want) {
				t.Errorf("hx-confirm count = %d, want one per action (%d)", n, len(tc.want))
			}
			if n := strings.Count(html, `hx-indicator="#deployment-header-42-pending"`); n != len(tc.want) {
				t.Errorf("hx-indicator count = %d, want %d", n, len(tc.want))
			}
			if n := strings.Count(html, `hx-target="#deployment-header-42"`); n != len(tc.want) {
				t.Errorf("hx-target count = %d, want %d", n, len(tc.want))
			}
			if len(tc.want) > 0 && !strings.Contains(html, `name="from" value="deployment-header"`) {
				t.Errorf("actions must post from=deployment-header: %s", html)
			}
			if !strings.Contains(html, `id="deployment-header-42-pending"`) {
				t.Errorf("pending indicator missing: %s", html)
			}
		})
	}
}

func TestDeploymentHeader_ConnectOnlyWhileRunning(t *testing.T) {
	connect := ConnectAddressView{Addresses: []ConnectAddress{{Address: "203.0.113.7:2456", Protocol: "UDP"}}}
	running := renderHeader(t, DeploymentHeaderData{SGCID: 1, Latest: &manmanpb.Session{Status: "running"}, Connect: connect})
	if !strings.Contains(running, "203.0.113.7:2456") || !strings.Contains(running, `title="Copy connect address"`) {
		t.Errorf("running header must show the address with Copy: %s", running)
	}
	stopped := renderHeader(t, DeploymentHeaderData{SGCID: 1, Latest: &manmanpb.Session{Status: "stopped"}, Connect: connect})
	if strings.Contains(stopped, "203.0.113.7:2456") {
		t.Errorf("stopped header must not show a connect address: %s", stopped)
	}
}

func TestDeploymentHeader_Password(t *testing.T) {
	with := renderHeader(t, DeploymentHeaderData{SGCID: 7, Latest: &manmanpb.Session{Status: "running"}, Password: "hunter2"})
	for _, want := range []string{
		"data-password",
		`id="deployment-header-7-reveal" type="checkbox"`,
		`for="deployment-header-7-reveal"`,
		">Reveal</label>",
		">Hide</label>",
		"••••••••",
		`title="Copy password"`,
		`hidden peer-checked:inline">hunter2</span>`,
	} {
		if !strings.Contains(with, want) {
			t.Errorf("password present: missing %q in %s", want, with)
		}
	}

	without := renderHeader(t, DeploymentHeaderData{SGCID: 7, Latest: &manmanpb.Session{Status: "running"}})
	for _, banned := range []string{"data-password", "Reveal", "Copy password", "••••••••"} {
		if strings.Contains(without, banned) {
			t.Errorf("password absent: unexpected %q in %s", banned, without)
		}
	}
}

func TestDeploymentHeader_LevelPath(t *testing.T) {
	html := renderHeader(t, DeploymentHeaderData{SGCID: 3, Name: "vanilla on host-01", Path: []LevelPathItem{
		{Level: LevelGame, Name: "Valheim", URL: GamePageURL(1)},
		{Level: LevelConfig, Name: "vanilla", URL: ConfigPageURL(1, 2)},
		{Level: LevelDeployment, Name: "host-01"},
	}})
	for _, want := range []string{`aria-label="Level path"`, `href="/games/1"`, `href="/games/1/configs/2"`, "vanilla on host-01</h1>"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in %s", want, html)
		}
	}
}

func TestVisibleQuickLinks(t *testing.T) {
	links := DeploymentQuickLinks(5, 9, 1, 2)
	labels := func(ls []QuickLink) string {
		var s []string
		for _, l := range ls {
			s = append(s, l.Label)
		}
		return strings.Join(s, ",")
	}
	viewer := &htmxauth.UserInfo{Roles: []string{"manmanv2-viewer"}}
	admin := &htmxauth.UserInfo{Roles: []string{"manmanv2-admin"}}

	if got, want := labels(VisibleQuickLinks(links, viewer)), "Sessions,Backups,Activity"; got != want {
		t.Errorf("viewer links = %q, want %q", got, want)
	}
	if got, want := labels(VisibleQuickLinks(links, nil)), "Sessions,Backups,Activity"; got != want {
		t.Errorf("anonymous links = %q, want %q", got, want)
	}
	if got, want := labels(VisibleQuickLinks(links, admin)), "Sessions,Backups,Activity,File patches,Game commands,Manage server"; got != want {
		t.Errorf("admin links = %q, want %q", got, want)
	}
}

func TestDeploymentRail_RoleFilteredLinks(t *testing.T) {
	base := DeploymentRailData{Status: "running", Links: DeploymentQuickLinks(5, 9, 1, 2)}

	base.User = &htmxauth.UserInfo{Roles: []string{"manmanv2-viewer"}}
	viewer := renderRail(t, base)
	if !strings.Contains(viewer, `href="/deployments/5?tab=sessions"`) || !strings.Contains(viewer, `href="/backups"`) {
		t.Errorf("viewer rail missing open links: %s", viewer)
	}
	for _, hidden := range []string{"/deployments/5/patches", "/games/1/configs/2/actions", "/servers/9"} {
		if strings.Contains(viewer, hidden) {
			t.Errorf("viewer rail must hide admin link %s: %s", hidden, viewer)
		}
	}

	base.User = &htmxauth.UserInfo{Roles: []string{"server-manager"}}
	admin := renderRail(t, base)
	for _, want := range []string{"/deployments/5/patches", "/games/1/configs/2/actions", "/servers/9"} {
		if !strings.Contains(admin, `href="`+want+`"`) {
			t.Errorf("admin rail missing %s: %s", want, admin)
		}
	}
}

func TestDeploymentRail_LiveSessionAndBackup(t *testing.T) {
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	live := renderRail(t, DeploymentRailData{
		Status:      "running",
		ServerName:  "host-01",
		ServerURL:   ServersURL(9),
		ConfigName:  "vanilla",
		ConfigURL:   ConfigPageURL(1, 2),
		LiveSession: &manmanpb.Session{SessionId: 77, Status: "running", StartedAt: now.Add(-(3*time.Hour + 12*time.Minute)).Unix()},
		LastBackup:  &RailBackup{Status: "failed", At: now.Add(-14 * time.Minute), URL: BackupsURL()},
		Now:         now,
	})
	for _, want := range []string{`href="/sessions/77"`, "Up for", HumanDuration(3*time.Hour + 12*time.Minute), "Failed", `href="/servers/9"`, ">host-01</a>", ">vanilla</a>"} {
		if !strings.Contains(live, want) {
			t.Errorf("live rail missing %q: %s", want, live)
		}
	}

	idle := renderRail(t, DeploymentRailData{Status: "never_deployed"})
	for _, want := range []string{"Never deployed", "Not running", "Never"} {
		if !strings.Contains(idle, want) {
			t.Errorf("idle rail missing %q: %s", want, idle)
		}
	}
	if strings.Contains(idle, "Up for") || strings.Contains(idle, "Quick links") {
		t.Errorf("idle rail must omit Up for and empty links: %s", idle)
	}
}

// The rail's Mods row counts installs, badges failed and installing ones,
// and links to the deployment on the Workshop Installs tab.
func TestDeploymentRail_ModsRow(t *testing.T) {
	url := WorkshopInstallsURL(1, 5)
	got := renderRail(t, DeploymentRailData{Status: "running", Mods: &RailMods{Installed: 7, Failed: 1, Installing: 2, URL: url}})
	for _, want := range []string{
		">Mods</dt>",
		`<a class="link" href="/workshop?tab=installs&amp;game_id=1&amp;deployment_id=5">7 installed</a>`,
		`badge-error">1 failed</span>`,
		`badge-warning">2 installing</span>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rail Mods row missing %q: %s", want, got)
		}
	}
	none := renderRail(t, DeploymentRailData{Status: "running", Mods: &RailMods{URL: url}})
	if !strings.Contains(none, ">None installed</a>") || strings.Contains(none, "failed") {
		t.Errorf("rail with no installs must say None installed: %s", none)
	}
	if hidden := renderRail(t, DeploymentRailData{Status: "running"}); strings.Contains(hidden, ">Mods</dt>") {
		t.Errorf("rail without Mods must omit the row: %s", hidden)
	}
}

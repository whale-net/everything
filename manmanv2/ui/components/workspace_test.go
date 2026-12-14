package components

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

func renderComponent(t *testing.T, c templ.Component) string {
	t.Helper()
	var buf strings.Builder
	if err := c.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render failed: %v", err)
	}
	return buf.String()
}

var activeLinkRe = regexp.MustCompile(`<a href="([^"]*)" class="menu-active" aria-current="page"><span>([^<]*)</span>`)

func TestWorkspaceLayout_SidebarMarksActiveSection(t *testing.T) {
	cases := []struct {
		section WorkspaceSection
		href    string
	}{
		{SectionGames, GamesTreeURL("")},
		{SectionActivity, ActivityURL()},
		{SectionServers, ServersURL(0)},
		{SectionBackups, BackupsURL()},
		{SectionWorkshop, WorkshopURL("")},
	}
	for _, tc := range cases {
		t.Run(string(tc.section), func(t *testing.T) {
			html := renderComponent(t, WorkspaceLayout(WorkspaceData{Active: tc.section}))
			if n := strings.Count(html, "menu-active"); n != 1 {
				t.Fatalf("want exactly one menu-active item, got %d", n)
			}
			m := activeLinkRe.FindStringSubmatch(html)
			if m == nil {
				t.Fatalf("no active sidebar link in:\n%s", html)
			}
			if m[2] != string(tc.section) || m[1] != tc.href {
				t.Errorf("active link = %q -> %q, want %q -> %q", m[2], m[1], tc.section, tc.href)
			}
			for _, other := range cases {
				if !strings.Contains(html, "<span>"+string(other.section)+"</span>") {
					t.Errorf("sidebar missing %q", other.section)
				}
			}
		})
	}
}

func TestLevelPath_LinksAncestorsAndLeavesCurrentUnlinked(t *testing.T) {
	items := []LevelPathItem{
		{Level: LevelGame, Name: "Valheim", URL: GamePageURL(1)},
		{Level: LevelConfig, Name: "Vanilla", URL: ConfigPageURL(1, 2)},
		{Level: LevelDeployment, Name: "home-box", URL: DeploymentPageURL(3)},
	}
	html := renderComponent(t, LevelPath(items))

	if !strings.Contains(html, `href="/games"`) || !strings.Contains(html, ">Games</a>") {
		t.Errorf("Games root link missing:\n%s", html)
	}
	for _, it := range items[:2] {
		if !strings.Contains(html, `href="`+it.URL+`"`) {
			t.Errorf("ancestor %q not linked to %q", it.Name, it.URL)
		}
	}
	if strings.Contains(html, `href="`+items[2].URL+`"`) {
		t.Errorf("current item must not be linked:\n%s", html)
	}
	cur := regexp.MustCompile(`<li class="[^"]*font-semibold[^"]*" aria-current="page">.*?<span>home-box</span></li>`)
	if !cur.MatchString(html) {
		t.Errorf("current item not rendered as plain semibold text:\n%s", html)
	}
	for _, cls := range []string{"bg-base-content/40", "bg-primary", "bg-accent"} {
		if !strings.Contains(html, cls) {
			t.Errorf("missing level dot class %q", cls)
		}
	}
}

func TestSourceBadge_RendersAllLayers(t *testing.T) {
	cases := map[SettingSource]string{
		SourceGameDefault:        "Game default",
		SourceConfig:             "Config",
		SourceDeploymentOverride: "Deployment override",
	}
	for src, label := range cases {
		html := renderComponent(t, SourceBadge(src))
		if !strings.Contains(html, ">"+label+"</span>") || !strings.Contains(html, "badge") {
			t.Errorf("SourceBadge(%q) = %s, want badge labelled %q", src, html, label)
		}
	}
}

func TestUnsupportedControl_DisabledTaggedAndInert(t *testing.T) {
	html := renderComponent(t, UnsupportedControl("Restore"))
	if !regexp.MustCompile(`<button[^>]*\sdisabled[\s>][^>]*>Restore</button>`).MatchString(html) {
		t.Errorf("control not rendered disabled:\n%s", html)
	}
	if !strings.Contains(html, "Not yet supported") {
		t.Errorf("missing Not yet supported tag:\n%s", html)
	}
	for _, attr := range []string{"href", "hx-post", "hx-get", "hx-delete", "hx-put", "hx-patch"} {
		if strings.Contains(html, attr+"=") {
			t.Errorf("unsupported control must not carry %s:\n%s", attr, html)
		}
	}
}

func TestWorkspaceLayout_ToastRegionAndErrorRouting(t *testing.T) {
	html := renderComponent(t, WorkspaceLayout(WorkspaceData{Active: SectionGames}))
	if n := strings.Count(html, `id="toast"`); n != 1 {
		t.Fatalf("want exactly one toast region, got %d", n)
	}
	if !strings.Contains(html, `aria-live="polite"`) {
		t.Error("toast region must announce toasts (aria-live)")
	}
	for _, want := range []string{"htmx:response:error", "ctx.swap = 'none'", "showToast", "htmx:error"} {
		if !strings.Contains(html, want) {
			t.Errorf("error routing script missing %q", want)
		}
	}
}

func TestPendingIndicator_IsHTMXIndicator(t *testing.T) {
	html := renderComponent(t, PendingIndicator("deploy-pending"))
	for _, want := range []string{`id="deploy-pending"`, "htmx-indicator", "loading-spinner", `role="status"`} {
		if !strings.Contains(html, want) {
			t.Errorf("PendingIndicator missing %q: %s", want, html)
		}
	}
}

func TestWorkspaceLayout_StatusLazyLoadsWhenNil(t *testing.T) {
	html := renderComponent(t, WorkspaceLayout(WorkspaceData{Active: SectionGames}))
	if !regexp.MustCompile(`id="shell-status"[^>]*hx-get="/shell/status"[^>]*hx-trigger="load`).MatchString(html) {
		t.Errorf("nil Status must lazy-load counts from /shell/status:\n%s", html)
	}
	if strings.Contains(html, `class="badge badge-sm badge-error"`) {
		t.Errorf("no badges expected before status loads:\n%s", html)
	}
	for _, s := range []string{"games", "activity", "servers", "backups", "workshop"} {
		if !strings.Contains(html, `id="nav-badge-`+s+`"`) {
			t.Errorf("missing badge slot for %s", s)
		}
	}
	if !strings.Contains(html, `hx-get="/shell/search"`) || !strings.Contains(html, `id="jump-results"`) {
		t.Errorf("jump search box missing:\n%s", html)
	}
}

func TestWorkspaceLayout_CountsLinkToFilteredTree(t *testing.T) {
	html := renderComponent(t, WorkspaceLayout(WorkspaceData{
		Active: SectionGames,
		Status: &ShellStatus{RunningDeployments: 3, CrashedDeployments: 1},
	}))
	if strings.Contains(html, `hx-get="/shell/status"`) {
		t.Error("inline Status must not also lazy-load")
	}
	running := regexp.MustCompile(`<a href="/games\?filter=running"[^>]*data-count="running">[\s\S]*?3 running`)
	crashed := regexp.MustCompile(`<a href="/games\?filter=attention"[^>]*data-count="crashed">[\s\S]*?1 crashed`)
	if !running.MatchString(html) || !crashed.MatchString(html) {
		t.Errorf("counts must link to the filtered Games tree:\n%s", html)
	}
}

func TestSectionBadge_RulesAndAdminOnlyServers(t *testing.T) {
	st := &ShellStatus{CrashedDeployments: 2, CrashedSessions: 3, FailedBackupRuns: 4, OfflineHosts: 5}
	badge := regexp.MustCompile(`<span class="badge badge-sm badge-error"[^>]*>(\d+)</span>`)
	want := map[WorkspaceSection]string{SectionGames: "2", SectionActivity: "3", SectionBackups: "4", SectionServers: "", SectionWorkshop: ""}
	for section, n := range want {
		m := badge.FindStringSubmatch(renderComponent(t, SectionBadge(section, st, false)))
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != n {
			t.Errorf("%s badge = %q, want %q (non-Admin)", section, got, n)
		}
	}
	st.ShowServers = true
	if m := badge.FindStringSubmatch(renderComponent(t, SectionBadge(SectionServers, st, false))); m == nil || m[1] != "5" {
		t.Errorf("Admin Servers badge = %v, want 5", m)
	}
	if html := renderComponent(t, SectionBadge(SectionGames, st, true)); !strings.Contains(html, `hx-swap-oob="true"`) {
		t.Errorf("oob badge must carry hx-swap-oob: %s", html)
	}
}

func TestJumpResults_EmptyQueryAndNoMatches(t *testing.T) {
	if html := strings.TrimSpace(renderComponent(t, JumpResults("", nil))); html != "" {
		t.Errorf("empty query must render nothing, got %q", html)
	}
	if html := renderComponent(t, JumpResults("zzz", nil)); !strings.Contains(html, "No matches") {
		t.Errorf("no-match message missing: %s", html)
	}
}

// Both page chromes mount the theme switcher (OLED included) and the user
// menu, and no script they emit reloads the page on a theme change.
func TestLayouts_NoLocationReloadInEmittedScripts(t *testing.T) {
	meta := PageMeta{Title: "t", User: &htmxauth.UserInfo{Name: "Ada"}}
	layouts := map[string]templ.Component{
		"workspace": WorkspaceLayout(WorkspaceData{Layout: meta, Active: SectionGames}),
		"auth":      AuthLayout(meta),
	}
	for name, c := range layouts {
		t.Run(name, func(t *testing.T) {
			html := renderComponent(t, c)
			if strings.Contains(html, "location.reload") {
				t.Errorf("%s layout emits location.reload", name)
			}
			for _, want := range []string{`value="oled"`, "Ada", `href="/auth/logout"`, `id="toast"`} {
				if !strings.Contains(html, want) {
					t.Errorf("%s layout missing %q", name, want)
				}
			}
		})
	}
}

// The auth layout is standalone chrome: no workspace sidebar or top-bar search.
func TestAuthLayout_HasNoWorkspaceChrome(t *testing.T) {
	html := renderComponent(t, AuthLayout(PageMeta{Title: "Link"}))
	for _, banned := range []string{`aria-label="Workspace"`, "jump-search-input", `id="shell-status"`} {
		if strings.Contains(html, banned) {
			t.Errorf("auth layout renders workspace chrome %q", banned)
		}
	}
}

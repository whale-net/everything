package components

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

func renderComponent(t *testing.T, c templ.Component) string {
	t.Helper()
	var buf strings.Builder
	if err := c.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render failed: %v", err)
	}
	return buf.String()
}

var activeLinkRe = regexp.MustCompile(`<a href="([^"]*)" class="menu-active" aria-current="page">([^<]*)</a>`)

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
				if !strings.Contains(html, ">"+string(other.section)+"</a>") {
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

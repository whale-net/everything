package pages

import (
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// Workshop workspace page: the tab strip, and each tab body's controls for
// the workshop mutation routes listed in ROUTES.md.

func TestParseWorkshopTab(t *testing.T) {
	cases := map[string]WorkshopTab{
		"":          WorkshopTabLibraries,
		"bogus":     WorkshopTabLibraries,
		"libraries": WorkshopTabLibraries,
		"installs":  WorkshopTabInstalls,
		"cache":     WorkshopTabCache,
	}
	for raw, want := range cases {
		if got := ParseWorkshopTab(raw); got != want {
			t.Errorf("ParseWorkshopTab(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestWorkshopTabPanel_TabStripMarksActiveTab(t *testing.T) {
	for _, tab := range workshopTabs {
		body := renderPage(t, WorkshopTabPanel(WorkshopWorkspaceData{Tab: tab}))
		if !strings.Contains(body, `id="`+WorkshopTabPanelID+`"`) {
			t.Errorf("tab %s: missing panel swap target, got: %s", tab, body)
		}
		for _, other := range workshopTabs {
			if !strings.Contains(body, `hx-get="/workshop?tab=`+string(other)+`"`) {
				t.Errorf("tab %s: missing htmx link to tab %s, got: %s", tab, other, body)
			}
		}
		if !strings.Contains(body, `data-workshop-tab="`+string(tab)+`"`) {
			t.Errorf("tab %s: expected that tab's body to render, got: %s", tab, body)
		}
		if strings.Count(body, `aria-selected="true"`) != 1 {
			t.Errorf("tab %s: expected exactly one selected tab, got: %s", tab, body)
		}
	}
}

func workshopInstallsFixture() WorkshopWorkspaceData {
	return WorkshopWorkspaceData{
		Tab: WorkshopTabInstalls,
		Installs: WorkshopInstallsTabData{
			AddonNames: map[int64]string{10: "Essential Map"},
			Deployments: []WorkshopDeploymentInstalls{{
				Deployment: &manmanpb.ServerGameConfig{ServerGameConfigId: 7, GameConfigId: 3, ServerId: 1},
				ConfigName: "Vanilla",
				GameName:   "Example Game",
				ServerName: "host-a",
				Installations: []*manmanpb.WorkshopInstallation{
					{InstallationId: 100, AddonId: 10, Status: "installed", InstallationPath: "/data/maps/x"},
					{InstallationId: 101, AddonId: 12, Status: "failed", ErrorMessage: "steamcmd timed out"},
					{InstallationId: 102, AddonId: 10, Status: "downloading", ProgressPercent: 40},
				},
				InstallableAddons: []*manmanpb.WorkshopAddon{{AddonId: 11, Name: "Extra Map"}},
			}},
		},
	}
}

func TestWorkshopInstallsTab_RendersDeploymentInstalls(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(workshopInstallsFixture()))

	for _, want := range []string{
		"Vanilla", "host-a", "Example Game",
		"Essential Map", "Addon #12", // unknown addon id falls back
		"steamcmd timed out", "40%", "/data/maps/x",
		"1 failed", "1 installing", "1 installed",
		`href="/deployments/7"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Installs tab, got: %s", want, body)
		}
	}
	// The panel reloads itself after an install/remove/reset round trip.
	if !strings.Contains(body, `hx-trigger="workshopInstallsChanged from:body"`) {
		t.Errorf("expected the Installs panel to reload on workshopInstallsChanged, got: %s", body)
	}
}

func TestWorkshopInstallsTab_ControlsForEachInstallMutation(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(workshopInstallsFixture()))

	for _, route := range []string{"/workshop/install", "/workshop/remove", "/workshop/reset"} {
		if !strings.Contains(body, `hx-post="`+route+`"`) {
			t.Errorf("expected a control posting to %s, got: %s", route, body)
		}
	}
	// Install offers only not-yet-installed addons and targets the deployment.
	if !strings.Contains(body, `<option value="11">Extra Map</option>`) {
		t.Errorf("expected installable addon option, got: %s", body)
	}
	if !strings.Contains(body, `name="deployment_id" value="7"`) {
		t.Errorf("expected forms to carry the deployment id, got: %s", body)
	}
	// Results swap the tab panel in place rather than reloading blindly.
	if strings.Contains(body, `hx-swap="none"`) || strings.Count(body, `hx-target="#workshop-tab-panel" hx-swap="outerHTML" class=`) < 1 {
		t.Errorf("expected install controls to swap the tab panel in place, got: %s", body)
	}
	// Retry (reset) only for the failed installation.
	if n := strings.Count(body, `hx-post="/workshop/reset"`); n != 1 {
		t.Errorf("expected exactly one Retry control (one failed install), got %d", n)
	}
	if n := strings.Count(body, `hx-post="/workshop/remove"`); n != 3 {
		t.Errorf("expected one Remove control per installation (3), got %d", n)
	}
}

func TestWorkshopInstallsTab_EmptyState(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(WorkshopWorkspaceData{Tab: WorkshopTabInstalls}))
	if !strings.Contains(body, "No deployments yet") {
		t.Errorf("expected empty state, got: %s", body)
	}
}

func TestWorkshopCacheTab_PickerAndVerifyEvictControls(t *testing.T) {
	data := WorkshopWorkspaceData{
		Tab: WorkshopTabCache,
		Cache: WorkshopCacheTabData{
			Addons: []*manmanpb.WorkshopAddon{
				{AddonId: 10, Name: "Essential Map"},
				{AddonId: 11, Name: "Extra Map"},
			},
			SelectedAddonID: 11,
			Entries: []*manmanpb.WorkshopCacheEntry{
				{CacheEntryId: 900, ContentVersion: "sha-abc", SizeBytes: 2048},
			},
		},
	}
	body := renderPage(t, WorkshopTabPanel(data))

	if !strings.Contains(body, `<option value="11" selected>Extra Map</option>`) {
		t.Errorf("expected the selected addon preselected in the picker, got: %s", body)
	}
	if !strings.Contains(body, `name="tab" value="cache"`) {
		t.Errorf("expected the picker to keep the cache tab, got: %s", body)
	}
	for _, route := range []string{"/workshop/cache/verify", "/workshop/cache/evict"} {
		if !strings.Contains(body, `hx-post="`+route+`"`) {
			t.Errorf("expected a control posting to %s, got: %s", route, body)
		}
	}
	if !strings.Contains(body, `name="cache_entry_id" value="900"`) || !strings.Contains(body, "sha-abc") {
		t.Errorf("expected the cache entry row, got: %s", body)
	}
}

func TestWorkshopCacheTab_NoAddonPicked(t *testing.T) {
	data := WorkshopWorkspaceData{
		Tab:   WorkshopTabCache,
		Cache: WorkshopCacheTabData{Addons: []*manmanpb.WorkshopAddon{{AddonId: 10, Name: "Essential Map"}}},
	}
	body := renderPage(t, WorkshopTabPanel(data))
	if !strings.Contains(body, "Pick an addon to see") {
		t.Errorf("expected pick-an-addon prompt, got: %s", body)
	}
	if strings.Contains(body, `hx-post="/workshop/cache/verify"`) {
		t.Errorf("no entries table expected before an addon is picked, got: %s", body)
	}
}

func TestWorkshopCacheTab_NoAddons(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(WorkshopWorkspaceData{Tab: WorkshopTabCache}))
	if !strings.Contains(body, "nothing is cached") {
		t.Errorf("expected empty state, got: %s", body)
	}
}

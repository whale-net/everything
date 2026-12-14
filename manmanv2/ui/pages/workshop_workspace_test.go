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

func workshopLibrariesFixture() WorkshopWorkspaceData {
	qol := &manmanpb.WorkshopLibrary{LibraryId: 1, GameId: 1, Name: "QoL Plugins"}
	ui := &manmanpb.WorkshopLibrary{LibraryId: 2, GameId: 1, Name: "UI tweaks"}
	building := &manmanpb.WorkshopLibrary{LibraryId: 3, GameId: 1, Name: "Building"}
	return WorkshopWorkspaceData{
		Tab: WorkshopTabLibraries,
		Libraries: WorkshopPageData{
			Games:  []*manmanpb.Game{{GameId: 1, Name: "Valheim"}},
			GameID: 1,
			Tree: []WorkshopLibraryNode{
				{Library: qol, AddonCount: 2, Children: []WorkshopLibraryNode{{Library: ui, AddonCount: 1}}},
				{Library: building},
			},
			Selected: &WorkshopLibraryView{
				Library: qol,
				Addons: []WorkshopAddonRow{
					{Addon: &manmanpb.WorkshopAddon{AddonId: 11, Name: "BetterUI", FileSizeBytes: 184320}, Installed: 3},
					{Addon: &manmanpb.WorkshopAddon{AddonId: 12, Name: "Craft", IsDeprecated: true}, Installed: 2, Installing: 1},
				},
				Includes:    []*manmanpb.WorkshopLibrary{ui},
				Includable:  []*manmanpb.WorkshopLibrary{building},
				Attached:    []WorkshopConfigRef{{GameID: 1, ConfigID: 11, Name: "vanilla"}, {GameID: 1, ConfigID: 12, Name: "modded-plus"}},
				Deployments: 3,
			},
			Presets: []*manmanpb.GameAddonPathPreset{{PresetId: 5, Name: "Mods", InstallationPath: "/mods"}},
		},
	}
}

// formsPosting returns each <form> in body that posts to route.
func formsPosting(body, route string) []string {
	var out []string
	for _, chunk := range strings.Split(body, "<form")[1:] {
		form := chunk[:strings.Index(chunk, "</form>")]
		if strings.Contains(form, `hx-post="`+route+`"`) {
			out = append(out, form)
		}
	}
	return out
}

// Every mutation on the Libraries tab is an htmx post that shows the
// pending spinner and swaps the tab panel back (never a full page).
func TestWorkshopLibrariesTab_MutationsShowPendingAndSwapInPlace(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(workshopLibrariesFixture()))
	if !strings.Contains(body, `id="`+WorkshopPendingID+`"`) {
		t.Fatalf("expected the pending indicator, got: %s", body)
	}
	for _, route := range []string{
		"/workshop/create-library", "/workshop/update-library", "/workshop/delete-library",
		"/workshop/remove-addon-from-library", "/workshop/add-library-reference", "/workshop/remove-library-reference",
		"/workshop/bulk-add-collection", "/workshop/batch-create-addons",
	} {
		forms := formsPosting(body, route)
		if len(forms) == 0 {
			t.Errorf("no htmx form posts to %s", route)
		}
		for _, f := range forms {
			for _, want := range []string{`hx-target="#` + WorkshopTabPanelID + `"`, `hx-swap="outerHTML"`, `hx-indicator="#` + WorkshopPendingID + `"`} {
				if !strings.Contains(f, want) {
					t.Errorf("%s form missing %s: %s", route, want, f)
				}
			}
		}
	}
	// Destructive edits confirm first.
	for _, route := range []string{"/workshop/delete-library", "/workshop/remove-addon-from-library"} {
		for _, f := range formsPosting(body, route) {
			if !strings.Contains(f, "hx-confirm=") {
				t.Errorf("%s should confirm first: %s", route, f)
			}
		}
	}
}

// "Installed N of M" is toned by state, and the deprecated addon is badged.
func TestWorkshopLibrariesTab_InstalledBadges(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(workshopLibrariesFixture()))
	for _, want := range []string{
		`badge badge-sm badge-soft badge-success">3 of 3<`,
		`badge badge-sm badge-soft badge-warning">2 of 3<`, ">installing<",
		">Deprecated<", ">180 KB<",
		"QoL Plugins", "2 addons, includes UI tweaks",
		"Added addons install on every deployment of vanilla and modded-plus.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q, got: %s", want, body)
		}
	}
}

// The Add addons card opens on the tab the last action used.
func TestWorkshopLibrariesTab_AddTabsOpenOnRequestedTab(t *testing.T) {
	for _, tab := range []string{WorkshopAddSearch, WorkshopAddCollection, WorkshopAddIDs} {
		data := workshopLibrariesFixture()
		data.Libraries.Add.Tab = tab
		body := renderPage(t, WorkshopTabPanel(data))
		for _, other := range []string{WorkshopAddSearch, WorkshopAddCollection, WorkshopAddIDs} {
			at := strings.Index(body, `data-workshop-add-panel="`+other+`"`)
			panel := body[strings.LastIndex(body[:at], "<div"):]
			panel = panel[:strings.Index(panel, ">")]
			hidden := strings.Contains(panel, "display: none")
			if hidden == (other == tab) {
				t.Errorf("open tab %s: panel %s hidden=%v: %s", tab, other, hidden, panel)
			}
		}
		at := strings.Index(body, `data-workshop-add-tab="`+tab+`"`)
		button := body[strings.LastIndex(body[:at], "<button"):at]
		if !strings.Contains(button, `class="tab tab-active"`) {
			t.Errorf("expected the %s tab to start active, got: %s", tab, button)
		}
	}
	// The import forms offer the game's path presets.
	body := renderPage(t, WorkshopTabPanel(workshopLibrariesFixture()))
	if !strings.Contains(body, `<option value="5">Mods (/mods)</option>`) {
		t.Errorf("expected the preset option, got: %s", body)
	}
}

// An import's outcome shows above the tabs with a link to its results.
func TestWorkshopLibrariesTab_BatchResult(t *testing.T) {
	data := workshopLibrariesFixture()
	data.Libraries.Add.LastBatch = &WorkshopBatchResult{BatchJobID: 9, Total: 3, Succeeded: 2, Failed: 1,
		Failures: []*manmanpb.BatchItemResult{{RawInput: "bad-line", ErrorMessage: "not a workshop id"}}}
	body := renderPage(t, WorkshopTabPanel(data))
	for _, want := range []string{"Added 2 of 3; 1 failed.", "bad-line", "not a workshop id", `href="/workshop/batch-status?batch_job_id=9"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q, got: %s", want, body)
		}
	}
}

func TestWorkshopLibrariesTab_EmptyStates(t *testing.T) {
	body := renderPage(t, WorkshopTabPanel(WorkshopWorkspaceData{Tab: WorkshopTabLibraries}))
	if !strings.Contains(body, "No games yet") || strings.Contains(body, "New library") {
		t.Errorf("no games: expected the empty state and no New library, got: %s", body)
	}
	data := WorkshopWorkspaceData{Tab: WorkshopTabLibraries, Libraries: WorkshopPageData{
		Games: []*manmanpb.Game{{GameId: 1, Name: "Valheim"}}, GameID: 1,
	}}
	body = renderPage(t, WorkshopTabPanel(data))
	if !strings.Contains(body, "No libraries for Valheim yet") || strings.Count(body, ">New library<") != 1 {
		t.Errorf("no libraries: expected the empty state and New library, got: %s", body)
	}
	data.Libraries.UnresolvedConflictCount = 2
	body = renderPage(t, WorkshopTabPanel(data))
	if !strings.Contains(body, "2 library migration conflicts still to resolve") || !strings.Contains(body, `href="/workshop/conflicts"`) {
		t.Errorf("expected the conflicts banner, got: %s", body)
	}
}

func TestWorkshopSearchResults(t *testing.T) {
	body := renderPage(t, WorkshopSearchResults(WorkshopSearchResultsData{GameID: 1, LibraryID: 2, Query: "map",
		Addons: []*manmanpb.WorkshopAddon{{AddonId: 21, Name: "Better Map Pins", FileSizeBytes: 225280}, {AddonId: 22, Name: "Pins", IsCollection: true}}, More: true}))
	for _, want := range []string{"Better Map Pins", ">Collection<", `name="addon_id" value="21"`, `name="library_id" value="2"`, `name="add_tab" value="search"`, "More match"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q, got: %s", want, body)
		}
	}
	body = renderPage(t, WorkshopSearchResults(WorkshopSearchResultsData{Query: "zzz"}))
	if !strings.Contains(body, "No catalogued addon matches &#34;zzz&#34;") {
		t.Errorf("expected the no-match message, got: %s", body)
	}
}

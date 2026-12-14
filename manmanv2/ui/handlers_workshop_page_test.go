package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Workshop page handler: the Libraries tab's master/detail data (game
// selection, library tree, attachments, install counts), the other tabs,
// and that every workshop mutation route has a control.
//
// Mutation-tested by hand: counting "installed" as installing in
// buildWorkshopLibraryView turned TestHandleWorkshopPage_AttachedToAndInstalledCounts
// red, as did dropping hx-indicator from workshopMutationAttrs for
// TestWorkshopLibrariesTab_MutationsShowPendingAndSwapInPlace; reverting
// restored green.

// fakeWorkshopPageClient embeds the nil WorkshopServiceClient interface and
// overrides only the RPCs handleWorkshopPage's (and handleWorkshopLibrary's)
// call graphs reach: ListAddons, ListLibraries, ListBatchJobs, the
// per-library pair buildWorkshopLibraryPanels uses (GetLibraryAddons,
// GetChildLibraries), and ListLibraryMigrationConflicts (task #2368's
// UnresolvedConflictCount banner, reached by every handleWorkshopPage
// call). Any other call panics on the nil embedded interface, same pattern
// as handlers_workshop_bulk_test.go's fakeBulkWorkshopClient.
type fakeWorkshopPageClient struct {
	manmanpb.WorkshopServiceClient

	addons    []*manmanpb.WorkshopAddon
	libraries []*manmanpb.WorkshopLibrary
	jobs      []*manmanpb.WorkshopBatchJob

	// libraryAddons/childLibraries key by library_id, so
	// buildWorkshopLibraryPanels' per-library GetLibraryAddons/
	// GetChildLibraries calls can return different data per panel --
	// needed to exercise all four of workshopLibraryPanel's forms
	// (add/remove addon, add/remove reference) across the fixture's two
	// libraries (see buildFakeWorkshopPageData).
	libraryAddons  map[int64][]*manmanpb.WorkshopAddon
	childLibraries map[int64][]*manmanpb.WorkshopLibrary

	installations map[int64][]*manmanpb.WorkshopInstallation
	cacheEntries  map[int64][]*manmanpb.WorkshopCacheEntry

	// configLibraries keys the libraries attached to each config id.
	configLibraries map[int64][]*manmanpb.WorkshopLibrary
	conflicts       []*manmanpb.WorkshopLibraryMigrationConflict
}

func (f *fakeWorkshopPageClient) GetLibrary(ctx context.Context, in *manmanpb.GetLibraryRequest, opts ...grpc.CallOption) (*manmanpb.GetLibraryResponse, error) {
	for _, l := range f.libraries {
		if l.LibraryId == in.LibraryId {
			return &manmanpb.GetLibraryResponse{Library: l}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "library not found")
}

func (f *fakeWorkshopPageClient) ListGameConfigLibraries(ctx context.Context, in *manmanpb.ListGameConfigLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigLibrariesResponse, error) {
	return &manmanpb.ListGameConfigLibrariesResponse{Libraries: f.configLibraries[in.GetConfigId()]}, nil
}

func (f *fakeWorkshopPageClient) ListAddonPathPresets(ctx context.Context, in *manmanpb.ListAddonPathPresetsRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonPathPresetsResponse, error) {
	return &manmanpb.ListAddonPathPresetsResponse{}, nil
}

func (f *fakeWorkshopPageClient) ListAddons(ctx context.Context, in *manmanpb.ListAddonsRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonsResponse, error) {
	return &manmanpb.ListAddonsResponse{Addons: f.addons}, nil
}

func (f *fakeWorkshopPageClient) ListLibraries(ctx context.Context, in *manmanpb.ListLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.ListLibrariesResponse, error) {
	return &manmanpb.ListLibrariesResponse{Libraries: f.libraries}, nil
}

func (f *fakeWorkshopPageClient) ListBatchJobs(ctx context.Context, in *manmanpb.ListBatchJobsRequest, opts ...grpc.CallOption) (*manmanpb.ListBatchJobsResponse, error) {
	return &manmanpb.ListBatchJobsResponse{Jobs: f.jobs}, nil
}

func (f *fakeWorkshopPageClient) GetLibraryAddons(ctx context.Context, in *manmanpb.GetLibraryAddonsRequest, opts ...grpc.CallOption) (*manmanpb.GetLibraryAddonsResponse, error) {
	return &manmanpb.GetLibraryAddonsResponse{Addons: f.libraryAddons[in.LibraryId]}, nil
}

func (f *fakeWorkshopPageClient) GetChildLibraries(ctx context.Context, in *manmanpb.GetChildLibrariesRequest, opts ...grpc.CallOption) (*manmanpb.GetChildLibrariesResponse, error) {
	return &manmanpb.GetChildLibrariesResponse{Libraries: f.childLibraries[in.LibraryId]}, nil
}

func (f *fakeWorkshopPageClient) ListLibraryMigrationConflicts(ctx context.Context, in *manmanpb.ListLibraryMigrationConflictsRequest, opts ...grpc.CallOption) (*manmanpb.ListLibraryMigrationConflictsResponse, error) {
	return &manmanpb.ListLibraryMigrationConflictsResponse{Conflicts: f.conflicts}, nil
}

// fakeWorkshopPageAPIClient embeds the nil ManManAPIClient interface and
// overrides only ListGames and ListServers -- ListGames is fetched
// directly by both handlers, and ListServers is reached indirectly via
// buildTemplLayoutData, which every full-page render goes through.
type fakeWorkshopPageAPIClient struct {
	manmanpb.ManManAPIClient

	games       []*manmanpb.Game
	deployments []*manmanpb.ServerGameConfig
	configs     map[int64][]*manmanpb.GameConfig
}

func (f *fakeWorkshopPageAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	return &manmanpb.ListServerGameConfigsResponse{Configs: f.deployments}, nil
}

func (f *fakeWorkshopPageAPIClient) ListGameConfigs(ctx context.Context, in *manmanpb.ListGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigsResponse, error) {
	return &manmanpb.ListGameConfigsResponse{Configs: f.configs[in.GetGameId()]}, nil
}

func (f *fakeWorkshopPageAPIClient) ListGames(ctx context.Context, in *manmanpb.ListGamesRequest, opts ...grpc.CallOption) (*manmanpb.ListGamesResponse, error) {
	return &manmanpb.ListGamesResponse{Games: f.games}, nil
}

func (f *fakeWorkshopPageAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{}, nil
}

func newWorkshopPageTestApp(workshop *fakeWorkshopPageClient, api *fakeWorkshopPageAPIClient) *App {
	return &App{
		grpc: &ControlClient{api: api, workshop: workshop},
	}
}

// buildFakeWorkshopPageData fixtures one game with three libraries:
// Essential Maps (2) holds addon 10, includes Bonus Maps (3) and is attached
// to the Vanilla config, whose two deployments have addon 10 installed on
// one and failed on the other; Spare Maps (4) stands alone. Addon 11 is in
// no library, so it is what Search offers.
func buildFakeWorkshopPageData() (*fakeWorkshopPageClient, *fakeWorkshopPageAPIClient) {
	api := &fakeWorkshopPageAPIClient{
		games: []*manmanpb.Game{{GameId: 1, Name: "Example Game"}, {GameId: 5, Name: "Other Game"}},
		configs: map[int64][]*manmanpb.GameConfig{1: {
			{ConfigId: 3, GameId: 1, Name: "Vanilla"},
			{ConfigId: 4, GameId: 1, Name: "Hardcore"},
		}},
		deployments: []*manmanpb.ServerGameConfig{
			{ServerGameConfigId: 7, ServerId: 4, GameConfigId: 3},
			{ServerGameConfigId: 8, ServerId: 4, GameConfigId: 3},
		},
	}
	lib2 := &manmanpb.WorkshopLibrary{LibraryId: 2, GameId: 1, Name: "Essential Maps"}
	lib3 := &manmanpb.WorkshopLibrary{LibraryId: 3, GameId: 1, Name: "Bonus Maps"}
	lib4 := &manmanpb.WorkshopLibrary{LibraryId: 4, GameId: 1, Name: "Spare Maps"}
	addon10 := &manmanpb.WorkshopAddon{AddonId: 10, GameId: 1, Name: "Essential Map", FileSizeBytes: 4404019}
	addon11 := &manmanpb.WorkshopAddon{AddonId: 11, GameId: 1, Name: "Extra Map", WorkshopId: "3100488121"}
	workshop := &fakeWorkshopPageClient{
		addons:    []*manmanpb.WorkshopAddon{addon10, addon11},
		libraries: []*manmanpb.WorkshopLibrary{lib2, lib3, lib4},
		libraryAddons: map[int64][]*manmanpb.WorkshopAddon{
			2: {addon10},
		},
		childLibraries: map[int64][]*manmanpb.WorkshopLibrary{
			2: {lib3},
		},
		configLibraries: map[int64][]*manmanpb.WorkshopLibrary{
			3: {lib2},
		},
		installations: map[int64][]*manmanpb.WorkshopInstallation{
			7: {{InstallationId: 100, SgcId: 7, AddonId: 10, Status: "installed"}},
			8: {{InstallationId: 101, SgcId: 8, AddonId: 10, Status: "failed"}},
		},
	}
	return workshop, api
}

func renderWorkshopPageHTTP(t *testing.T, workshop *fakeWorkshopPageClient, api *fakeWorkshopPageAPIClient) (int, string) {
	t.Helper()
	app := newWorkshopPageTestApp(workshop, api)
	req := httptest.NewRequest(http.MethodGet, "/workshop", nil)
	w := httptest.NewRecorder()
	app.handleWorkshopPage(w, req)
	return w.Code, w.Body.String()
}

// --- 200 for an authed user (criterion 1) -----------------------------------

func TestHandleWorkshopPage_RendersOKForAuthedUser(t *testing.T) {
	workshop, api := buildFakeWorkshopPageData()
	code, body := renderWorkshopPageHTTP(t, workshop, api)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", code, http.StatusOK, body)
	}
	if !strings.Contains(body, "Essential Maps") {
		t.Errorf("expected the fetched library to appear in the rendered page, got: %s", body)
	}
}

// Unauthenticated/redirect behavior for "/workshop" is covered exhaustively
// by main_test.go's TestSetupRoutes_OnlyFivePublicRoutesReachableUnauthenticated
// route table (manmanv2RouteTable), which "/workshop" has been added to --
// that test exercises the real RequireAuthFunc/WithAccessToken session-check
// path this handler is registered behind (main.go's setupRoutes), rather
// than a stand-in reimplemented here.

// --- Libraries tab: master/detail ------------------------------------------

func renderLibrariesTab(t *testing.T, query string) string {
	t.Helper()
	workshop, api := buildFakeWorkshopPageData()
	code, body := renderWorkshopTab(t, workshop, api, query, true)
	if code != http.StatusOK {
		t.Fatalf("%s: status = %d; body: %s", query, code, body)
	}
	return body
}

// The game selector lists every game, the first library opens by default,
// and nested libraries render inside their parent's tree row.
func TestHandleWorkshopPage_LibrariesMasterDetail(t *testing.T) {
	body := renderLibrariesTab(t, "")
	for _, want := range []string{
		`<select name="game_id"`, `<option value="1" selected>Example Game</option>`, `<option value="5">Other Game</option>`,
		`data-tree-node="workshop-lib-2"`, `id="workshop-lib-2-children"`, `data-tree-node="workshop-lib-2-3"`,
		`data-tree-node="workshop-lib-4"`,
		`hx-get="/workshop?game_id=1&amp;library_id=4"`,
		`data-library-id="2"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q, got: %s", want, body)
		}
	}
	// Bonus Maps is nested, so it is not also a root row.
	if strings.Contains(body, `data-tree-node="workshop-lib-3"`) {
		t.Errorf("nested library must not also render as a root, got: %s", body)
	}
	// Exactly the selected library's rows carry aria-current.
	children := body[strings.Index(body, `data-tree-node="workshop-lib-2"`):]
	if !strings.Contains(children[:strings.Index(children, "</a>")], `aria-current="page"`) {
		t.Errorf("expected the open library's row to be current, got: %s", children)
	}

	body = renderLibrariesTab(t, "library_id=4")
	if !strings.Contains(body, `data-library-id="4"`) {
		t.Errorf("library_id=4 should open Spare Maps, got: %s", body)
	}
	if !strings.Contains(body, `<option value="1" selected>`) {
		t.Errorf("library_id alone should select its game, got: %s", body)
	}
}

// The selected library shows the configs it is attached to (linking to the
// config page), the ones it could attach to, and per addon "installed N of
// M" across the attached configs' deployments.
func TestHandleWorkshopPage_AttachedToAndInstalledCounts(t *testing.T) {
	body := renderLibrariesTab(t, "library_id=2")
	attached := body[strings.Index(body, "data-workshop-attached"):]
	attached = attached[:strings.Index(attached, "data-workshop-includes")]
	for _, want := range []string{
		"Attached to", `href="/games/1/configs/3"`, ">Vanilla</a>",
		"Attach to a config", `href="/games/1/configs/4"`, ">Hardcore</a>",
	} {
		if !strings.Contains(attached, want) {
			t.Errorf("expected %q in the attached-to row, got: %s", want, attached)
		}
	}
	row := body[strings.Index(body, `data-addon-id="10"`):]
	row = row[:strings.Index(row, "</tr>")]
	for _, want := range []string{"Essential Map", "4.2 MB", "badge-error", "1 of 2", "1 failed", `href="/workshop?tab=installs&amp;game_id=1"`} {
		if !strings.Contains(row, want) {
			t.Errorf("expected %q in the addon row, got: %s", want, row)
		}
	}
	// The game's one failed install badges the Installs tab.
	if !strings.Contains(body, `data-workshop-failed-installs>1 failed</span>`) {
		t.Errorf("expected the Installs tab failed badge, got: %s", body)
	}
}

// A library attached to no config says nothing installs it.
func TestHandleWorkshopPage_UnattachedLibrary(t *testing.T) {
	body := renderLibrariesTab(t, "library_id=4")
	if !strings.Contains(body, "Not attached to a config") {
		t.Errorf("expected the unattached note, got: %s", body)
	}
}

// One New library action, creating in the selected game.
func TestHandleWorkshopPage_SingleNewLibraryAction(t *testing.T) {
	body := renderLibrariesTab(t, "")
	if n := strings.Count(body, ">New library<"); n != 1 {
		t.Errorf("expected exactly one New library action, got %d: %s", n, body)
	}
	form := body[strings.Index(body, `hx-post="/workshop/create-library"`):]
	form = form[:strings.Index(form, "</form>")]
	if !strings.Contains(form, `name="game_id" value="1"`) {
		t.Errorf("expected New library to create in the selected game, got: %s", form)
	}
}

// Add addons offers Search, Collection and Paste IDs; Search lists the
// game's addons not yet in the library.
func TestHandleWorkshopPage_AddAddonsTabs(t *testing.T) {
	body := renderLibrariesTab(t, "library_id=2")
	for _, want := range []string{
		`data-workshop-add-tab="search"`, `data-workshop-add-tab="collection"`, `data-workshop-add-tab="ids"`,
		`hx-get="/workshop/search"`, `action="/workshop/bulk-add-collection"`, `action="/workshop/batch-create-addons"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Add addons, got: %s", want, body)
		}
	}
	results := body[strings.Index(body, `id="workshop-search-results"`):]
	results = results[:strings.Index(results, "data-workshop-add-panel=\"collection\"")]
	if !strings.Contains(results, "Extra Map") || strings.Contains(results, "Essential Map") {
		t.Errorf("Search should offer only addons not in the library, got: %s", results)
	}
}

// --- Library management reachable from the page (criterion 3) --------------

func TestHandleWorkshopPage_ExposesLibraryManagementControls(t *testing.T) {
	workshop, api := buildFakeWorkshopPageData()
	code, body := renderWorkshopPageHTTP(t, workshop, api)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", code, http.StatusOK, body)
	}

	for _, action := range []string{
		"/workshop/create-library",
		"/workshop/update-library",
		"/workshop/delete-library",
		"/workshop/add-addon-to-library",
		"/workshop/remove-addon-from-library",
		"/workshop/add-library-reference",
		"/workshop/remove-library-reference",
	} {
		if !strings.Contains(body, `action="`+action+`"`) {
			t.Errorf("expected a form targeting %s, got: %s", action, body)
		}
	}
}

// --- NFR2: no "SGC"/"server game config" terminology (criterion 4) ---------
//
// Same assertion shape as handlers_games_test.go's
// TestHandleGames_FR2_NoSGCTerminology (M5's precedent for this check).
func TestHandleWorkshopPage_NoSGCTerminology(t *testing.T) {
	workshop, api := buildFakeWorkshopPageData()
	code, body := renderWorkshopPageHTTP(t, workshop, api)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", code, http.StatusOK, body)
	}

	lower := strings.ToLower(body)
	if strings.Contains(lower, "sgc") {
		t.Errorf("rendered Workshop page contains %q (NFR2 forbids SGC terminology in display text)", "sgc")
	}
	if strings.Contains(lower, "server game config") {
		t.Errorf("rendered Workshop page contains %q (NFR2 forbids raw entity terminology in display text)", "server game config")
	}
}

// Note: "/workshop/library" retired to a redirect onto "/workshop" by task
// #2372 (M6 navigation/disposition, FR16) -- see handlers_redirects_test.go
// for that coverage. The NFR6 "still works" guard this file previously
// carried (TestHandleWorkshopLibrary_StillRendersOK) no longer applies now
// that this task deliberately changed that behavior.

// --- Installs and Host cache tabs --------------------------------------------

func (f *fakeWorkshopPageClient) ListInstallations(ctx context.Context, in *manmanpb.ListInstallationsRequest, opts ...grpc.CallOption) (*manmanpb.ListInstallationsResponse, error) {
	return &manmanpb.ListInstallationsResponse{Installations: f.installations[in.GetSgcId()]}, nil
}

func (f *fakeWorkshopPageClient) ListAddonCacheEntries(ctx context.Context, in *manmanpb.ListAddonCacheEntriesRequest, opts ...grpc.CallOption) (*manmanpb.ListAddonCacheEntriesResponse, error) {
	return &manmanpb.ListAddonCacheEntriesResponse{Entries: f.cacheEntries[in.GetAddonId()]}, nil
}

// fakeWorkshopTabsAPIClient adds the server listing the Installs tab reads.
type fakeWorkshopTabsAPIClient struct {
	fakeWorkshopPageAPIClient
	servers []*manmanpb.Server
}

func (f *fakeWorkshopTabsAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{Servers: f.servers}, nil
}

func renderWorkshopTab(t *testing.T, workshop *fakeWorkshopPageClient, api manmanpb.ManManAPIClient, query string, hxPanel bool) (int, string) {
	t.Helper()
	app := &App{grpc: &ControlClient{api: api, workshop: workshop}}
	req := httptest.NewRequest(http.MethodGet, "/workshop?"+query, nil)
	if hxPanel {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "workshop-tab-panel")
	}
	w := httptest.NewRecorder()
	app.handleWorkshopPage(w, req)
	return w.Code, w.Body.String()
}

func buildWorkshopTabsFixture() (*fakeWorkshopPageClient, *fakeWorkshopTabsAPIClient) {
	workshop, base := buildFakeWorkshopPageData()
	workshop.installations = map[int64][]*manmanpb.WorkshopInstallation{
		7: {{InstallationId: 100, SgcId: 7, AddonId: 10, Status: "failed", ErrorMessage: "steamcmd timed out"}},
	}
	workshop.cacheEntries = map[int64][]*manmanpb.WorkshopCacheEntry{
		11: {{CacheEntryId: 900, ContentVersion: "sha-abc"}},
	}
	base.deployments = []*manmanpb.ServerGameConfig{{ServerGameConfigId: 7, ServerId: 4, GameConfigId: 3}}
	api := &fakeWorkshopTabsAPIClient{
		fakeWorkshopPageAPIClient: *base,
		servers:                   []*manmanpb.Server{{ServerId: 4, Name: "host-a"}},
	}
	return workshop, api
}

func TestHandleWorkshopPage_InstallsTab(t *testing.T) {
	workshop, api := buildWorkshopTabsFixture()
	code, body := renderWorkshopTab(t, workshop, api, "tab=installs", false)
	if code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", code, body)
	}
	for _, want := range []string{
		`data-workshop-tab="installs"`, "Vanilla", "host-a", "Example Game",
		"Essential Map", "steamcmd timed out",
		`hx-post="/workshop/install"`, `hx-post="/workshop/remove"`, `hx-post="/workshop/reset"`,
		// addon 10 is installed, so only addon 11 is offered.
		`<option value="11">Extra Map</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Installs tab, got: %s", want, body)
		}
	}
	if strings.Contains(body, `<option value="10">`) {
		t.Errorf("already-installed addon must not be offered for install, got: %s", body)
	}
}

func (f *fakeWorkshopPageAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	for _, cfgs := range f.configs {
		for _, c := range cfgs {
			if c.ConfigId == in.GetConfigId() {
				return &manmanpb.GetGameConfigResponse{Config: c}, nil
			}
		}
	}
	return nil, status.Error(codes.NotFound, "config not found")
}

// workshopInstallsSpread adds a healthy deployment 9 of Hardcore (config 4,
// listed first) and a Bonus Maps addon installed directly through the
// nested library on deployment 7.
func workshopInstallsSpread() (*fakeWorkshopPageClient, *fakeWorkshopTabsAPIClient) {
	workshop, api := buildWorkshopTabsFixture()
	addon12 := &manmanpb.WorkshopAddon{AddonId: 12, GameId: 1, Name: "Bonus Map"}
	workshop.addons = append(workshop.addons, addon12)
	workshop.libraryAddons[3] = []*manmanpb.WorkshopAddon{addon12}
	workshop.installations[7] = append(workshop.installations[7], &manmanpb.WorkshopInstallation{InstallationId: 103, SgcId: 7, AddonId: 12, Status: "installed"})
	workshop.installations[9] = []*manmanpb.WorkshopInstallation{{InstallationId: 104, SgcId: 9, AddonId: 11, Status: "installed"}}
	api.deployments = []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 9, ServerId: 4, GameConfigId: 4},
		{ServerGameConfigId: 7, ServerId: 4, GameConfigId: 3},
	}
	return workshop, api
}

// The Installs tab shows the first game's deployments with failed ones
// first, names each addon's library (nested ones included) or Direct
// install, and fills the tab's failed badge.
func TestHandleWorkshopPage_InstallsTabSourcesOrderAndFailedBadge(t *testing.T) {
	workshop, api := workshopInstallsSpread()
	code, body := renderWorkshopTab(t, workshop, api, "tab=installs", true)
	if code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", code, body)
	}
	if !strings.Contains(body, `data-workshop-failed-installs>1 failed</span>`) {
		t.Errorf("expected the Installs tab's failed badge, got: %s", body)
	}
	if i, j := strings.Index(body, `data-deployment-id="7"`), strings.Index(body, `data-deployment-id="9"`); i < 0 || j < 0 || i > j {
		t.Errorf("expected the failed deployment 7 before healthy 9, got: %s", body)
	}
	for _, want := range []string{
		`library_id=2" class="badge badge-sm badge-soft badge-primary">Essential Maps</a>`,
		`library_id=3" class="badge badge-sm badge-soft badge-primary">Bonus Maps</a>`,
		">Direct install</span>", // addon 11 on Hardcore, which has no library
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in From column, got: %s", want, body)
		}
	}
}

// game_id picks the game; deployment_id picks its game and opens it.
func TestHandleWorkshopPage_InstallsTabGameSelection(t *testing.T) {
	workshop, api := workshopInstallsSpread()
	_, body := renderWorkshopTab(t, workshop, api, "tab=installs&game_id=5", true)
	if !strings.Contains(body, `<option value="5" selected>Other Game</option>`) || strings.Contains(body, "data-deployment-id=") {
		t.Errorf("game 5 has no deployments; expected it selected and empty, got: %s", body)
	}
	if strings.Contains(body, "data-workshop-failed-installs") {
		t.Errorf("game 5 has no failed installs; expected no badge, got: %s", body)
	}

	api.games = []*manmanpb.Game{{GameId: 5, Name: "Other Game"}, {GameId: 1, Name: "Example Game"}}
	_, body = renderWorkshopTab(t, workshop, api, "tab=installs&deployment_id=9", true)
	if !strings.Contains(body, `<option value="1" selected>Example Game</option>`) {
		t.Errorf("deployment 9 is Example Game's; expected it selected, got: %s", body)
	}
	start := strings.Index(body, `data-deployment-id="9"`)
	if start < 0 || strings.Contains(body[start:], "data-collapsed") {
		t.Errorf("the linked deployment must open, got: %s", body)
	}
}

// The deployment rail's Mods row counts the deployment's installs and links
// to it on the Installs tab; without a workshop client the row is hidden.
func TestDeploymentRailMods(t *testing.T) {
	workshop, api := workshopInstallsSpread()
	workshop.installations[7] = append(workshop.installations[7], &manmanpb.WorkshopInstallation{InstallationId: 105, SgcId: 7, AddonId: 11, Status: "downloading"})
	app := &App{grpc: &ControlClient{api: api, workshop: workshop}}
	mods := app.deploymentRailMods(context.Background(), 1, 7)
	if mods == nil {
		t.Fatal("expected Mods for deployment 7")
	}
	if mods.Installed != 1 || mods.Failed != 1 || mods.Installing != 1 {
		t.Errorf("Mods = %+v, want 1 installed, 1 failed, 1 installing", *mods)
	}
	if mods.URL != "/workshop?tab=installs&game_id=1&deployment_id=7" {
		t.Errorf("Mods URL = %q", mods.URL)
	}
	if got := (&App{grpc: &ControlClient{api: api}}).deploymentRailMods(context.Background(), 1, 7); got != nil {
		t.Errorf("expected no Mods row without a workshop client, got %+v", *got)
	}
}

func TestHandleWorkshopPage_CacheTab(t *testing.T) {
	workshop, api := buildWorkshopTabsFixture()
	code, body := renderWorkshopTab(t, workshop, api, "tab=cache&addon_id=11", false)
	if code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", code, body)
	}
	for _, want := range []string{
		`data-workshop-tab="cache"`, "sha-abc",
		`hx-post="/workshop/cache/verify"`, `hx-post="/workshop/cache/evict"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in Cache tab, got: %s", want, body)
		}
	}
}

// An htmx tab switch gets only the panel fragment, not the full layout.
func TestHandleWorkshopPage_HXTabSwitchReturnsPanelOnly(t *testing.T) {
	workshop, api := buildWorkshopTabsFixture()
	for _, q := range []string{"tab=libraries", "tab=installs", "tab=cache"} {
		code, body := renderWorkshopTab(t, workshop, api, q, true)
		if code != http.StatusOK {
			t.Fatalf("%s: status = %d; body: %s", q, code, body)
		}
		if !strings.HasPrefix(strings.TrimSpace(body), `<div id="workshop-tab-panel"`) {
			t.Errorf("%s: expected only the tab panel fragment, got: %s", q, body)
		}
		if strings.Contains(body, "<html") {
			t.Errorf("%s: fragment must not include the page layout", q)
		}
	}
}

// Every workshop mutation route in ROUTES.md that the page itself hosts is
// reachable from one of its tabs. Addon edits live on the addon page and
// conflicts/resolve on /workshop/conflicts; fetch-metadata and create-addon
// are retired.
func TestHandleWorkshopPage_EveryTabMutationRouteHasAControl(t *testing.T) {
	workshop, api := buildWorkshopTabsFixture()
	var all strings.Builder
	for _, q := range []string{"tab=libraries", "tab=installs", "tab=cache&addon_id=11"} {
		_, body := renderWorkshopTab(t, workshop, api, q, true)
		all.WriteString(body)
	}
	body := all.String()
	for _, route := range []string{
		"/workshop/create-library", "/workshop/update-library", "/workshop/delete-library",
		"/workshop/add-addon-to-library", "/workshop/remove-addon-from-library",
		"/workshop/add-library-reference", "/workshop/remove-library-reference",
		"/workshop/bulk-add-collection", "/workshop/batch-create-addons",
		"/workshop/install", "/workshop/remove", "/workshop/reset",
		"/workshop/cache/verify", "/workshop/cache/evict",
	} {
		if !strings.Contains(body, `action="`+route+`"`) && !strings.Contains(body, `hx-post="`+route+`"`) {
			t.Errorf("no control posts to %s", route)
		}
	}
}

package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleWorkshopPage renders "/workshop" in the workspace shell with the
// tab named by ?tab= (Libraries, Installs, Host cache). A request
// targeting the tab panel gets only the panel fragment back.
func (app *App) handleWorkshopPage(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	ctx := r.Context()
	tab := pages.ParseWorkshopTab(r.URL.Query().Get("tab"))

	data := pages.WorkshopWorkspaceData{Tab: tab}
	var err error
	switch tab {
	case pages.WorkshopTabInstalls:
		data.Installs, err = app.loadWorkshopInstallsTab(ctx, workshopInstallsSelectionFrom(r))
		data.FailedInstalls = data.Installs.FailedCount()
	case pages.WorkshopTabCache:
		data.Cache, err = app.loadWorkshopCacheTab(ctx, r.URL.Query().Get("addon_id"))
	default:
		data.Libraries, data.FailedInstalls, err = app.loadWorkshopLibrariesTab(ctx, workshopSelectionFrom(r))
	}
	if err != nil {
		log.Printf("Error loading workshop %s tab: %v", tab, err)
		http.Error(w, "Failed to load workshop", http.StatusInternalServerError)
		return
	}

	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == pages.WorkshopTabPanelID {
		w.Header().Set("Content-Type", "text/html")
		if err := pages.WorkshopTabPanel(data).Render(ctx, w); err != nil {
			log.Printf("Error rendering workshop tab panel: %v", err)
		}
		return
	}

	layoutData, err := app.buildTemplLayoutData(r, "Workshop", "Workshop", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{Layout: layoutData, Active: components.SectionWorkshop}

	if err := RenderTempl(w, r, "Workshop", pages.WorkshopWorkspacePage(data)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// workshopSelection is which game, library and Add addons tab the
// Libraries tab opens on, plus the outcome of an import just run.
type workshopSelection struct {
	GameID    int64
	LibraryID int64
	AddTab    string
	LastBatch *pages.WorkshopBatchResult
}

// workshopSelectionFrom reads game_id, library_id and add_tab from the query
// or posted form.
func workshopSelectionFrom(r *http.Request) workshopSelection {
	gameID, _ := strconv.ParseInt(r.FormValue("game_id"), 10, 64)
	libraryID, _ := strconv.ParseInt(r.FormValue("library_id"), 10, 64)
	return workshopSelection{GameID: gameID, LibraryID: libraryID, AddTab: r.FormValue("add_tab")}
}

// workshopSearchLimit caps the Search tab's result list.
const workshopSearchLimit = 8

// loadWorkshopLibrariesTab loads the selected game's library tree and the
// selected library (default: the first) with its attachments and install
// counts. It also returns the game's failed installs for the Installs tab
// badge.
func (app *App) loadWorkshopLibrariesTab(ctx context.Context, sel workshopSelection) (pages.WorkshopPageData, int, error) {
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		return pages.WorkshopPageData{}, 0, fmt.Errorf("list games: %w", err)
	}
	data := pages.WorkshopPageData{
		Games: games,
		Now:   time.Now(),
		Add:   pages.WorkshopAddState{Tab: sel.AddTab, LastBatch: sel.LastBatch},
	}
	if len(games) == 0 {
		return data, 0, nil
	}

	gameID := sel.GameID
	if gameID == 0 && sel.LibraryID != 0 {
		if lib, err := app.grpc.GetLibrary(ctx, sel.LibraryID); err != nil {
			log.Printf("Error resolving game of library %d: %v", sel.LibraryID, err)
		} else {
			gameID = lib.GameId
		}
	}
	data.GameID = games[0].GameId
	for _, g := range games {
		if g.GameId == gameID {
			data.GameID = gameID
		}
	}

	// The banner only needs a count; a failure hides it rather than the page.
	if conflicts, err := app.grpc.ListLibraryMigrationConflicts(ctx); err != nil {
		log.Printf("Error listing library migration conflicts: %v", err)
	} else {
		data.UnresolvedConflictCount = len(conflicts)
	}

	libraries, err := app.grpc.ListLibraries(ctx, 200, 0, data.GameID)
	if err != nil {
		return pages.WorkshopPageData{}, 0, fmt.Errorf("list libraries: %w", err)
	}
	libAddons := make(map[int64][]*manmanpb.WorkshopAddon, len(libraries))
	children := make(map[int64][]*manmanpb.WorkshopLibrary, len(libraries))
	for _, lib := range libraries {
		addons, err := app.grpc.GetLibraryAddons(ctx, lib.LibraryId)
		if err != nil {
			log.Printf("Error fetching addons for library %d: %v", lib.LibraryId, err)
		}
		libAddons[lib.LibraryId] = addons
		kids, err := app.grpc.GetChildLibraries(ctx, lib.LibraryId)
		if err != nil {
			log.Printf("Error fetching child libraries for library %d: %v", lib.LibraryId, err)
		}
		children[lib.LibraryId] = kids
	}
	data.Tree = buildWorkshopLibraryTree(libraries, libAddons, children)

	var selected *manmanpb.WorkshopLibrary
	for _, lib := range libraries {
		if lib.LibraryId == sel.LibraryID {
			selected = lib
		}
	}
	if selected == nil && len(data.Tree) > 0 {
		selected = data.Tree[0].Library
	}

	configs, err := app.grpc.ListGameConfigs(ctx, data.GameID)
	if err != nil {
		log.Printf("Error listing configs for game %d: %v", data.GameID, err)
	}
	installs := app.loadWorkshopGameInstalls(ctx, configs)
	failed := 0
	for _, d := range installs {
		for _, inst := range d.installs {
			if inst.Status == "failed" {
				failed++
			}
		}
	}
	if selected == nil {
		return data, failed, nil
	}

	view := app.buildWorkshopLibraryView(ctx, selected, libraries, libAddons[selected.LibraryId], children[selected.LibraryId], configs, installs)
	data.Selected = &view

	if presets, err := app.grpc.ListAddonPathPresets(ctx, data.GameID); err != nil {
		log.Printf("Error listing path presets for game %d: %v", data.GameID, err)
	} else {
		data.Presets = presets
	}
	gameAddons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, data.GameID)
	if err != nil {
		log.Printf("Error listing addons for game %d: %v", data.GameID, err)
	}
	data.Add.Search = workshopSearchResults(data.GameID, selected.LibraryId, "", gameAddons, libAddons[selected.LibraryId], data.Now)
	return data, failed, nil
}

// workshopDeploymentInstalls is one deployment of the selected game with its
// addon installations.
type workshopDeploymentInstalls struct {
	configID int64
	installs []*manmanpb.WorkshopInstallation
}

// loadWorkshopGameInstalls lists the installations of every deployment of
// the given configs.
func (app *App) loadWorkshopGameInstalls(ctx context.Context, configs []*manmanpb.GameConfig) []workshopDeploymentInstalls {
	if len(configs) == 0 {
		return nil
	}
	ofGame := make(map[int64]bool, len(configs))
	for _, c := range configs {
		ofGame[c.ConfigId] = true
	}
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("Error listing deployments for workshop install counts: %v", err)
		return nil
	}
	var out []workshopDeploymentInstalls
	for _, dep := range deployments {
		if !ofGame[dep.GameConfigId] {
			continue
		}
		installs, err := app.grpc.ListWorkshopInstallations(ctx, dep.ServerGameConfigId)
		if err != nil {
			log.Printf("Error listing installations for deployment %d: %v", dep.ServerGameConfigId, err)
		}
		out = append(out, workshopDeploymentInstalls{configID: dep.GameConfigId, installs: installs})
	}
	return out
}

// buildWorkshopLibraryView assembles the selected library: which configs it
// is attached to, which libraries it nests, and per addon how many of the
// inheriting deployments have it installed, installing or failed.
func (app *App) buildWorkshopLibraryView(ctx context.Context, lib *manmanpb.WorkshopLibrary, libraries []*manmanpb.WorkshopLibrary, addons []*manmanpb.WorkshopAddon, includes []*manmanpb.WorkshopLibrary, configs []*manmanpb.GameConfig, installs []workshopDeploymentInstalls) pages.WorkshopLibraryView {
	view := pages.WorkshopLibraryView{Library: lib, Includes: includes}

	included := map[int64]bool{lib.LibraryId: true}
	for _, c := range includes {
		included[c.LibraryId] = true
	}
	for _, other := range libraries {
		if !included[other.LibraryId] {
			view.Includable = append(view.Includable, other)
		}
	}

	attached := map[int64]bool{}
	for _, c := range configs {
		ref := pages.WorkshopConfigRef{GameID: c.GameId, ConfigID: c.ConfigId, Name: c.Name}
		libs, err := app.grpc.ListGameConfigLibraries(ctx, c.ConfigId)
		if err != nil {
			log.Printf("Error listing libraries of config %d: %v", c.ConfigId, err)
		}
		isAttached := false
		for _, l := range libs {
			if l.LibraryId == lib.LibraryId {
				isAttached = true
			}
		}
		if isAttached {
			attached[c.ConfigId] = true
			view.Attached = append(view.Attached, ref)
		} else {
			view.Attachable = append(view.Attachable, ref)
		}
	}

	type counts struct{ installed, installing, failed int }
	byAddon := map[int64]*counts{}
	for _, d := range installs {
		if !attached[d.configID] {
			continue
		}
		view.Deployments++
		for _, inst := range d.installs {
			c := byAddon[inst.AddonId]
			if c == nil {
				c = &counts{}
				byAddon[inst.AddonId] = c
			}
			switch inst.Status {
			case "installed":
				c.installed++
			case "failed":
				c.failed++
			case "pending", "downloading":
				c.installing++
			}
		}
	}
	for _, a := range addons {
		row := pages.WorkshopAddonRow{Addon: a}
		if c := byAddon[a.AddonId]; c != nil {
			row.Installed, row.Installing, row.Failed = c.installed, c.installing, c.failed
		}
		view.Addons = append(view.Addons, row)
	}
	return view
}

// buildWorkshopLibraryTree nests each library under the libraries that
// include it; libraries no other library includes are the roots.
func buildWorkshopLibraryTree(libraries []*manmanpb.WorkshopLibrary, addons map[int64][]*manmanpb.WorkshopAddon, children map[int64][]*manmanpb.WorkshopLibrary) []pages.WorkshopLibraryNode {
	byID := make(map[int64]*manmanpb.WorkshopLibrary, len(libraries))
	for _, l := range libraries {
		byID[l.LibraryId] = l
	}
	isChild := map[int64]bool{}
	for _, kids := range children {
		for _, k := range kids {
			if byID[k.LibraryId] != nil {
				isChild[k.LibraryId] = true
			}
		}
	}
	var build func(lib *manmanpb.WorkshopLibrary, path map[int64]bool) pages.WorkshopLibraryNode
	build = func(lib *manmanpb.WorkshopLibrary, path map[int64]bool) pages.WorkshopLibraryNode {
		node := pages.WorkshopLibraryNode{Library: lib, AddonCount: len(addons[lib.LibraryId])}
		path[lib.LibraryId] = true
		for _, k := range children[lib.LibraryId] {
			child := byID[k.LibraryId]
			if child == nil || path[child.LibraryId] {
				continue
			}
			node.Children = append(node.Children, build(child, path))
		}
		delete(path, lib.LibraryId)
		return node
	}
	var roots []pages.WorkshopLibraryNode
	for _, l := range libraries {
		if !isChild[l.LibraryId] {
			roots = append(roots, build(l, map[int64]bool{}))
		}
	}
	// Libraries that only include each other have no root; list them flat.
	if len(roots) == 0 {
		for _, l := range libraries {
			roots = append(roots, pages.WorkshopLibraryNode{Library: l, AddonCount: len(addons[l.LibraryId])})
		}
	}
	return roots
}

// workshopSearchResults filters the game's addons to those not in the
// library whose name or Workshop ID matches q.
func workshopSearchResults(gameID, libraryID int64, q string, gameAddons, inLibrary []*manmanpb.WorkshopAddon, now time.Time) pages.WorkshopSearchResultsData {
	out := pages.WorkshopSearchResultsData{GameID: gameID, LibraryID: libraryID, Query: q, Now: now}
	have := make(map[int64]bool, len(inLibrary))
	for _, a := range inLibrary {
		have[a.AddonId] = true
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	for _, a := range gameAddons {
		if have[a.AddonId] {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(a.Name), needle) && !strings.Contains(a.WorkshopId, needle) {
			continue
		}
		if len(out.Addons) == workshopSearchLimit {
			out.More = true
			break
		}
		out.Addons = append(out.Addons, a)
	}
	return out
}

// workshopInstallsSelection is the game the Installs tab shows and the
// deployment it opens.
type workshopInstallsSelection struct {
	GameID       int64
	DeploymentID int64
}

// workshopInstallsSelectionFrom reads game_id and deployment_id from the
// query or posted form.
func workshopInstallsSelectionFrom(r *http.Request) workshopInstallsSelection {
	gameID, _ := strconv.ParseInt(r.FormValue("game_id"), 10, 64)
	deploymentID, _ := strconv.ParseInt(r.FormValue("deployment_id"), 10, 64)
	return workshopInstallsSelection{GameID: gameID, DeploymentID: deploymentID}
}

// loadWorkshopInstallsTab lists the selected game's deployments (default: the
// deployment_id's game, else the first game) with their addon installations,
// the library each addon comes from, and the game's addons still installable.
// Deployments with failed, then running installs sort first.
func (app *App) loadWorkshopInstallsTab(ctx context.Context, sel workshopInstallsSelection) (pages.WorkshopInstallsTabData, error) {
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list games: %w", err)
	}
	out := pages.WorkshopInstallsTabData{Games: games, FocusDeploymentID: sel.DeploymentID}
	if len(games) == 0 {
		return out, nil
	}
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list deployments: %w", err)
	}

	gameID := sel.GameID
	if gameID == 0 && sel.DeploymentID != 0 {
		for _, dep := range deployments {
			if dep.ServerGameConfigId != sel.DeploymentID {
				continue
			}
			if gc, err := app.grpc.GetGameConfig(ctx, dep.GameConfigId); err != nil {
				log.Printf("Error resolving game of deployment %d: %v", sel.DeploymentID, err)
			} else {
				gameID = gc.GameId
			}
		}
	}
	out.GameID = games[0].GameId
	gameNames := make(map[int64]string, len(games))
	for _, g := range games {
		gameNames[g.GameId] = g.Name
		if g.GameId == gameID {
			out.GameID = gameID
		}
	}

	configs, err := app.grpc.ListGameConfigs(ctx, out.GameID)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list configs of game %d: %w", out.GameID, err)
	}
	configByID := make(map[int64]*manmanpb.GameConfig, len(configs))
	for _, gc := range configs {
		configByID[gc.ConfigId] = gc
	}

	addons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, out.GameID)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list addons: %w", err)
	}
	out.AddonNames = make(map[int64]string, len(addons))
	for _, a := range addons {
		out.AddonNames[a.AddonId] = a.Name
	}

	serverNames := map[int64]string{}
	if servers, err := app.grpc.ListServers(ctx); err != nil {
		log.Printf("Error listing servers for workshop installs: %v", err)
	} else {
		for _, s := range servers {
			serverNames[s.ServerId] = s.Name
		}
	}

	sources := newWorkshopSourceResolver(app)
	for _, dep := range deployments {
		gc := configByID[dep.GameConfigId]
		if gc == nil {
			continue
		}
		installs, err := app.grpc.ListWorkshopInstallations(ctx, dep.ServerGameConfigId)
		if err != nil {
			log.Printf("Error listing installations for deployment %d: %v", dep.ServerGameConfigId, err)
		}
		row := pages.WorkshopDeploymentInstalls{
			Deployment:    dep,
			ConfigName:    gc.Name,
			GameName:      gameNames[gc.GameId],
			ServerName:    serverNames[dep.ServerId],
			Installations: installs,
			Sources:       sources.forConfig(ctx, gc.ConfigId),
		}
		installed := make(map[int64]bool, len(installs))
		for _, inst := range installs {
			installed[inst.AddonId] = true
		}
		for _, a := range addons {
			if !installed[a.AddonId] {
				row.InstallableAddons = append(row.InstallableAddons, a)
			}
		}
		out.Deployments = append(out.Deployments, row)
	}
	sort.SliceStable(out.Deployments, func(i, j int) bool {
		return installsAttention(out.Deployments[i]) > installsAttention(out.Deployments[j])
	})
	return out, nil
}

// installsAttention ranks a deployment group: failed installs, then running
// ones, then healthy.
func installsAttention(d pages.WorkshopDeploymentInstalls) int {
	switch {
	case d.FailedCount() > 0:
		return 2
	case d.InProgressCount() > 0:
		return 1
	}
	return 0
}

// workshopSourceResolver maps a config's addons to the attached library that
// provides each, walking nested libraries breadth-first so an addon is
// credited to the nearest library holding it. Library reads are cached.
type workshopSourceResolver struct {
	app      *App
	addons   map[int64][]*manmanpb.WorkshopAddon
	children map[int64][]*manmanpb.WorkshopLibrary
}

func newWorkshopSourceResolver(app *App) *workshopSourceResolver {
	return &workshopSourceResolver{app: app, addons: map[int64][]*manmanpb.WorkshopAddon{}, children: map[int64][]*manmanpb.WorkshopLibrary{}}
}

func (s *workshopSourceResolver) forConfig(ctx context.Context, configID int64) map[int64]pages.WorkshopInstallSource {
	attached, err := s.app.grpc.ListGameConfigLibraries(ctx, configID)
	if err != nil {
		log.Printf("Error listing libraries of config %d: %v", configID, err)
		return nil
	}
	out := map[int64]pages.WorkshopInstallSource{}
	seen := map[int64]bool{}
	queue := append([]*manmanpb.WorkshopLibrary(nil), attached...)
	for len(queue) > 0 {
		lib := queue[0]
		queue = queue[1:]
		if seen[lib.LibraryId] {
			continue
		}
		seen[lib.LibraryId] = true
		for _, a := range s.libraryAddons(ctx, lib.LibraryId) {
			if _, ok := out[a.AddonId]; !ok {
				out[a.AddonId] = pages.WorkshopInstallSource{LibraryID: lib.LibraryId, Name: lib.Name}
			}
		}
		queue = append(queue, s.childLibraries(ctx, lib.LibraryId)...)
	}
	return out
}

func (s *workshopSourceResolver) libraryAddons(ctx context.Context, libraryID int64) []*manmanpb.WorkshopAddon {
	if a, ok := s.addons[libraryID]; ok {
		return a
	}
	a, err := s.app.grpc.GetLibraryAddons(ctx, libraryID)
	if err != nil {
		log.Printf("Error fetching addons for library %d: %v", libraryID, err)
	}
	s.addons[libraryID] = a
	return a
}

func (s *workshopSourceResolver) childLibraries(ctx context.Context, libraryID int64) []*manmanpb.WorkshopLibrary {
	if c, ok := s.children[libraryID]; ok {
		return c
	}
	c, err := s.app.grpc.GetChildLibraries(ctx, libraryID)
	if err != nil {
		log.Printf("Error fetching child libraries for library %d: %v", libraryID, err)
	}
	s.children[libraryID] = c
	return c
}

// deploymentRailMods summarises a deployment's addon installs for the
// deployment rail's Mods row; nil hides the row when they can't be read.
func (app *App) deploymentRailMods(ctx context.Context, gameID, sgcID int64) *components.RailMods {
	installs, err := app.grpc.listDeploymentInstalls(ctx, sgcID)
	if err != nil {
		log.Printf("WARNING: deployment page %d: workshop installs: %v", sgcID, err)
		return nil
	}
	mods := &components.RailMods{URL: components.WorkshopInstallsURL(gameID, sgcID)}
	for _, inst := range installs {
		switch inst.Status {
		case "installed":
			mods.Installed++
		case "failed":
			mods.Failed++
		case "pending", "downloading":
			mods.Installing++
		}
	}
	return mods
}

// listDeploymentInstalls lists a deployment's addon installations, failing
// rather than panicking when the client has no workshop service.
func (c *ControlClient) listDeploymentInstalls(ctx context.Context, sgcID int64) ([]*manmanpb.WorkshopInstallation, error) {
	if c.workshop == nil {
		return nil, fmt.Errorf("workshop service not configured")
	}
	return c.ListWorkshopInstallations(ctx, sgcID)
}

// loadWorkshopCacheTab lists addons for the picker and the chosen addon's
// cache entries with host presence, opening on the first addon by default.
func (app *App) loadWorkshopCacheTab(ctx context.Context, rawAddonID string) (pages.WorkshopCacheTabData, error) {
	addons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, 0)
	if err != nil {
		return pages.WorkshopCacheTabData{}, fmt.Errorf("list addons: %w", err)
	}
	out := pages.WorkshopCacheTabData{Addons: addons}
	addonID, err := strconv.ParseInt(rawAddonID, 10, 64)
	if err != nil || addonID <= 0 {
		if len(addons) == 0 {
			return out, nil
		}
		addonID = addons[0].AddonId
	}
	out.SelectedAddonID = addonID
	entries, err := app.grpc.ListAddonCacheEntries(ctx, addonID)
	if err != nil {
		// An unknown addon renders the empty state.
		log.Printf("Error fetching workshop cache entries for addon %d: %v", addonID, err)
	}
	out.Entries = entries
	return out, nil
}

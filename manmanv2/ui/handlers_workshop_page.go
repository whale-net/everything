package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"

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
		data.Installs, err = app.loadWorkshopInstallsTab(ctx)
	case pages.WorkshopTabCache:
		data.Cache, err = app.loadWorkshopCacheTab(ctx, r.URL.Query().Get("addon_id"))
	default:
		data.Libraries, err = app.loadWorkshopLibrariesTab(ctx)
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

// loadWorkshopLibrariesTab gathers games, libraries, addons, per-library
// panels, the unresolved-conflict count and recent batch jobs.
func (app *App) loadWorkshopLibrariesTab(ctx context.Context) (pages.WorkshopPageData, error) {
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		return pages.WorkshopPageData{}, fmt.Errorf("list games: %w", err)
	}
	libraries, err := app.grpc.ListLibraries(ctx, 200, 0, 0)
	if err != nil {
		return pages.WorkshopPageData{}, fmt.Errorf("list libraries: %w", err)
	}
	addons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, 0)
	if err != nil {
		return pages.WorkshopPageData{}, fmt.Errorf("list addons: %w", err)
	}

	panels := app.buildWorkshopLibraryPanels(ctx, games, libraries, addons)

	// The banner only needs a count; a failure hides it rather than the page.
	conflicts, err := app.grpc.ListLibraryMigrationConflicts(ctx)
	if err != nil {
		log.Printf("Error listing library migration conflicts: %v", err)
		conflicts = nil
	}

	// No fleet-wide batch job RPC exists, so take the newest few per game.
	var recentBatchJobs []*manmanpb.WorkshopBatchJob
	for _, game := range games {
		jobs, err := app.grpc.ListBatchJobs(ctx, game.GameId, 5)
		if err != nil {
			log.Printf("Error fetching batch jobs for game %d: %v", game.GameId, err)
			continue
		}
		recentBatchJobs = append(recentBatchJobs, jobs...)
	}
	sort.Slice(recentBatchJobs, func(i, j int) bool {
		return recentBatchJobs[i].BatchJobId > recentBatchJobs[j].BatchJobId
	})
	if len(recentBatchJobs) > 8 {
		recentBatchJobs = recentBatchJobs[:8]
	}

	return pages.WorkshopPageData{
		Games:                   games,
		Libraries:               libraries,
		Addons:                  addons,
		LibraryPanels:           panels,
		RecentBatchJobs:         recentBatchJobs,
		UnresolvedConflictCount: len(conflicts),
	}, nil
}

// loadWorkshopInstallsTab lists every deployment with its addon
// installations and the same-game addons still installable on it.
func (app *App) loadWorkshopInstallsTab(ctx context.Context) (pages.WorkshopInstallsTabData, error) {
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list deployments: %w", err)
	}
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list games: %w", err)
	}
	addons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, 0)
	if err != nil {
		return pages.WorkshopInstallsTabData{}, fmt.Errorf("list addons: %w", err)
	}

	serverNames := map[int64]string{}
	if servers, err := app.grpc.ListServers(ctx); err != nil {
		log.Printf("Error listing servers for workshop installs: %v", err)
	} else {
		for _, s := range servers {
			serverNames[s.ServerId] = s.Name
		}
	}

	gameNames := make(map[int64]string, len(games))
	configs := map[int64]*manmanpb.GameConfig{}
	for _, g := range games {
		gameNames[g.GameId] = g.Name
		gcs, err := app.grpc.ListGameConfigs(ctx, g.GameId)
		if err != nil {
			log.Printf("Error listing configs for game %d: %v", g.GameId, err)
			continue
		}
		for _, gc := range gcs {
			configs[gc.ConfigId] = gc
		}
	}

	addonNames := make(map[int64]string, len(addons))
	for _, a := range addons {
		addonNames[a.AddonId] = a.Name
	}

	out := pages.WorkshopInstallsTabData{AddonNames: addonNames}
	for _, dep := range deployments {
		installs, err := app.grpc.ListWorkshopInstallations(ctx, dep.ServerGameConfigId)
		if err != nil {
			log.Printf("Error listing installations for deployment %d: %v", dep.ServerGameConfigId, err)
			installs = nil
		}
		row := pages.WorkshopDeploymentInstalls{
			Deployment:    dep,
			ConfigName:    fmt.Sprintf("Config %d", dep.GameConfigId),
			ServerName:    serverNames[dep.ServerId],
			Installations: installs,
		}
		gc := configs[dep.GameConfigId]
		if gc != nil {
			row.ConfigName = gc.Name
			row.GameName = gameNames[gc.GameId]
			installed := make(map[int64]bool, len(installs))
			for _, inst := range installs {
				installed[inst.AddonId] = true
			}
			for _, a := range addons {
				if a.GameId == gc.GameId && !installed[a.AddonId] {
					row.InstallableAddons = append(row.InstallableAddons, a)
				}
			}
		}
		out.Deployments = append(out.Deployments, row)
	}
	return out, nil
}

// loadWorkshopCacheTab lists addons for the picker and, when rawAddonID
// names one, its cache entries with host presence.
func (app *App) loadWorkshopCacheTab(ctx context.Context, rawAddonID string) (pages.WorkshopCacheTabData, error) {
	addons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, 0)
	if err != nil {
		return pages.WorkshopCacheTabData{}, fmt.Errorf("list addons: %w", err)
	}
	out := pages.WorkshopCacheTabData{Addons: addons}
	addonID, err := strconv.ParseInt(rawAddonID, 10, 64)
	if err != nil || addonID <= 0 {
		return out, nil
	}
	out.SelectedAddonID = addonID
	entries, err := app.grpc.ListAddonCacheEntries(ctx, addonID)
	if err != nil {
		// An unknown addon renders the empty state, as /workshop/cache does.
		log.Printf("Error fetching workshop cache entries for addon %d: %v", addonID, err)
	}
	out.Entries = entries
	return out, nil
}

// buildWorkshopLibraryPanels assembles one WorkshopLibraryPanelData per
// library entirely from data already fetched at page load plus one
// GetLibraryAddons/GetChildLibraries pair per library -- the same bounded
// per-entity RPC loop shape handleWorkshopLibrary already uses for
// RecentBatchJobs (per game, not per library, but the same "loop the
// already-small fleet-wide list, not a single unbounded call" pattern).
// AvailableAddons/AvailableLibraries are derived in-process from the
// page's already-fetched addons/libraries lists rather than a further
// per-library RPC, so opening a library's Manage Blade (FR6) costs no
// request at all -- only building the panel data itself (this function)
// costs the two RPCs per library, at page load.
func (app *App) buildWorkshopLibraryPanels(ctx context.Context, games []*manmanpb.Game, libraries []*manmanpb.WorkshopLibrary, addons []*manmanpb.WorkshopAddon) []pages.WorkshopLibraryPanelData {
	gameNames := make(map[int64]string, len(games))
	for _, g := range games {
		gameNames[g.GameId] = g.Name
	}

	panels := make([]pages.WorkshopLibraryPanelData, 0, len(libraries))
	for _, lib := range libraries {
		libAddons, err := app.grpc.GetLibraryAddons(ctx, lib.LibraryId)
		if err != nil {
			log.Printf("Error fetching addons for library %d: %v", lib.LibraryId, err)
			libAddons = nil
		}
		inLibrary := make(map[int64]bool, len(libAddons))
		for _, a := range libAddons {
			inLibrary[a.AddonId] = true
		}
		var availableAddons []*manmanpb.WorkshopAddon
		for _, a := range addons {
			if a.GameId == lib.GameId && !inLibrary[a.AddonId] {
				availableAddons = append(availableAddons, a)
			}
		}

		children, err := app.grpc.GetChildLibraries(ctx, lib.LibraryId)
		if err != nil {
			log.Printf("Error fetching child libraries for library %d: %v", lib.LibraryId, err)
			children = nil
		}
		isChild := make(map[int64]bool, len(children))
		for _, c := range children {
			isChild[c.LibraryId] = true
		}
		var availableLibraries []*manmanpb.WorkshopLibrary
		for _, other := range libraries {
			if other.LibraryId == lib.LibraryId || other.GameId != lib.GameId || isChild[other.LibraryId] {
				continue
			}
			availableLibraries = append(availableLibraries, other)
		}

		panels = append(panels, pages.WorkshopLibraryPanelData{
			Library:            lib,
			GameName:           gameNames[lib.GameId],
			Addons:             libAddons,
			AvailableAddons:    availableAddons,
			ChildLibraries:     children,
			AvailableLibraries: availableLibraries,
		})
	}
	return panels
}

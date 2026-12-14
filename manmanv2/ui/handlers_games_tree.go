package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// handleGamesTree renders GET /games: the Games tree with the quick look for
// ?sel=. A request with pane=1 (the tree's htmx row selection) returns only
// the quick look pane.
func (app *App) handleGamesTree(w http.ResponseWriter, r *http.Request) {
	sel := pages.ParseTreeSelection(r.URL.Query().Get("sel"))
	data, err := app.buildGamesTreeData(r, sel)
	if err != nil {
		log.Printf("Error building games tree: %v", err)
		http.Error(w, "Failed to fetch games", http.StatusInternalServerError)
		return
	}
	if r.URL.Query().Get("pane") == "1" {
		w.Header().Set("Content-Type", "text/html")
		if err := pages.QuickLookPane(data.QuickLook).Render(r.Context(), w); err != nil {
			log.Printf("Error rendering quick look: %v", err)
		}
		return
	}
	if err := RenderTempl(w, r, "Games", pages.GamesTreePage(data)); err != nil {
		log.Printf("Error rendering games tree: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleRootRedirect sends "/" to the Games tree; any other unmatched path is 404.
func (app *App) handleRootRedirect(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, components.GamesTreeURL(""), http.StatusFound)
}

// isGamesTreeAction reports whether a mutation was posted from the Games tree.
func isGamesTreeAction(r *http.Request) bool {
	return r.FormValue("from") == pages.GamesTreeFrom
}

// renderGamesTreeAfterAction swaps the Games workspace back after a row
// action, with the acted-on deployment selected and the outcome shown.
func (app *App) renderGamesTreeAfterAction(w http.ResponseWriter, r *http.Request, sgcID int64, notice, actionErr string) {
	app.renderGamesTreeWithSelection(w, r, pages.TreeSelection{Kind: components.LevelDeployment, ID: sgcID}, notice, actionErr)
}

// renderGamesTreeWithSelection swaps the Games workspace back with sel
// selected and the outcome shown; without htmx it redirects to the tree.
func (app *App) renderGamesTreeWithSelection(w http.ResponseWriter, r *http.Request, sel pages.TreeSelection, notice, actionErr string) {
	if r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, components.GamesTreeURL(sel.Key()), http.StatusSeeOther)
		return
	}
	data, err := app.buildGamesTreeData(r, sel)
	if err != nil {
		log.Printf("Error building games tree after action on %s: %v", sel.Key(), err)
		http.Error(w, "Failed to fetch games", http.StatusInternalServerError)
		return
	}
	if actionErr != "" {
		data.Error = actionErr
	} else {
		data.Notice = notice
	}
	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("HX-Push-Url", components.GamesTreeURL(sel.Key()))
	if err := pages.GamesWorkspace(data).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering games workspace: %v", err)
	}
}

func (app *App) buildGamesTreeData(r *http.Request, sel pages.TreeSelection) (pages.GamesTreeData, error) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)
	layout, err := app.buildTemplLayoutData(r, "Games", "games", user, nil)
	if err != nil {
		return pages.GamesTreeData{}, fmt.Errorf("layout: %w", err)
	}
	games, servers, err := app.buildGamesTree(ctx)
	if err != nil {
		return pages.GamesTreeData{}, err
	}
	q := pages.ResolveQuickLook(games, sel)
	q.Servers = servers
	return pages.GamesTreeData{
		Workspace: components.WorkspaceData{Layout: layout, Active: components.SectionGames},
		Games:     games,
		Selection: sel,
		QuickLook: q,
	}, nil
}

// buildGamesTree joins games, configs, deployments, servers, sessions and
// backup schedules from fleet-wide list calls into sorted tree rows. Only
// ListGames is required; the rest degrade to an emptier tree.
func (app *App) buildGamesTree(ctx context.Context) ([]pages.TreeGameRow, []*manmanpb.Server, error) {
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list games: %w", err)
	}
	configs, err := app.grpc.ListGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list game configs: %v", err)
	}
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list deployments: %v", err)
	}
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list servers: %v", err)
	}
	sessions, err := app.grpc.ListSessions(ctx, false)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list sessions: %v", err)
	}
	backups, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list backup configs: %v", err)
	}
	rows := assembleGamesTree(games, configs, deployments, servers, sessions, backups)
	sort.Slice(servers, func(i, j int) bool { return servers[i].GetName() < servers[j].GetName() })
	return rows, servers, nil
}

// assembleGamesTree is the in-memory join behind buildGamesTree.
func assembleGamesTree(
	games []*manmanpb.Game,
	configs []*manmanpb.GameConfig,
	deployments []*manmanpb.ServerGameConfig,
	servers []*manmanpb.Server,
	sessions []*manmanpb.Session,
	backups []*manmanpb.BackupConfigListItem,
) []pages.TreeGameRow {
	serverByID := make(map[int64]*manmanpb.Server, len(servers))
	for _, s := range servers {
		serverByID[s.GetServerId()] = s
	}
	sessionsBySGC := make(map[int64][]*manmanpb.Session)
	for _, s := range sessions {
		sessionsBySGC[s.GetServerGameConfigId()] = append(sessionsBySGC[s.GetServerGameConfigId()], s)
	}
	backupsByConfig := make(map[int64][]pages.TreeBackupOption)
	for _, b := range backups {
		if b.GetConfig() == nil {
			continue
		}
		backupsByConfig[b.GetGameConfigId()] = append(backupsByConfig[b.GetGameConfigId()], pages.TreeBackupOption{
			BackupConfigID: b.GetConfig().GetBackupConfigId(),
			Label:          b.GetVolumeName(),
		})
	}
	depsByConfig := make(map[int64][]pages.TreeDeploymentRow)
	for _, d := range deployments {
		latest := components.LatestSession(sessionsBySGC[d.GetServerGameConfigId()])
		server := serverByID[d.GetServerId()]
		depsByConfig[d.GetGameConfigId()] = append(depsByConfig[d.GetGameConfigId()], pages.TreeDeploymentRow{
			Deployment: d,
			Server:     server,
			Latest:     latest,
			Status:     pages.TreeDeploymentStatus(latest),
			Actions:    components.ComputeDeploymentActions(latest),
			Connect:    components.BuildConnectAddressView(server.GetHostPublicAddress(), d.GetPortBindings()),
		})
	}
	configsByGame := make(map[int64][]pages.TreeConfigRow)
	for _, c := range configs {
		configsByGame[c.GetGameId()] = append(configsByGame[c.GetGameId()], pages.TreeConfigRow{
			Config:      c,
			Deployments: depsByConfig[c.GetConfigId()],
			Backups:     backupsByConfig[c.GetConfigId()],
		})
	}
	rows := make([]pages.TreeGameRow, 0, len(games))
	for _, g := range games {
		rows = append(rows, pages.TreeGameRow{Game: g, Configs: configsByGame[g.GetGameId()]})
	}
	pages.SortGamesTree(rows)
	return rows
}

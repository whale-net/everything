package main

import (
	"context"
	"log"
	"net/http"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleGamesTree renders GET /games: the Games tree with the quick look for
// ?sel=. An htmx request returns only the quick look pane.
func (app *App) handleGamesTree(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	layout, err := app.buildTemplLayoutData(r, "Games", "games", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	games, err := app.buildGamesTree(r.Context())
	if err != nil {
		log.Printf("Error building games tree: %v", err)
		http.Error(w, "Failed to fetch games", http.StatusInternalServerError)
		return
	}
	sel := pages.ParseTreeSelection(r.URL.Query().Get("sel"))
	data := pages.GamesTreeData{
		Workspace: components.WorkspaceData{Layout: layout, Active: components.SectionGames},
		Games:     games,
		Selection: sel,
		QuickLook: pages.ResolveQuickLook(games, sel),
	}
	if r.Header.Get("HX-Request") == "true" {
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

// buildGamesTree joins games, configs, deployments, servers and sessions from
// fleet-wide list calls into sorted tree rows.
func (app *App) buildGamesTree(ctx context.Context) ([]pages.TreeGameRow, error) {
	// TODO(impl)
	return nil, nil
}

package main

import (
	"context"
	"log"
	"net/http"
	"strconv"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleDeploymentPage renders /deployments/{sgcID} in the SPA workspace.
func (app *App) handleDeploymentPage(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		http.Error(w, "Invalid deployment ID", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	sgc, err := app.fetchSGC(ctx, sgcID)
	if err != nil || sgc == nil {
		http.Error(w, "Deployment not found", http.StatusNotFound)
		return
	}
	gc, err := app.fetchGameConfig(ctx, sgc.GetGameConfigId())
	if err != nil || gc == nil {
		http.Error(w, "Deployment config not found", http.StatusNotFound)
		return
	}

	data, err := app.buildDeploymentPageData(ctx, sgc, gc, deploymentTabFromRequest(r))
	if err != nil {
		log.Printf("ERROR: build deployment page %d: %v", sgcID, err)
		http.Error(w, "Failed to load deployment", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{
		Layout: components.LayoutData{Title: data.DisplayName, User: htmxauth.GetUser(ctx)},
		Active: components.SectionGames,
	}
	if err := RenderTempl(w, r, data.DisplayName, pages.DeploymentPage(data)); err != nil {
		log.Printf("ERROR: render deployment page %d: %v", sgcID, err)
	}
}

// deploymentTabFromRequest reads ?tab=, defaulting to Settings.
func deploymentTabFromRequest(r *http.Request) pages.DeploymentTab {
	if pages.DeploymentTab(r.URL.Query().Get("tab")) == pages.DeploymentTabSessions {
		return pages.DeploymentTabSessions
	}
	return pages.DeploymentTabSettings
}

// buildDeploymentPageData assembles the Deployment page: level path,
// effective settings with sources, and sessions.
func (app *App) buildDeploymentPageData(ctx context.Context, sgc *manmanpb.ServerGameConfig, gc *manmanpb.GameConfig, tab pages.DeploymentTab) (pages.DeploymentPageData, error) {
	return pages.DeploymentPageData{
		SGCID:       sgc.GetServerGameConfigId(),
		DisplayName: gc.GetName(),
		Status:      sgc.GetStatus(),
		Tab:         tab,
	}, nil
}

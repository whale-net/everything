package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Deployment-first redirects (task #2279, FR3/FR16, amendments A1-A3). The
// two pages FR16 retires -- the deployment list at "/sgc/" and the SGC
// detail page at "/sgc/<id>" -- are what M5's Games page (#2270, #2272)
// fully replaced, so neither renders anything of its own anymore: both
// permanently redirect to the equivalent new view (NFR8). The bare
// "/deployments" list alias redirects the same way; "/deployments/<id>"
// renders the Deployment page.
//
// Do not add a third code path here: A2 is explicit that the three
// non-page "/sgc/..." routes (add-library, remove-library,
// api/available-libraries) are untouched by this retirement -- they are
// registered directly in setupRoutes (main.go) and never reach this file.

// handleDeploymentsListRedirect retires the "/sgc/" deployment-list page
// (FR16): a permanent redirect to the Games page, which is what replaced
// it. There never was a real "list" page here to preserve an identifier
// for (unlike the detail redirect below) -- Games is simply the equivalent
// new view (NFR8).
func (app *App) handleDeploymentsListRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/games", http.StatusMovedPermanently)
}

// handleDeploymentRoutes is "/deployments/"'s handler: "/deployments/<id>"
// renders the Deployment page (handlers_deployment_page.go); its sub-routes
// are settings (the Settings editor), env/override, env/revert and backup;
// a bare "/deployments/" falls back to the list redirect.
func (app *App) handleDeploymentRoutes(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 2 || pathParts[1] == "" {
		app.handleDeploymentsListRedirect(w, r)
		return
	}
	switch {
	case len(pathParts) == 2:
		app.handleDeploymentPage(w, r, pathParts[1])
		return
	case len(pathParts) == 3 && pathParts[2] == "settings":
		app.handleDeploymentSettings(w, r, pathParts[1])
		return
	case len(pathParts) == 3 && pathParts[2] == "backup":
		app.handleDeploymentBackupNow(w, r, pathParts[1])
		return
	case len(pathParts) == 4 && pathParts[2] == "env" && pathParts[3] == "override":
		app.handleDeploymentEnvOverride(w, r, pathParts[1])
		return
	case len(pathParts) == 3 && pathParts[2] == "patches":
		app.handleDeploymentPatchesEditor(w, r, pathParts[1], "")
		return
	case len(pathParts) == 4 && pathParts[2] == "patches":
		app.handleDeploymentPatchesEditor(w, r, pathParts[1], pathParts[3])
		return
	case len(pathParts) == 4 && pathParts[2] == "env" && pathParts[3] == "revert":
		app.handleDeploymentEnvRevert(w, r, pathParts[1])
		return
	}
	http.NotFound(w, r)
}

// handleSGCDetailRedirect retires the "/sgc/<id>" SGC detail page (FR16,
// amendment A1): a permanent redirect to the Games page with that
// deployment's game expanded, resolved through the required two-hop lookup
// -- ServerGameConfig -> GameConfig -> Game, because ServerGameConfig
// itself carries no game_id (only GameConfig does).
//
// Per A1, a permanent redirect must never depend on a lookup succeeding:
// an unparseable id, a missing/errored SGC fetch, a missing/errored
// GameConfig fetch, or a missing/errored Game fetch all fall back to a
// plain "/games" redirect with no expand parameter -- never an error
// response. An unknown or stale expand value is the Games page's problem
// to silently ignore (#2270), not this handler's to avoid producing.
func (app *App) handleSGCDetailRedirect(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	target := "/games"

	if sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64); err == nil {
		ctx := r.Context()
		if sgc, err := app.fetchSGC(ctx, sgcID); err == nil && sgc != nil {
			if gc, err := app.fetchGameConfig(ctx, sgc.GetGameConfigId()); err == nil && gc != nil {
				if game, err := app.grpc.GetGame(ctx, gc.GetGameId()); err == nil && game != nil {
					target = fmt.Sprintf("/games?expand=%d", game.GetGameId())
				}
			}
		}
	}

	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// handleDeploymentSettingsRedirect retires the Deployment Settings blade's
// "/deployment-settings/{id}/..." fragments: every path, any method, goes to
// that deployment's Settings tab (or the Games tree without a valid id).
func (app *App) handleDeploymentSettingsRedirect(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 2 || pathParts[1] == "" {
		app.handleDeploymentsListRedirect(w, r)
		return
	}
	app.redirectToDeploymentSettingsTab(w, r, pathParts[1])
}

// redirectToDeploymentSettingsTab sends a retired deployment-scoped URL to
// the Deployment page's Settings tab; an unparseable id falls back to /games.
func (app *App) redirectToDeploymentSettingsTab(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		app.handleDeploymentsListRedirect(w, r)
		return
	}
	target := pages.DeploymentTabURL(sgcID, pages.DeploymentTabSettings)
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	status := http.StatusMovedPermanently
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		status = http.StatusSeeOther
	}
	http.Redirect(w, r, target, status)
}

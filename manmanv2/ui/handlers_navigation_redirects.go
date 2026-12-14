package main

import (
	"net/http"
	"strconv"

	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// M6 navigation/disposition redirects (task #2372, root plan #2359, FR16/
// FR17). Follows the shipped M5 pattern
// (handlers_deployment_redirects.go, task #2279): every pre-redesign page
// this task's nav swap retires becomes a permanent redirect onto its
// replacement, never a stub that renders nothing (AC6).
//
// Pre-redesign entry points retired here:
//   - "/workshop/library" -> "/workshop" (task #2362's replacement page,
//     which fully absorbed library management, collection-add,
//     batch-addon-create, and cache-backed install per that task's own
//     validation criteria -- so unlike "/workshop/cache" and every other
//     "/workshop/*" sub-route, this is the one Workshop entry point the
//     new page actually supersedes).
//   - "/sessions" -> "/activity" (the M5 Activity page, #2271, FR17).
//     "/sessions/<id>" and its sub-routes (stop, actions/execute,
//     logs/*, stdin) are NOT part of this disposition -- both Activity
//     and Games still link directly to "/sessions/<id>" as the session
//     detail/log-viewer page (manmanv2/docs/DESIGN_UI_REDESIGN.md's
//     "Session detail" TBD entry: reshaping that page is explicitly
//     deferred, "M6/C31 phase 2" per pages/activity.templ's
//     ActivityHistoryTable doc comment) -- redirecting it here would break
//     both pages' own links (NFR6).

// handleWorkshopLibraryRedirect retires the "/workshop/library" page
// (FR16): a permanent redirect to "/workshop", which fully absorbed it
// (task #2362).
func (app *App) handleWorkshopLibraryRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/workshop", http.StatusMovedPermanently)
}

// handleSessionsRedirect retires the "/sessions" list page (FR17): a
// permanent redirect to Activity, which replaced it (task #2271, M5).
// "/sessions/<id>" and its sub-routes are untouched -- see this file's doc
// comment above.
func (app *App) handleSessionsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/activity", http.StatusMovedPermanently)
}

// redirectRetired sends a retired route to the page that superseded it:
// HX-Redirect for htmx, 301 for a GET/HEAD bookmark, 303 for a stale form post.
func redirectRetired(w http.ResponseWriter, r *http.Request, target string) {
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

// handleConfigStrategiesDocsRedirect retires the stub config-strategy docs
// page, which nothing in the workspace links to.
func (app *App) handleConfigStrategiesDocsRedirect(w http.ResponseWriter, r *http.Request) {
	redirectRetired(w, r, components.GamesTreeURL(""))
}

// handleBackupsSchedulesRedirect retires the old Backup configs tab fragment
// and its pre-backup action panel; schedules live on the Schedules tab and
// pre-backup commands in the config's volumes editor.
func (app *App) handleBackupsSchedulesRedirect(w http.ResponseWriter, r *http.Request) {
	redirectRetired(w, r, pages.BackupsTabURL(pages.BackupsTabSchedules))
}

// handleBackupTriggerFormRedirect retires the trigger picker; the Backups
// header's Back up now menu replaces it.
func (app *App) handleBackupTriggerFormRedirect(w http.ResponseWriter, r *http.Request) {
	redirectRetired(w, r, components.BackupsURL())
}

// redirectRetiredGameOrConfig sends a retired game- or config-scoped route to
// the Game or Config page; unparseable ids fall back to the Games tree.
func redirectRetiredGameOrConfig(w http.ResponseWriter, r *http.Request, gameIDStr, configIDStr string) {
	target := components.GamesTreeURL("")
	gameID, gErr := strconv.ParseInt(gameIDStr, 10, 64)
	if gErr == nil && gameID > 0 {
		target = components.GamePageURL(gameID)
		if configID, cErr := strconv.ParseInt(configIDStr, 10, 64); configIDStr != "" && cErr == nil && configID > 0 {
			target = components.ConfigPageURL(gameID, configID)
		}
	}
	redirectRetired(w, r, target)
}

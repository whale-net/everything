package main

import (
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handleSupportTrail serves "GET /support-trail": the signed-in owner's own
// list of support accesses, newest first, with what was viewed under each.
func (app *App) handleSupportTrail(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	resp, err := app.api.ListSupportTrail(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListSupportTrail failed", "err", err)
	}

	// Opening the list clears the new-visit notice. Best-effort: a failure
	// here never breaks the list itself.
	if err == nil {
		if _, markErr := app.api.MarkSupportTrailOpened(r.Context()); markErr != nil {
			app.log().Warn("MarkSupportTrailOpened failed", "err", markErr)
		}
	}

	layoutData := components.LayoutData{
		Title:     "Support trail",
		User:      user,
		SetupHelp: app.setupHelpOffered(),
	}
	if renderErr := RenderTempl(w, r, "Support trail", pages.SupportTrail(
		layoutData,
		resp.GetEntries(),
		err,
	)); renderErr != nil {
		app.log().Error("failed to render support trail page", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

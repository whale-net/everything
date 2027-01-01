package main

import (
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handleSupportAccessPage serves the admin-only support access page at
// GET /admin/support. Non-admins get not-found once the API admin check
// lands.
func (app *App) handleSupportAccessPage(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	data := components.LayoutData{
		Title:     "Support Access",
		User:      user,
		IsAdmin:   true,
		SetupHelp: app.setupHelpOffered(),
	}
	if err := RenderTempl(w, r, "Support Access", pages.SupportStart(data)); err != nil {
		app.log().Error("failed to render support access page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSupportAccessStart handles POST /admin/support (pick a user, enter a
// reason, confirm).
func (app *App) handleSupportAccessStart(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleSupportAccessEnd handles POST /admin/support/{id}/end.
func (app *App) handleSupportAccessEnd(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

package main

import (
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handleHome is the minimal authenticated landing page (Scaffold's "Home
// page" requirement): it proves sign-in end to end by showing the
// signed-in user and linking to the boards list. The boards list itself is
// #1502's screen (handlers_boards.go). A signed-in user with a pending
// household invitation sees its banner first; GetHousehold only ever returns
// the caller's own invitation, so nobody else's invitation reaches the page.
func (app *App) handleHome(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	layoutData := app.supportLayout(r.Context(), components.LayoutData{
		Title:         "LeafLab",
		User:          user,
		SetupHelp:     app.setupHelpOffered(),
		SupportNotice: app.supportNotice(r.Context()),
	})

	var invitation *pages.HomeInvitation
	if app.api != nil {
		resp, err := app.api.GetHousehold(r.Context())
		if err != nil {
			if app.redirectToLoginOnUnauthenticated(w, r, err) {
				return
			}
			app.log().Warn("GetHousehold failed", "err", err)
		} else if own := resp.GetOwnInvitation(); own != nil {
			invitation = &pages.HomeInvitation{
				HouseholdInvitationID: own.GetHouseholdInvitationId(),
				InviterDisplayName:    own.GetInviterDisplayName(),
			}
		}
	}

	if err := RenderTempl(w, r, "LeafLab", pages.Home(layoutData, invitation)); err != nil {
		app.log().Error("failed to render home page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

package main

// handlers_household.go owns the web UI's household surfaces (M17-03): the
// /household page, the manager's create, invite, cancel-invitation and
// remove-member POST targets, the invitee's accept and decline POST targets,
// and leaving the household. Every write goes through the M17-02 household
// RPCs, which refuse credentials and are web sign-in only; this UI adds no
// access filtering of its own.
//
// Scaffold stubs: the Implementation lane fills these handlers in.

import (
	"errors"
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// errHouseholdsNotImplemented marks the scaffold stubs until the
// Implementation lane fills the household handlers in.
var errHouseholdsNotImplemented = errors.New("households are not implemented yet")

// handleHousehold serves GET /household, the caller's household page: create
// a household, its members and manager, pending invitations, or the caller's
// own pending invitation.
func (app *App) handleHousehold(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	layoutData := app.supportLayout(r.Context(), components.LayoutData{
		Title:         "Household",
		User:          user,
		SetupHelp:     app.setupHelpOffered(),
		SupportNotice: app.supportNotice(r.Context()),
	})
	data := pages.HouseholdData{LoadErr: errHouseholdsNotImplemented}
	if err := RenderTempl(w, r, "Household", pages.Household(layoutData, data)); err != nil {
		app.log().Error("failed to render household page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleCreateHousehold serves POST /household/create.
func (app *App) handleCreateHousehold(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdsNotImplemented.Error(), http.StatusNotImplemented)
}

// handleInviteToHousehold serves POST /household/invitations.
func (app *App) handleInviteToHousehold(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdsNotImplemented.Error(), http.StatusNotImplemented)
}

// handleRespondToInvitation serves POST /household/invitations/{invitation_id}/accept
// and .../decline.
func (app *App) handleRespondToInvitation(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdsNotImplemented.Error(), http.StatusNotImplemented)
}

// handleCancelHouseholdInvitation serves POST /household/invitations/{invitation_id}/cancel.
func (app *App) handleCancelHouseholdInvitation(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdsNotImplemented.Error(), http.StatusNotImplemented)
}

// handleRemoveHouseholdMember serves POST /household/members/{user_id}/remove.
func (app *App) handleRemoveHouseholdMember(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdsNotImplemented.Error(), http.StatusNotImplemented)
}

// handleLeaveHousehold serves POST /household/leave.
func (app *App) handleLeaveHousehold(w http.ResponseWriter, r *http.Request) {
	http.Error(w, errHouseholdsNotImplemented.Error(), http.StatusNotImplemented)
}

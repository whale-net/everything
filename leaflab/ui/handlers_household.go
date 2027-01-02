package main

// handlers_household.go owns the web UI's household surfaces: the /household
// page, the manager's create, invite, cancel-invitation and remove-member
// POST targets, the invitee's accept and decline POST targets, and leaving
// the household. Every write goes through the leaflab-api household RPCs,
// which are web sign-in only; this UI runs no access filtering of its own.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// Outcome messages shown after a household action succeeds.
const (
	householdCreatedMessage   = "Household created. You manage it. Invite someone by their sign-in email."
	householdAcceptedMessage  = "You joined the household. Your own boards stay private until you share them."
	householdDeclinedMessage  = "Invitation declined."
	householdRemovedMessage   = "Member removed from your household."
	householdCancelledMessage = "Invitation cancelled."
	householdLeftMessage      = "You left the household."
	householdDissolvedMessage = "The household was dissolved."
)

// Heading and body shown in the home page banner's place after the invitee
// answers there.
const (
	householdJoinedHeading   = "You joined the household"
	householdJoinedBody      = "Your own boards stay private until you share them."
	householdDeclinedHeading = "Invitation declined"
	householdDeclinedBody    = "You did not join the household."
)

// errInviteEmailMissing is the invite form's inline error for an empty field.
const errInviteEmailMissing = "Enter the sign-in email of the person you want to invite."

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

	data := pages.HouseholdData{
		ActionErr:     r.URL.Query().Get("error"),
		ActionSuccess: r.URL.Query().Get("success"),
	}
	if resp, err := app.api.GetHousehold(r.Context()); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetHousehold failed", "err", err)
		data.LoadErr = err
	} else {
		loaded := householdDataFromProto(resp)
		loaded.ActionErr = data.ActionErr
		loaded.ActionSuccess = data.ActionSuccess
		data = loaded
	}

	if err := RenderTempl(w, r, "Household", pages.Household(layoutData, data)); err != nil {
		app.log().Error("failed to render household page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleCreateHousehold serves POST /household/create.
func (app *App) handleCreateHousehold(w http.ResponseWriter, r *http.Request) {
	if _, err := app.api.CreateHousehold(r.Context()); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("household creation refused or failed", "err", err)
		app.respondHouseholdAction(w, r, "", createHouseholdErrorMessage(err), "")
		return
	}
	app.log().Info("household created")
	app.respondHouseholdAction(w, r, householdCreatedMessage, "", "")
}

// handleInviteToHousehold serves POST /household/invitations, the manager's
// invite by exact sign-in email.
func (app *App) handleInviteToHousehold(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(r.FormValue("recipient_email"))
	if email == "" {
		app.respondHouseholdAction(w, r, "", errInviteEmailMissing, "")
		return
	}
	if _, err := app.api.InviteToHousehold(r.Context(), email); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("household invitation refused or failed", "err", err)
		app.respondHouseholdAction(w, r, "", inviteToHouseholdErrorMessage(err), email)
		return
	}
	app.log().Info("household invitation sent")
	success := "Invitation sent to " + email + ". They will see it the next time they sign in to LeafLab."
	app.respondHouseholdAction(w, r, success, "", "")
}

// handleRespondToInvitation serves POST /household/invitations/{invitation_id}/accept
// and .../decline. The invitee answers either on /household or from the home
// page's invitation banner; the HX-Target names which fragment to swap back.
func (app *App) handleRespondToInvitation(w http.ResponseWriter, r *http.Request) {
	invitationID, err := strconv.ParseInt(r.PathValue("invitation_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	accept := strings.HasSuffix(r.URL.Path, "/accept")
	declined := strings.HasSuffix(r.URL.Path, "/decline")
	if !accept && !declined {
		http.NotFound(w, r)
		return
	}
	fromBanner := r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "household-invitation-banner"

	if _, err := app.api.RespondToInvitation(r.Context(), invitationID, accept); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("household invitation response refused or failed",
			"household_invitation_id", invitationID, "accept", accept, "err", err)
		actionErr := respondToInvitationErrorMessage(err)
		if fromBanner {
			app.respondHomeInvitationBanner(w, r, accept, actionErr)
			return
		}
		app.respondHouseholdAction(w, r, "", actionErr, "")
		return
	}

	app.log().Info("household invitation answered", "household_invitation_id", invitationID, "accept", accept)
	if fromBanner {
		app.respondHomeInvitationBanner(w, r, accept, "")
		return
	}
	if accept {
		app.respondHouseholdAction(w, r, householdAcceptedMessage, "", "")
		return
	}
	app.respondHouseholdAction(w, r, householdDeclinedMessage, "", "")
}

// handleCancelHouseholdInvitation serves POST /household/invitations/{invitation_id}/cancel.
func (app *App) handleCancelHouseholdInvitation(w http.ResponseWriter, r *http.Request) {
	invitationID, err := strconv.ParseInt(r.PathValue("invitation_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := app.api.CancelInvitation(r.Context(), invitationID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("household invitation cancel refused or failed",
			"household_invitation_id", invitationID, "err", err)
		app.respondHouseholdAction(w, r, "", cancelInvitationErrorMessage(err), "")
		return
	}
	app.log().Info("household invitation cancelled", "household_invitation_id", invitationID)
	app.respondHouseholdAction(w, r, householdCancelledMessage, "", "")
}

// handleRemoveHouseholdMember serves POST /household/members/{user_id}/remove.
func (app *App) handleRemoveHouseholdMember(w http.ResponseWriter, r *http.Request) {
	memberID, err := strconv.ParseInt(r.PathValue("user_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := app.api.RemoveMember(r.Context(), memberID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("household member removal refused or failed", "leaflab_user_id", memberID, "err", err)
		app.respondHouseholdAction(w, r, "", removeMemberErrorMessage(err), "")
		return
	}
	app.log().Info("household member removed", "leaflab_user_id", memberID)
	app.respondHouseholdAction(w, r, householdRemovedMessage, "", "")
}

// handleLeaveHousehold serves POST /household/leave: a member leaves, and
// the manager leaving dissolves the household for everyone.
func (app *App) handleLeaveHousehold(w http.ResponseWriter, r *http.Request) {
	success := householdLeftMessage
	if pre, err := app.api.GetHousehold(r.Context()); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetHousehold failed before leaving household", "err", err)
	} else if pre.GetCallerIsManager() {
		success = householdDissolvedMessage
	}

	if _, err := app.api.LeaveHousehold(r.Context()); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("leave household refused or failed", "err", err)
		app.respondHouseholdAction(w, r, "", leaveHouseholdErrorMessage(err), "")
		return
	}
	app.log().Info("household left", "dissolved", success == householdDissolvedMessage)
	app.respondHouseholdAction(w, r, success, "", "")
}

// respondHouseholdAction finishes a household write. An htmx request gets the
// fresh #household-content fragment carrying the outcome; a plain form post
// redirects back to /household with it. inviteEmail is echoed back into the
// invite field so a refused invitation keeps the typed address.
func (app *App) respondHouseholdAction(w http.ResponseWriter, r *http.Request, success, actionErr, inviteEmail string) {
	if r.Header.Get("HX-Request") != "true" {
		target := "/household"
		switch {
		case actionErr != "":
			target += "?error=" + url.QueryEscape(actionErr)
		case success != "":
			target += "?success=" + url.QueryEscape(success)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	data, err := app.freshHouseholdData(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetHousehold failed after household action", "err", err)
		data = pages.HouseholdData{LoadErr: err}
	}
	data.ActionErr = actionErr
	data.ActionSuccess = success
	data.InviteEmail = inviteEmail
	app.writeHouseholdFragment(w, r, pages.HouseholdContent(data))
}

// respondHomeInvitationBanner swaps the home page's invitation banner for its
// outcome. When the answer was refused the fresh invitation is re-rendered
// with the refusal inline, so the invitee can try again.
func (app *App) respondHomeInvitationBanner(w http.ResponseWriter, r *http.Request, accept bool, actionErr string) {
	if actionErr == "" {
		if accept {
			app.writeHouseholdFragment(w, r, pages.HomeInvitationOutcome(householdJoinedHeading, householdJoinedBody, true))
			return
		}
		app.writeHouseholdFragment(w, r, pages.HomeInvitationOutcome(householdDeclinedHeading, householdDeclinedBody, false))
		return
	}

	resp, err := app.api.GetHousehold(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetHousehold failed after invitation response", "err", err)
	}
	if err == nil && resp.GetOwnInvitation() != nil {
		own := resp.GetOwnInvitation()
		app.writeHouseholdFragment(w, r, pages.HomeInvitationBanner(pages.HomeInvitation{
			HouseholdInvitationID: own.GetHouseholdInvitationId(),
			InviterDisplayName:    own.GetInviterDisplayName(),
		}, actionErr))
		return
	}
	if accept {
		app.writeHouseholdFragment(w, r, pages.HomeInvitationOutcome("Invitation not accepted", actionErr, true))
		return
	}
	app.writeHouseholdFragment(w, r, pages.HomeInvitationOutcome("Invitation not declined", actionErr, false))
}

// freshHouseholdData re-reads the caller's household after a write.
func (app *App) freshHouseholdData(ctx context.Context) (pages.HouseholdData, error) {
	resp, err := app.api.GetHousehold(ctx)
	if err != nil {
		return pages.HouseholdData{}, err
	}
	return householdDataFromProto(resp), nil
}

// writeHouseholdFragment renders one swapped-in fragment as the response.
func (app *App) writeHouseholdFragment(w http.ResponseWriter, r *http.Request, component templ.Component) {
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)
	if err := component.Render(r.Context(), w); err != nil {
		app.log().Error("failed to render household fragment", "err", err)
	}
}

// householdDataFromProto projects GetHousehold's response onto the page.
func householdDataFromProto(resp *leaflabapipb.GetHouseholdResponse) pages.HouseholdData {
	data := pages.HouseholdData{
		HasHousehold:       resp.GetHasHousehold(),
		ManagerDisplayName: resp.GetManagerDisplayName(),
		CallerIsManager:    resp.GetCallerIsManager(),
	}
	for _, m := range resp.GetMembers() {
		data.Members = append(data.Members, pages.HouseholdMemberRow{
			LeafLabUserID: m.GetLeaflabUserId(),
			DisplayName:   m.GetDisplayName(),
			IsManager:     m.GetIsManager(),
			Since:         formatShareSince(m.GetSince()),
		})
	}
	for _, inv := range resp.GetInvitations() {
		data.Invitations = append(data.Invitations, householdInvitationRow(inv))
	}
	if own := resp.GetOwnInvitation(); own != nil {
		row := householdInvitationRow(own)
		data.OwnInvitation = &row
	}
	return data
}

func householdInvitationRow(inv *leaflabapipb.HouseholdInvitation) pages.HouseholdInvitationRow {
	return pages.HouseholdInvitationRow{
		HouseholdInvitationID: inv.GetHouseholdInvitationId(),
		InviteeDisplayName:    inv.GetInviteeDisplayName(),
		InviterDisplayName:    inv.GetInviterDisplayName(),
		Since:                 formatShareSince(inv.GetSince()),
	}
}

// householdStatus extracts the gRPC status an API error carries, or nil.
func householdStatus(err error) *status.Status {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) {
		return nil
	}
	return gs.GRPCStatus()
}

// ownerOnlyRefusalPrefix is the start of the one refusal a household member
// gets for an action that stays with the shared item's owner (M17-07).
const ownerOnlyRefusalPrefix = "this action belongs to the owner"

// ownerOnlyRefusalMessage returns the API's "belongs to the owner" message
// when a write was refused because the action belongs to the shared board's or
// location's owner (FR 97f0781c), and false for any other refusal. The UI
// shows that message verbatim instead of its own non-owner wording.
func ownerOnlyRefusalMessage(err error) (string, bool) {
	st := householdStatus(err)
	if st == nil || st.Code() != codes.PermissionDenied {
		return "", false
	}
	if !strings.HasPrefix(st.Message(), ownerOnlyRefusalPrefix) {
		return "", false
	}
	return st.Message(), true
}

// householdLabel words the caller's own household for the share panels and
// confirmations; empty while the caller is in no household.
func householdLabel(resp *leaflabapipb.GetHouseholdResponse) string {
	if resp == nil || !resp.GetHasHousehold() {
		return ""
	}
	if resp.GetCallerIsManager() {
		return "your household"
	}
	if name := strings.TrimSpace(resp.GetManagerDisplayName()); name != "" {
		return name + "'s household"
	}
	return "your household"
}

// createHouseholdErrorMessage turns a CreateHousehold error into what the
// page shows.
func createHouseholdErrorMessage(err error) string {
	st := householdStatus(err)
	if st == nil {
		return "Could not create a household. Try again."
	}
	switch st.Code() {
	case codes.AlreadyExists:
		return "You are already in a household."
	case codes.FailedPrecondition:
		return "Households are not available right now."
	default:
		return "Could not create a household. Try again."
	}
}

// inviteToHouseholdErrorMessage turns an InviteToHousehold error into what
// the invite form shows. InvalidArgument carries the API's single refusal
// message for every bad recipient email (no account, several accounts or an
// unverified email).
func inviteToHouseholdErrorMessage(err error) string {
	st := householdStatus(err)
	if st == nil {
		return "Could not invite that person. Try again."
	}
	switch st.Code() {
	case codes.InvalidArgument:
		return st.Message()
	case codes.PermissionDenied:
		return "Only the household manager can invite someone."
	case codes.AlreadyExists:
		return st.Message()
	case codes.FailedPrecondition:
		return "Households are not available right now."
	default:
		return "Could not invite that person. Try again."
	}
}

// respondToInvitationErrorMessage turns a RespondToInvitation error into what
// the invitation panel or banner shows.
func respondToInvitationErrorMessage(err error) string {
	st := householdStatus(err)
	if st == nil {
		return "Could not respond to the invitation. Try again."
	}
	switch st.Code() {
	case codes.NotFound:
		return "That invitation is no longer open."
	case codes.AlreadyExists:
		return "You are already in a household."
	case codes.FailedPrecondition:
		return "Households are not available right now."
	default:
		return "Could not respond to the invitation. Try again."
	}
}

// cancelInvitationErrorMessage turns a CancelInvitation error into what the
// pending invitations list shows.
func cancelInvitationErrorMessage(err error) string {
	st := householdStatus(err)
	if st == nil {
		return "Could not cancel that invitation. Try again."
	}
	switch st.Code() {
	case codes.PermissionDenied:
		return "Only the household manager can cancel an invitation."
	case codes.NotFound:
		return "That invitation is no longer open."
	case codes.FailedPrecondition:
		return "Households are not available right now."
	default:
		return "Could not cancel that invitation. Try again."
	}
}

// removeMemberErrorMessage turns a RemoveMember error into what the members
// section shows.
func removeMemberErrorMessage(err error) string {
	st := householdStatus(err)
	if st == nil {
		return "Could not remove that member. Try again."
	}
	switch st.Code() {
	case codes.PermissionDenied:
		return "Only the household manager can remove a member."
	case codes.NotFound:
		return "That member is no longer in your household."
	case codes.FailedPrecondition:
		if strings.Contains(st.Message(), "manager cannot be removed") {
			return "The household manager cannot be removed. Leaving dissolves the household."
		}
		return "Households are not available right now."
	default:
		return "Could not remove that member. Try again."
	}
}

// leaveHouseholdErrorMessage turns a LeaveHousehold error into what the leave
// section shows.
func leaveHouseholdErrorMessage(err error) string {
	st := householdStatus(err)
	if st == nil {
		return "Could not leave the household. Try again."
	}
	switch st.Code() {
	case codes.FailedPrecondition:
		return "You are not in a household."
	default:
		return "Could not leave the household. Try again."
	}
}

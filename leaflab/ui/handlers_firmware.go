package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/ui/pages"
)

// handleApproveRelease approves a release for a board and re-renders the board
// page body on the tab the form was on, with any refusal shown in place.
// Without htmx the refusal rides the redirect back to that tab.
func (app *App) handleApproveRelease(w http.ResponseWriter, r *http.Request) {
	boardID, err := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	releaseID, err := strconv.ParseInt(r.FormValue("release_id"), 10, 64)
	if err != nil || releaseID <= 0 {
		http.Error(w, "invalid release_id", http.StatusBadRequest)
		return
	}

	var actionErr string
	if _, err := app.api.ApproveRelease(r.Context(), boardID, releaseID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("approve release refused or failed", "board_id", boardID, "release_id", releaseID, "err", err)
		actionErr = approveReleaseErrorMessage(err)
	}

	tab := pages.BoardTab(r.FormValue("tab"))
	if tab != pages.TabHistory && tab != pages.TabEdit {
		tab = pages.TabOverview
	}
	if r.Header.Get("HX-Request") != "true" {
		target := fmt.Sprintf("/boards/%d?tab=%s", boardID, tab)
		if actionErr != "" {
			target += "&firmware_error=" + url.QueryEscape(actionErr)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	page, ok := app.loadBoardPage(w, r, boardID, tab)
	if !ok {
		return
	}
	page.ActionErr = actionErr
	w.Header().Set("Content-Type", "text/html")
	if err := pages.BoardPage(page).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render board page", "board_id", boardID, "err", err)
	}
}

// approveReleaseErrorMessage is the refusal text the firmware panel shows.
// errors.As keeps the API's own message; see placeSensorErrorMessage.
func approveReleaseErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) || gs.GRPCStatus() == nil {
		return "Failed to approve release: " + err.Error()
	}
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return refusal
	}
	if st := gs.GRPCStatus(); st.Code() != codes.PermissionDenied {
		return st.Message()
	}
	return "You do not own this board."
}

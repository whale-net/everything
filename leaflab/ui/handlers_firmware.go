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

// handleApproveRelease approves a release for a board and re-renders the
// firmware panel, with any refusal shown in place. Without htmx the refusal
// rides the redirect back to the board page.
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

	if r.Header.Get("HX-Request") != "true" {
		target := fmt.Sprintf("/boards/%d", boardID)
		if actionErr != "" {
			target += "?firmware_error=" + url.QueryEscape(actionErr)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	fwStatus, err := app.api.GetBoardFirmwareStatus(r.Context(), boardID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("GetBoardFirmwareStatus failed after approval attempt", "board_id", boardID, "err", err)
	}
	w.Header().Set("Content-Type", "text/html")
	if err := pages.BoardFirmwarePanel(boardID, fwStatus, actionErr).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render board firmware panel", "board_id", boardID, "err", err)
	}
}

// approveReleaseErrorMessage is the refusal text the firmware panel shows.
// errors.As keeps the API's own message; see placeSensorErrorMessage.
func approveReleaseErrorMessage(err error) string {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) || gs.GRPCStatus() == nil {
		return "Failed to approve release: " + err.Error()
	}
	if st := gs.GRPCStatus(); st.Code() != codes.PermissionDenied {
		return st.Message()
	}
	return "You do not own this board."
}

package main

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/ui/pages"
)

const (
	enrolmentPanelID = "enrolment-code-panel"
	repairPanelID    = "repair-code-panel"
)

// handleCreateEnrolmentCode issues a one-time enrolment code and swaps the
// code panel in place. The code is rendered once and never logged.
func (app *App) handleCreateEnrolmentCode(w http.ResponseWriter, r *http.Request) {
	resp, err := app.api.CreateEnrolmentCode(r.Context())
	if err != nil {
		if app.redirectIfUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("create enrolment code failed", "code", status.Code(err).String())
		renderCodePanel(w, r, pages.CodePanel(enrolmentPanelID, "/enrolment-codes", "Add a board (create enrolment code)", "", "", "Could not create a code. Try again."))
		return
	}
	app.log().Info("enrolment code issued")
	renderCodePanel(w, r, pages.CodePanel(enrolmentPanelID, "/enrolment-codes", "Create another code", resp.GetCode(), formatExpiry(resp.GetExpiresAt().AsTime()), ""))
}

// handleCreateRepairCode issues a re-pair code for a board the caller owns.
func (app *App) handleCreateRepairCode(w http.ResponseWriter, r *http.Request) {
	boardID, parseErr := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}
	postURL := fmt.Sprintf("/boards/%d/repair-code", boardID)
	const label = "Re-pair this board (create re-pair code)"

	resp, err := app.api.CreateRepairCode(r.Context(), boardID)
	if err != nil {
		if app.redirectIfUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("create re-pair code refused or failed", "board_id", boardID, "code", status.Code(err).String())
		msg := "Could not create a re-pair code. Try again."
		switch status.Code(err) {
		case codes.PermissionDenied:
			msg = "Only this board's owner can create a re-pair code."
		case codes.NotFound:
			msg = "Board not found."
		}
		renderCodePanel(w, r, pages.CodePanel(repairPanelID, postURL, label, "", "", msg))
		return
	}
	app.log().Info("re-pair code issued", "board_id", boardID)
	renderCodePanel(w, r, pages.CodePanel(repairPanelID, postURL, "Create another code", resp.GetCode(), formatExpiry(resp.GetExpiresAt().AsTime()), ""))
}

// redirectIfUnauthenticated sends an unauthenticated caller through the
// login flow and reports whether it did.
func (app *App) redirectIfUnauthenticated(w http.ResponseWriter, r *http.Request, err error) bool {
	if status.Code(err) != codes.Unauthenticated {
		return false
	}
	loginURL := fmt.Sprintf("/auth/login?next=%s", r.URL.RequestURI())
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", loginURL)
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}
	http.Redirect(w, r, loginURL, http.StatusSeeOther)
	return true
}

// renderCodePanel writes the panel fragment, uncacheable since it may carry
// a one-time code.
func renderCodePanel(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = c.Render(r.Context(), w)
}

func formatExpiry(t time.Time) string {
	return t.UTC().Format("15:04 MST")
}

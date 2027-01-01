package main

import (
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// supportAccessNotFound reports whether err is the API refusing a caller who
// is not an admin web sign-in (or an access that is not there). The support
// page answers not-found for both, so a non-admin learns nothing.
func supportAccessNotFound(err error) bool {
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	return st.Code() == codes.PermissionDenied || st.Code() == codes.NotFound
}

func (app *App) renderSupportStartPage(w http.ResponseWriter, r *http.Request, d pages.SupportStartData) {
	user := htmxauth.GetUser(r.Context())
	layoutData := components.LayoutData{
		Title:     "Support Access",
		User:      user,
		IsAdmin:   true,
		SetupHelp: app.setupHelpOffered(),
	}
	if err := RenderTempl(w, r, "Support Access", pages.SupportStart(layoutData, d)); err != nil {
		app.log().Error("failed to render support access page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSupportAccessPage serves the admin-only support access page at
// GET /admin/support. Non-admins get not-found, decided by the API's
// PermissionDenied rather than any local role check.
func (app *App) handleSupportAccessPage(w http.ResponseWriter, r *http.Request) {
	activeResp, err := app.api.GetActiveSupportAccess(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if supportAccessNotFound(err) {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetActiveSupportAccess failed", "err", err)
		app.renderSupportStartPage(w, r, pages.SupportStartData{LoadErr: err})
		return
	}

	d := pages.SupportStartData{
		Active:  activeResp.GetSupportAccess(),
		Query:   strings.TrimSpace(r.URL.Query().Get("q")),
		Started: r.URL.Query().Get("started") == "1",
	}
	if d.Query != "" {
		searchResp, searchErr := app.api.FindSupportUsers(r.Context(), d.Query)
		if searchErr != nil {
			if app.redirectToLoginOnUnauthenticated(w, r, searchErr) {
				return
			}
			if supportAccessNotFound(searchErr) {
				http.NotFound(w, r)
				return
			}
			app.log().Warn("FindSupportUsers failed", "err", searchErr)
			d.ActionErr = "Could not search users. Try again."
		} else {
			d.Searched = true
			d.Results = searchResp.GetUsers()
		}
	}
	app.renderSupportStartPage(w, r, d)
}

// handleSupportAccessStart handles POST /admin/support (pick a user, enter a
// reason, confirm). Without a reason or confirmation, or for a non-admin,
// nothing starts.
func (app *App) handleSupportAccessStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	targetID, parseErr := strconv.ParseInt(r.FormValue("target_user_id"), 10, 64)
	if parseErr != nil || targetID <= 0 {
		http.Error(w, "choose a user", http.StatusBadRequest)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		app.renderSupportStartPage(w, r, pages.SupportStartData{
			ActionErr:      "Enter a reason for the support access.",
			SelectedUserID: targetID,
		})
		return
	}
	if r.FormValue("confirm") != "1" {
		app.renderSupportStartPage(w, r, pages.SupportStartData{
			ActionErr:      "Confirm that the user will see this at their next web sign-in.",
			SelectedUserID: targetID,
			Reason:         reason,
		})
		return
	}

	if _, err := app.api.StartSupportAccess(r.Context(), targetID, reason); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if supportAccessNotFound(err) {
			http.NotFound(w, r)
			return
		}
		actionErr := "Could not start support access. Try again."
		if st, ok := status.FromError(err); ok {
			switch st.Code() {
			case codes.InvalidArgument:
				actionErr = "Enter a reason for the support access."
			case codes.FailedPrecondition:
				actionErr = "You already have an active support access. End it before starting a new one."
			}
		}
		app.log().Info("start support access refused or failed", "target_user_id", targetID, "err", err)
		app.renderSupportStartPage(w, r, pages.SupportStartData{
			ActionErr:      actionErr,
			SelectedUserID: targetID,
			Reason:         reason,
		})
		return
	}

	http.Redirect(w, r, "/admin/support?started=1", http.StatusSeeOther)
}

// handleSupportAccessEnd handles POST /admin/support/{id}/end.
func (app *App) handleSupportAccessEnd(w http.ResponseWriter, r *http.Request) {
	accessID, parseErr := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if parseErr != nil || accessID <= 0 {
		http.NotFound(w, r)
		return
	}
	if _, err := app.api.EndSupportAccess(r.Context(), accessID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if supportAccessNotFound(err) {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("EndSupportAccess failed", "support_access_id", accessID, "err", err)
		app.renderSupportStartPage(w, r, pages.SupportStartData{
			ActionErr: "Could not end support access. Try again.",
		})
		return
	}
	http.Redirect(w, r, "/admin/support", http.StatusSeeOther)
}

package main

import (
	"net/http"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handleSensorTimeline serves "/boards/{board_id}/timeline?sensors=all", open
// to owners and non-owners alike.
func (app *App) handleSensorTimeline(w http.ResponseWriter, r *http.Request) {
	boardID, parseErr := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	resp, err := app.api.GetBoardSensorTimeline(r.Context(), boardID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		// The client wraps the gRPC status; status.FromError unwraps it.
		if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetBoardSensorTimeline failed", "board_id", boardID, "err", err)
	}

	tz, loc := app.userTimeZone(r.Context())
	// A view-only share hides location and wiring; a household board share
	// shows them but still names the owner (M17-08).
	sharedView := resp.GetAccessLevel() == "view" && supportViewFromContext(r.Context()) == nil
	sharedBy := ""
	if err == nil && supportViewFromContext(r.Context()) == nil {
		if sharedView || app.sharedBoardIDs(r.Context())[boardID] {
			sharedBy = resp.GetOwnerDisplayName()
		}
	}
	page := pages.SensorTimelinePage{
		BoardID:  boardID,
		Timeline: resp,
		LoadErr:  err,
		ShowAll:  showAllSensors(r),
		Location: loc,
		TimeZone: tz,
		Now:      time.Now(),
		Shared:   sharedView,
		SharedBy: sharedBy,
		SupportPrefix: func() string {
			if sv := supportViewFromContext(r.Context()); sv != nil {
				return sv.Prefix
			}
			return ""
		}(),
	}
	layoutData := app.supportLayout(r.Context(), components.LayoutData{Title: "Sensor timeline", User: htmxauth.GetUser(r.Context()), SetupHelp: app.setupHelpOffered(), SupportNotice: app.supportNotice(r.Context())})
	if renderErr := RenderTempl(w, r, "Sensor timeline", pages.SensorTimeline(layoutData, page)); renderErr != nil {
		app.log().Error("failed to render sensor timeline page", "board_id", boardID, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

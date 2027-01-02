package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/ui/pages"
)

// handleRetireSensor retires a sensor and re-renders the board's edit view.
func (app *App) handleRetireSensor(w http.ResponseWriter, r *http.Request) {
	sensorID, err := strconv.ParseInt(r.PathValue("sensor_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	boardID, err := strconv.ParseInt(r.FormValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var retireErr string
	if err := app.api.RetireSensor(r.Context(), sensorID); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Info("retire sensor refused or failed", "sensor_id", sensorID, "board_id", boardID, "err", err)
		retireErr = retireSensorErrorMessage(err)
	}

	if r.Header.Get("HX-Request") != "true" {
		target := fmt.Sprintf("/boards/%d?tab=edit", boardID)
		if retireErr != "" {
			target += "&retire_error=" + url.QueryEscape(retireErr)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	page, ok := app.loadBoardPage(w, r, boardID, pages.TabEdit)
	if !ok {
		return
	}
	page.RetireErr = retireErr
	w.Header().Set("Content-Type", "text/html")
	if err := pages.BoardPage(page).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render board page", "board_id", boardID, "err", err)
	}
}

func retireSensorErrorMessage(err error) string {
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return refusal
	}
	switch status.Code(err) {
	case codes.PermissionDenied:
		return "You do not own this board."
	case codes.NotFound:
		return "Sensor not found."
	default:
		return "Could not retire the sensor. Try again."
	}
}

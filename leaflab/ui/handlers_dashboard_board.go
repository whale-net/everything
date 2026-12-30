package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const boardDashboardMaxPoints = uint32(2000)

func boardDashboardTitle(boardID int64, series []*leaflabapipb.ReadingSeries, sensors []*leaflabapipb.SensorSummary) string {
	for _, s := range series {
		if name := strings.TrimSpace(s.GetBoardName()); name != "" {
			return name + " Dashboard"
		}
	}
	for _, s := range sensors {
		if name := strings.TrimSpace(s.GetBoardName()); name != "" {
			return name + " Dashboard"
		}
	}
	return fmt.Sprintf("Board %d Dashboard", boardID)
}

// handleBoardDashboard serves GET /boards/{board_id}/dashboard, charting
// every sensor of the board with readings in the selected range regardless of
// where those readings were taken, alongside any currently attached sensors
// that have no readings in the range.
func (app *App) handleBoardDashboard(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	boardID, parseErr := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	tz, loc := app.userTimeZone(r.Context())
	rng, err := ParseDashboardRange(r, loc, time.Now().UTC())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rng.NeedsRedirect {
		http.Redirect(w, r, rng.CanonicalURL, http.StatusSeeOther)
		return
	}

	readingsResp, readingsErr := FetchAllSeries(r.Context(), app.api, &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			BoardIds: []int64{boardID},
		},
		From:      timestamppb.New(rng.From),
		To:        timestamppb.New(rng.To),
		MaxPoints: boardDashboardMaxPoints,
		TimeZone:  tz,
		PageSize:  defaultDashboardPageSize,
	})
	if readingsErr != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, readingsErr) {
			return
		}
		if st, ok := status.FromError(readingsErr); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("QueryReadings failed for board dashboard", "board_id", boardID, "err", readingsErr)
	}

	var (
		sensors []*leaflabapipb.SensorSummary
		charts  []pages.DashboardChart
		silent  []pages.SilentSensor
		notices []string
	)
	if readingsErr == nil {
		sensorsResp, sensorsErr := app.api.ListSensors(r.Context(), &leaflabapipb.ListSensorsRequest{
			BoardId: &boardID,
		})
		if sensorsErr != nil {
			if app.redirectToLoginOnUnauthenticated(w, r, sensorsErr) {
				return
			}
			app.log().Warn("ListSensors failed for board dashboard", "board_id", boardID, "err", sensorsErr)
		} else {
			sensors = sensorsResp.GetSensors()
		}

		charts = BuildDashboardCharts(readingsResp.GetSeries(), nil, rng.From.Unix(), rng.To.Unix(), tz)
		silent = ToSilentSensorViews(FindSilentSensors(sensors, readingsResp.GetSeries()))
		if readingsResp.GetExcludedInvalidCount() > 0 {
			notices = append(notices, fmt.Sprintf("Excluded %d invalid readings.", readingsResp.GetExcludedInvalidCount()))
		}
	}

	title := boardDashboardTitle(boardID, readingsResp.GetSeries(), sensors)
	model := pages.DashboardPageModel{
		Layout: components.LayoutData{
			Title: title,
			User:  user,
		},
		Title:         title,
		BackHref:      fmt.Sprintf("/boards/%d", boardID),
		BackLabel:     "Back to board",
		BasePath:      fmt.Sprintf("/boards/%d/dashboard", boardID),
		From:          rng.From.Unix(),
		To:            rng.To.Unix(),
		TimeZone:      tz,
		ActivePreset:  rng.ActivePreset,
		Charts:        charts,
		SilentSensors: silent,
		Notices:       notices,
		LoadErr:       readingsErr,
	}

	if renderErr := RenderTempl(w, r, "BoardDashboard", pages.DashboardPage(model)); renderErr != nil {
		app.log().Error("failed to render board dashboard", "board_id", boardID, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

package main

import (
	"fmt"
	"net/http"
	"net/url"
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

// boardDashboardSeries drops the series of sensors that are not active. With
// showAll, inactive sensors stay, their names marked; retired ones never do.
// The second result is the inactive sensors that have readings in the range.
func boardDashboardSeries(series []*leaflabapipb.ReadingSeries, sensors []*leaflabapipb.SensorSummary, showAll bool, sharedBoards map[int64]bool) ([]*leaflabapipb.ReadingSeries, []pages.InactiveSensor) {
	states := make(map[int64]leaflabapipb.SensorState, len(sensors))
	owners := make(map[int64]string, len(sensors))
	shared := make(map[int64]bool, len(sensors))
	for _, s := range sensors {
		states[s.GetSensorId()] = s.GetState()
		owners[s.GetSensorId()] = s.GetOwnerDisplayName()
		shared[s.GetSensorId()] = s.GetAccessLevel() == "view" || sharedBoards[s.GetBoardId()]
	}

	var (
		shown    []*leaflabapipb.ReadingSeries
		inactive []pages.InactiveSensor
	)
	listed := make(map[int64]bool)
	for _, s := range series {
		switch states[s.GetSensorId()] {
		case leaflabapipb.SensorState_SENSOR_STATE_RETIRED:
			continue
		case leaflabapipb.SensorState_SENSOR_STATE_INACTIVE:
			if len(s.GetPoints()) == 0 {
				continue
			}
			name := strings.TrimSpace(s.GetSensorName())
			if name == "" {
				name = fmt.Sprintf("Sensor %d", s.GetSensorId())
			}
			// A sensor whose unit changed has one series per unit.
			if !listed[s.GetSensorId()] {
				listed[s.GetSensorId()] = true
				inactive = append(inactive, pages.InactiveSensor{
					SensorID:         s.GetSensorId(),
					Name:             name,
					OwnerDisplayName: owners[s.GetSensorId()],
					Shared:           shared[s.GetSensorId()],
				})
			}
			if !showAll {
				continue
			}
			s.SensorName = name + " (inactive)"
		}
		shown = append(shown, s)
	}
	return shown, inactive
}

// boardDashboardToggleHref is the dashboard's address with inactive sensors
// switched on or off, keeping the rest of the query.
func boardDashboardToggleHref(basePath string, query url.Values, showAll bool) string {
	q := url.Values{}
	for k, vs := range query {
		q[k] = vs
	}
	if showAll {
		q.Del("sensors")
	} else {
		q.Set("sensors", "all")
	}
	if len(q) == 0 {
		return basePath
	}
	return basePath + "?" + q.Encode()
}

// handleBoardDashboard serves GET /boards/{board_id}/dashboard, charting the
// board's active sensors with readings in the selected range regardless of
// where those readings were taken, and listing the active sensors that have
// none. ?sensors=all adds inactive sensors that have readings in the range.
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
		From:          timestamppb.New(rng.From),
		To:            timestamppb.New(rng.To),
		MaxPoints:     boardDashboardMaxPoints,
		TimeZone:      tz,
		IncludeShared: true,
		PageSize:      defaultDashboardPageSize,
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

	basePath := fmt.Sprintf("/boards/%d/dashboard", boardID)
	backHref := fmt.Sprintf("/boards/%d", boardID)
	if sv := supportViewFromContext(r.Context()); sv != nil {
		basePath = sv.Prefix + basePath
		backHref = sv.Prefix + backHref
	}
	showAll := showAllSensors(r)
	sharedBoards := app.sharedBoardIDs(r.Context())

	var (
		sensors []*leaflabapipb.SensorSummary
		charts  []pages.DashboardChart
		silent  []pages.SilentSensor
		notices []string
		toggle  *pages.InactiveToggle
	)
	if readingsErr == nil {
		sensorsResp, sensorsErr := app.api.ListSensors(r.Context(), &leaflabapipb.ListSensorsRequest{
			BoardId:       &boardID,
			IncludeShared: true,
		})
		if sensorsErr != nil {
			if app.redirectToLoginOnUnauthenticated(w, r, sensorsErr) {
				return
			}
			app.log().Warn("ListSensors failed for board dashboard", "board_id", boardID, "err", sensorsErr)
			notices = append(notices, "Could not load sensor states, so charts include every sensor.")
		} else {
			sensors = sensorsResp.GetSensors()
		}

		series, inactive := boardDashboardSeries(readingsResp.GetSeries(), sensors, showAll, sharedBoards)
		if len(inactive) > 0 {
			toggle = &pages.InactiveToggle{
				ShowAll: showAll,
				Href:    boardDashboardToggleHref(basePath, r.URL.Query(), showAll),
				Sensors: inactive,
			}
		}
		charts = BuildDashboardChartsFor(series, nil, rng.From.Unix(), rng.To.Unix(), tz, sharedBoards)
		silent = ToSilentSensorViewsFor(FindSilentSensors(sensors, readingsResp.GetSeries()), sharedBoards)
		if readingsResp.GetExcludedInvalidCount() > 0 {
			notices = append(notices, fmt.Sprintf("Excluded %d invalid readings.", readingsResp.GetExcludedInvalidCount()))
		}
	}

	title := boardDashboardTitle(boardID, readingsResp.GetSeries(), sensors)
	model := pages.DashboardPageModel{
		Layout: app.supportLayout(r.Context(), components.LayoutData{
			Title:         title,
			User:          user,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(r.Context()),
		}),
		Title:         title,
		BackHref:      backHref,
		BackLabel:     "Back to board",
		BasePath:      basePath,
		From:          rng.From.Unix(),
		To:            rng.To.Unix(),
		TimeZone:      tz,
		ActivePreset:  rng.ActivePreset,
		Charts:        charts,
		SilentSensors: silent,
		Inactive:      toggle,
		Notices:       notices,
		BaseQuery:     r.URL.Query(),
		LoadErr:       readingsErr,
	}

	if renderErr := RenderTempl(w, r, "BoardDashboard", pages.DashboardPage(model)); renderErr != nil {
		app.log().Error("failed to render board dashboard", "board_id", boardID, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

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

// handleLocationDashboard serves GET /regions/{region_id}/dashboard.
// It charts every sensor with readings in the region (or its descendants)
// across the selected range using paged QueryReadings, overlays server-computed
// GROUPING_AVERAGE series from a separate unpaged query (never computed in the
// UI from per-sensor pages), and lists current sensors in the region with no
// readings in the range.
func (app *App) handleLocationDashboard(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	regionID, parseErr := strconv.ParseInt(r.PathValue("region_id"), 10, 64)
	if parseErr != nil || regionID <= 0 {
		http.NotFound(w, r)
		return
	}

	ctx := r.Context()
	tz, loc := app.userTimeZone(ctx)

	basePath := fmt.Sprintf("/regions/%d/dashboard", regionID)
	backHref := fmt.Sprintf("/regions/%d", regionID)
	if sv := supportViewFromContext(ctx); sv != nil {
		basePath = sv.Prefix + basePath
		backHref = sv.Prefix + backHref
	}
	title := "Location Dashboard"

	treeResp, treeErr := app.api.GetRegionTree(ctx, regionID)
	if treeErr != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, treeErr) {
			return
		}
		if st, ok := status.FromError(treeErr); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetRegionTree failed for location dashboard", "region_id", regionID, "err", treeErr)
		app.renderLocationDashboardError(w, r, user, title, backHref, basePath, tz, treeErr)
		return
	}
	if regions := treeResp.GetRegions(); len(regions) > 0 {
		if name := strings.TrimSpace(regions[0].GetName()); name != "" {
			title = name + " Dashboard"
		}
	}

	rng, rngErr := ParseDashboardRange(r, loc, time.Now())
	if rngErr != nil {
		http.Error(w, rngErr.Error(), http.StatusBadRequest)
		return
	}
	if rng.NeedsRedirect {
		http.Redirect(w, r, rng.CanonicalURL, http.StatusSeeOther)
		return
	}

	seriesReq := &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			RegionIds: []int64{regionID},
		},
		From:          timestamppb.New(rng.From),
		To:            timestamppb.New(rng.To),
		MaxPoints:     sensorHistoryMaxPoints,
		TimeZone:      rng.TimeZone,
		Grouping:      leaflabapipb.Grouping_GROUPING_PER_SENSOR,
		IncludeShared: true,
		PageSize:      defaultDashboardPageSize,
	}
	seriesResp, seriesErr := FetchAllSeries(ctx, app.api, seriesReq)
	if seriesErr != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, seriesErr) {
			return
		}
		app.log().Warn("QueryReadings (per-sensor) failed for location dashboard", "region_id", regionID, "err", seriesErr)
		app.renderLocationDashboardError(w, r, user, title, backHref, basePath, rng.TimeZone, seriesErr)
		return
	}

	// Separate unpaged average query so the server aggregates across all sensors
	// in the region rather than the UI averaging paged per-sensor responses.
	avgReq := &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			RegionIds: []int64{regionID},
		},
		From:          timestamppb.New(rng.From),
		To:            timestamppb.New(rng.To),
		MaxPoints:     sensorHistoryMaxPoints,
		TimeZone:      rng.TimeZone,
		Grouping:      leaflabapipb.Grouping_GROUPING_AVERAGE,
		IncludeShared: true,
	}
	var notices []string
	var avgSeries []*leaflabapipb.ReadingSeries
	avgResp, avgErr := app.api.QueryReadings(ctx, avgReq)
	if avgErr != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, avgErr) {
			return
		}
		app.log().Warn("QueryReadings (GROUPING_AVERAGE) failed for location dashboard", "region_id", regionID, "err", avgErr)
		notices = append(notices, "Failed to load group average lines.")
	} else {
		avgSeries = avgResp.GetSeries()
		if avgResp.GetKeptApart() {
			notices = append(notices, "Some incompatible series were kept separate in the average calculation.")
		}
	}

	sensorsResp, sensorsErr := app.api.ListSensors(ctx, &leaflabapipb.ListSensorsRequest{
		RegionId:      &regionID,
		IncludeShared: true,
	})
	if sensorsErr != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, sensorsErr) {
			return
		}
		app.log().Warn("ListSensors failed for location dashboard", "region_id", regionID, "err", sensorsErr)
		notices = append(notices, "Failed to load silent sensors list.")
	}

	if n := seriesResp.GetExcludedInvalidCount(); n > 0 {
		notices = append(notices, fmt.Sprintf("%d readings were marked invalid and left out.", n))
	}
	if seriesResp.GetPlacementInferred() {
		notices = append(notices, "Some sensor placements were inferred rather than recorded at reading time.")
	}

	sharedBoards := app.sharedBoardIDs(ctx)
	charts := BuildDashboardChartsFor(seriesResp.GetSeries(), avgSeries, rng.From.Unix(), rng.To.Unix(), rng.TimeZone, sharedBoards)
	silent := FindSilentSensors(sensorsResp.GetSensors(), seriesResp.GetSeries())

	model := pages.DashboardPageModel{
		Layout: app.supportLayout(r.Context(), components.LayoutData{
			Title:         title,
			User:          user,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(r.Context()),
		}),
		Title:         title,
		Subtitle:      "Location dashboard",
		BackHref:      backHref,
		BackLabel:     "Back to location",
		BasePath:      basePath,
		From:          rng.From.Unix(),
		To:            rng.To.Unix(),
		TimeZone:      rng.TimeZone,
		ActivePreset:  rng.ActivePreset,
		Charts:        charts,
		SilentSensors: ToSilentSensorViewsFor(silent, sharedBoards),
		Notices:       notices,
		BaseQuery:     r.URL.Query(),
	}
	if renderErr := RenderTempl(w, r, title, pages.DashboardPage(model)); renderErr != nil {
		app.log().Error("failed to render location dashboard", "region_id", regionID, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (app *App) renderLocationDashboardError(
	w http.ResponseWriter,
	r *http.Request,
	user *htmxauth.UserInfo,
	title, backHref, basePath, tz string,
	loadErr error,
) {
	model := pages.DashboardPageModel{
		Layout: app.supportLayout(r.Context(), components.LayoutData{
			Title:         title,
			User:          user,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(r.Context()),
		}),
		Title:     title,
		Subtitle:  "Location dashboard",
		BackHref:  backHref,
		BackLabel: "Back to location",
		BasePath:  basePath,
		TimeZone:  tz,
		BaseQuery: r.URL.Query(),
		LoadErr:   loadErr,
	}
	if renderErr := RenderTempl(w, r, title, pages.DashboardPage(model)); renderErr != nil {
		app.log().Error("failed to render location dashboard error page", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

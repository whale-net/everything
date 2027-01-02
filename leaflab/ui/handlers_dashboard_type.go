package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

func (app *App) resolveDashboardLocation(w http.ResponseWriter, r *http.Request) (*time.Location, bool) {
	resp, err := app.api.GetUserSettings(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return nil, false
		}
		app.log().Warn("GetUserSettings failed; defaulting to UTC", "err", err)
		return time.UTC, true
	}
	tz := strings.TrimSpace(resp.GetTimeZone())
	if tz == "" {
		return time.UTC, true
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		app.log().Warn("invalid saved time zone; defaulting to UTC", "time_zone", tz, "err", err)
		return time.UTC, true
	}
	return loc, true
}

// handleSensorTypePicker serves "GET /dashboards/types".
func (app *App) handleSensorTypePicker(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	model := pages.DashboardTypePickerModel{
		Layout: app.supportLayout(r.Context(), components.LayoutData{
			Title:         "Sensor Type Dashboards",
			User:          user,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(r.Context()),
		}),
	}

	resp, err := app.api.ListSensorTypes(r.Context())
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("ListSensorTypes failed", "err", err)
		model.LoadErr = err
	} else {
		model.SensorTypes = resp.GetSensorTypes()
	}

	if renderErr := RenderTempl(w, r, "DashboardTypePicker", pages.DashboardTypePicker(model)); renderErr != nil {
		app.log().Error("failed to render sensor-type dashboard picker", "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSensorTypeDashboard serves "GET /dashboards/types/{sensor_type}".
func (app *App) handleSensorTypeDashboard(w http.ResponseWriter, r *http.Request) {
	sensorType := strings.TrimSpace(r.PathValue("sensor_type"))
	if sensorType == "" {
		http.NotFound(w, r)
		return
	}

	loc, ok := app.resolveDashboardLocation(w, r)
	if !ok {
		return
	}

	dr, err := ParseDashboardRange(r, loc, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if dr.NeedsRedirect {
		http.Redirect(w, r, dr.CanonicalURL, http.StatusSeeOther)
		return
	}

	user := htmxauth.GetUser(r.Context())
	title := fmt.Sprintf("%s Dashboard", sensorType)
	prefix := ""
	if sv := supportViewFromContext(r.Context()); sv != nil {
		prefix = sv.Prefix
	}
	model := pages.DashboardPageModel{
		Layout: app.supportLayout(r.Context(), components.LayoutData{
			Title:         title,
			User:          user,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(r.Context()),
		}),
		Title:        title,
		Subtitle:     "Every sensor of this type across all locations and boards",
		BackHref:     prefix + "/dashboards/types",
		BackLabel:    "Sensor Types",
		BasePath:     prefix + "/dashboards/types/" + url.PathEscape(sensorType),
		From:         dr.From.Unix(),
		To:           dr.To.Unix(),
		TimeZone:     dr.TimeZone,
		ActivePreset: dr.ActivePreset,
		BaseQuery:    r.URL.Query(),
	}

	readingsResp, err := FetchAllSeries(r.Context(), app.api, &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			SensorTypes: []string{sensorType},
		},
		From:          timestamppb.New(dr.From),
		To:            timestamppb.New(dr.To),
		MaxPoints:     sensorHistoryMaxPoints,
		TimeZone:      dr.TimeZone,
		IncludeShared: true,
	})
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		app.log().Warn("QueryReadings failed for sensor-type dashboard", "sensor_type", sensorType, "err", err)
		model.LoadErr = err
	} else {
		var members []*leaflabapipb.SensorSummary
		sensorsResp, sensorsErr := app.api.ListSensors(r.Context(), &leaflabapipb.ListSensorsRequest{
			SensorType:    &sensorType,
			IncludeShared: true,
		})
		if sensorsErr != nil {
			if app.redirectToLoginOnUnauthenticated(w, r, sensorsErr) {
				return
			}
			app.log().Warn("ListSensors failed for sensor-type dashboard", "sensor_type", sensorType, "err", sensorsErr)
		} else {
			members = sensorsResp.GetSensors()
		}

		sharedBoards := app.sharedBoardIDs(r.Context())
		model.Charts = BuildDashboardChartsFor(readingsResp.GetSeries(), nil, dr.From.Unix(), dr.To.Unix(), dr.TimeZone, sharedBoards)
		model.SilentSensors = ToSilentSensorViewsFor(FindSilentSensors(members, readingsResp.GetSeries()), sharedBoards)
	}

	if renderErr := RenderTempl(w, r, "SensorTypeDashboard", pages.DashboardPage(model)); renderErr != nil {
		app.log().Error("failed to render sensor-type dashboard", "sensor_type", sensorType, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

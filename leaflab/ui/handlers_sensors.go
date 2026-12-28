package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const (
	defaultHistoryPreset   = "24h"
	sensorHistoryMaxPoints = uint32(2000)
)

var presetDurations = map[string]time.Duration{
	"1h":  time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

func presetRange(preset string, now time.Time) (from, to time.Time, ok bool) {
	d, ok := presetDurations[preset]
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	return now.Add(-d), now, true
}

func parseHistoryRange(query url.Values, now time.Time, allowDefault bool) (from, to time.Time, errMsg string) {
	if preset := query.Get("preset"); preset != "" {
		var ok bool
		from, to, ok = presetRange(preset, now)
		if !ok {
			return time.Time{}, time.Time{}, fmt.Sprintf("unknown preset %q", preset)
		}
		return from, to, ""
	}
	fromStr := query.Get("from")
	toStr := query.Get("to")
	if fromStr != "" || toStr != "" {
		fromUnix, fromErr := strconv.ParseInt(fromStr, 10, 64)
		toUnix, toErr := strconv.ParseInt(toStr, 10, 64)
		if fromErr != nil || toErr != nil {
			return time.Time{}, time.Time{}, "from and to (unix seconds) query params are required"
		}
		return time.Unix(fromUnix, 0).UTC(), time.Unix(toUnix, 0).UTC(), ""
	}
	if allowDefault {
		from, to, _ = presetRange(defaultHistoryPreset, now)
		return from, to, ""
	}
	return time.Time{}, time.Time{}, "either preset or from/to (unix seconds) query params are required"
}

func buildQueryReadingsRequest(sensorID int64, from, to time.Time) *leaflabapipb.QueryReadingsRequest {
	return &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			SensorIds: []int64{sensorID},
		},
		From:      timestamppb.New(from),
		To:        timestamppb.New(to),
		MaxPoints: sensorHistoryMaxPoints,
	}
}

func formatBucketWidth(d time.Duration) string {
	switch {
	case d >= 24*time.Hour && d%(24*time.Hour) == 0:
		return pluralizeUnit(int(d/(24*time.Hour)), "day")
	case d >= time.Hour && d%time.Hour == 0:
		return pluralizeUnit(int(d/time.Hour), "hour")
	case d >= time.Minute && d%time.Minute == 0:
		return pluralizeUnit(int(d/time.Minute), "minute")
	default:
		return pluralizeUnit(int(d/time.Second), "second")
	}
}

func pluralizeUnit(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

func toTimeSeriesData(sensorName, unit string, from, to time.Time, resp *leaflabapipb.QueryReadingsResponse) components.TimeSeriesData {
	resFrom := from.Unix()
	if resp.GetFrom() != nil {
		resFrom = resp.GetFrom().AsTime().Unix()
	}
	resTo := to.Unix()
	if resp.GetTo() != nil {
		resTo = resp.GetTo().AsTime().Unix()
	}
	tz := resp.GetTimeZone()
	if tz == "" {
		tz = "UTC"
	}
	bucketed := resp.GetBucketWidth() != nil && resp.GetBucketWidth().AsDuration() > 0

	var notices []string
	if n := resp.GetExcludedInvalidCount(); n > 0 {
		notices = append(notices, fmt.Sprintf("%d readings in this range were marked invalid and left out.", n))
	}
	if bucketed {
		notices = append(notices, fmt.Sprintf("Bucketed into %s averages; shaded band shows lowest and highest.", formatBucketWidth(resp.GetBucketWidth().AsDuration())))
	}

	var series []components.TimeSeries
	for _, s := range resp.GetSeries() {
		label := s.GetLabel()
		if label == "" {
			label = sensorName
		}
		sUnit := s.GetUnit()
		if sUnit == "" {
			sUnit = unit
		}
		points := make([]components.TimeSeriesPoint, 0, len(s.GetPoints()))
		for _, p := range s.GetPoints() {
			points = append(points, components.TimeSeriesPoint{
				T:         p.GetTime().AsTime().Unix(),
				V:         p.GetAverage(),
				Min:       p.GetMin(),
				Max:       p.GetMax(),
				Count:     p.GetCount(),
				GapBefore: p.GetGapBefore(),
			})
		}
		series = append(series, components.TimeSeries{
			Label:  label,
			Unit:   sUnit,
			Points: points,
		})
	}

	return components.TimeSeriesData{
		From:     resFrom,
		To:       resTo,
		TimeZone: tz,
		Bucketed: bucketed,
		Series:   series,
		Notices:  notices,
	}
}

// handleSensorHistory serves "/sensors/{sensor_id}/history". It loads the
// requested range (defaulting to 24h) via QueryReadings on leaflab-api with
// the signed-in user's access token; preset changes, custom UTC ranges, and
// drag-select zoom refetch from handleSensorHistoryData. No SQL, no
// aggregation, and no polling.
func (app *App) handleSensorHistory(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	sensorID, parseErr := strconv.ParseInt(r.PathValue("sensor_id"), 10, 64)
	if parseErr != nil {
		http.NotFound(w, r)
		return
	}

	query := r.URL.Query()
	boardID, _ := strconv.ParseInt(query.Get("board_id"), 10, 64)
	deviceID := query.Get("device_id")
	sensorName := query.Get("sensor_name")
	unit := query.Get("unit")

	from, to, rangeErr := parseHistoryRange(query, time.Now().UTC(), true)
	if rangeErr != "" {
		http.Error(w, rangeErr, http.StatusBadRequest)
		return
	}

	resp, err := app.api.QueryReadings(r.Context(), buildQueryReadingsRequest(sensorID, from, to))
	if err != nil {
		if st, ok := status.FromError(err); ok {
			switch st.Code() {
			case codes.Unauthenticated:
				loginURL := fmt.Sprintf("/auth/login?next=%s", r.URL.RequestURI())
				if r.Header.Get("HX-Request") == "true" {
					w.Header().Set("HX-Redirect", loginURL)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				http.Redirect(w, r, loginURL, http.StatusSeeOther)
				return
			case codes.NotFound:
				http.NotFound(w, r)
				return
			case codes.InvalidArgument:
				http.Error(w, st.Message(), http.StatusBadRequest)
				return
			}
		}
		app.log().Warn("QueryReadings failed", "sensor_id", sensorID, "err", err)
	}

	layoutData := components.LayoutData{
		Title: "Sensor History",
		User:  user,
	}

	var chartData components.TimeSeriesData
	if err == nil {
		chartData = toTimeSeriesData(sensorName, unit, from, to, resp)
	}

	if renderErr := RenderTempl(w, r, "Sensor History", pages.SensorHistory(layoutData, boardID, deviceID, sensorID, sensorName, chartData, err)); renderErr != nil {
		app.log().Error("failed to render sensor history page", "sensor_id", sensorID, "err", renderErr)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSensorHistoryData serves "/sensors/{sensor_id}/history/data" as JSON
// for preset buttons, custom UTC start/end inputs, and drag-select zoom. It
// accepts "?preset=<1h|24h|7d|30d>" or "?from=<unix>&to=<unix>" with no max
// range, forwards the call to QueryReadings, and returns TimeSeriesData
// without aggregation or SQL.
func (app *App) handleSensorHistoryData(w http.ResponseWriter, r *http.Request) {
	sensorID, parseErr := strconv.ParseInt(r.PathValue("sensor_id"), 10, 64)
	if parseErr != nil {
		http.Error(w, "invalid sensor_id", http.StatusBadRequest)
		return
	}

	query := r.URL.Query()
	from, to, rangeErr := parseHistoryRange(query, time.Now().UTC(), false)
	if rangeErr != "" {
		http.Error(w, rangeErr, http.StatusBadRequest)
		return
	}

	resp, err := app.api.QueryReadings(r.Context(), buildQueryReadingsRequest(sensorID, from, to))
	if err != nil {
		if st, ok := status.FromError(err); ok {
			switch st.Code() {
			case codes.Unauthenticated:
				http.Error(w, "unauthenticated", http.StatusUnauthorized)
				return
			case codes.InvalidArgument:
				http.Error(w, st.Message(), http.StatusBadRequest)
				return
			case codes.NotFound:
				http.Error(w, st.Message(), http.StatusNotFound)
				return
			}
		}
		app.log().Warn("QueryReadings failed", "sensor_id", sensorID, "err", err)
		http.Error(w, "failed to load reading history", http.StatusBadGateway)
		return
	}

	data := toTimeSeriesData(query.Get("sensor_name"), query.Get("unit"), from, to, resp)

	w.Header().Set("Content-Type", "application/json")
	if encErr := json.NewEncoder(w).Encode(data); encErr != nil {
		app.log().Error("failed to encode sensor history JSON", "sensor_id", sensorID, "err", encErr)
	}
}

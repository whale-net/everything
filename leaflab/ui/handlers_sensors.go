package main

import (
	"context"
	"encoding/json"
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

func (app *App) userTimeZone(ctx context.Context) (string, *time.Location) {
	resp, err := app.api.GetUserSettings(ctx)
	if err != nil {
		if !isUnauthenticatedErr(err) {
			app.log().Warn("GetUserSettings failed; defaulting to UTC", "err", err)
		}
		return "UTC", time.UTC
	}
	tz := resp.GetTimeZone()
	if tz == "" {
		return "UTC", time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		app.log().Warn("invalid saved time zone; defaulting to UTC", "time_zone", tz, "err", err)
		return "UTC", time.UTC
	}
	return tz, loc
}

func parseHistoryBound(raw string, loc *time.Location) (time.Time, error) {
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(unix, 0).UTC(), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", raw)
}

func parseHistoryRange(query url.Values, now time.Time, loc *time.Location, allowDefault bool) (from, to time.Time, errMsg string) {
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
		if loc == nil {
			loc = time.UTC
		}
		var fromErr, toErr error
		from, fromErr = parseHistoryBound(fromStr, loc)
		to, toErr = parseHistoryBound(toStr, loc)
		if fromErr != nil || toErr != nil {
			return time.Time{}, time.Time{}, "from and to (unix seconds or local datetime) query params are required"
		}
		return from, to, ""
	}
	if allowDefault {
		from, to, _ = presetRange(defaultHistoryPreset, now)
		return from, to, ""
	}
	return time.Time{}, time.Time{}, "either preset or from/to (unix seconds or local datetime) query params are required"
}

func parseIDList(values []string, exclude int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	var out []int64
	for _, raw := range values {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 || id == exclude {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func isBucketWidthRefusal(err error) bool {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.InvalidArgument {
		return false
	}
	return strings.Contains(strings.ToLower(st.Message()), "bucket_width")
}

func apiErrorMessage(err error) string {
	if st, ok := status.FromError(err); ok && st.Message() != "" {
		return st.Message()
	}
	return err.Error()
}

func buildQueryReadingsRequest(sensorID int64, overlaySensorIDs []int64, from, to time.Time) *leaflabapipb.QueryReadingsRequest {
	ids := make([]int64, 0, 1+len(overlaySensorIDs))
	ids = append(ids, sensorID)
	ids = append(ids, overlaySensorIDs...)
	return &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			SensorIds: ids,
		},
		From:          timestamppb.New(from),
		To:            timestamppb.New(to),
		MaxPoints:     sensorHistoryMaxPoints,
		IncludeShared: true,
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

func convertPoints(pts []*leaflabapipb.SeriesPoint) []components.TimeSeriesPoint {
	points := make([]components.TimeSeriesPoint, 0, len(pts))
	for _, p := range pts {
		points = append(points, components.TimeSeriesPoint{
			T:         p.GetTime().AsTime().Unix(),
			V:         p.GetAverage(),
			Min:       p.GetMin(),
			Max:       p.GetMax(),
			Count:     p.GetCount(),
			GapBefore: p.GetGapBefore(),
		})
	}
	return points
}

func sensorCountNotice(label string, pts []*leaflabapipb.SeriesPoint) string {
	var minCount, maxCount uint32
	for _, p := range pts {
		c := p.GetSensorCount()
		if c == 0 {
			continue
		}
		if minCount == 0 || c < minCount {
			minCount = c
		}
		if c > maxCount {
			maxCount = c
		}
	}
	if maxCount == 0 {
		return ""
	}
	if minCount == maxCount {
		return fmt.Sprintf("%s averages %s.", label, pluralizeUnit(int(minCount), "sensor"))
	}
	return fmt.Sprintf("%s averages %d–%d sensors.", label, minCount, maxCount)
}

func mainSeriesOf(sensorID int64, resp *leaflabapipb.QueryReadingsResponse) *leaflabapipb.ReadingSeries {
	for _, s := range resp.GetSeries() {
		if s.GetSensorId() == sensorID {
			return s
		}
	}
	if len(resp.GetSeries()) > 0 {
		return resp.GetSeries()[0]
	}
	return nil
}

func (app *App) loadSensorHistoryData(
	ctx context.Context,
	sensorID int64,
	sensorName, unit string,
	from, to time.Time,
	overlaySensorIDs, overlayRegionIDs []int64,
	regionNames map[int64]string,
	sharedBoards map[int64]bool,
) (components.TimeSeriesData, *leaflabapipb.QueryReadingsResponse, error) {
	mainResp, err := app.api.QueryReadings(ctx, buildQueryReadingsRequest(sensorID, overlaySensorIDs, from, to))
	if err != nil {
		return components.TimeSeriesData{}, nil, err
	}

	resFrom := from
	if mainResp.GetFrom() != nil {
		resFrom = mainResp.GetFrom().AsTime()
	}
	resTo := to
	if mainResp.GetTo() != nil {
		resTo = mainResp.GetTo().AsTime()
	}
	tz := mainResp.GetTimeZone()
	if tz == "" {
		tz = "UTC"
	}

	mainSeries := mainSeriesOf(sensorID, mainResp)
	mainType := mainSeries.GetSensorType()
	mainUnit := mainSeries.GetUnit()
	if mainUnit == "" {
		mainUnit = unit
	}

	mainWidth := mainResp.GetBucketWidth()
	mainBucketed := mainWidth != nil && mainWidth.AsDuration() > 0
	bucketed := mainBucketed
	placementInferred := mainResp.GetPlacementInferred()

	var notices []string
	if n := mainResp.GetExcludedInvalidCount(); n > 0 {
		notices = append(notices, fmt.Sprintf("%d readings in this range were marked invalid and left out.", n))
	}
	if mainBucketed {
		notices = append(notices, fmt.Sprintf("Bucketed into %s averages; shaded band shows lowest and highest.", formatBucketWidth(mainWidth.AsDuration())))
	}

	var series []components.TimeSeries
	for _, s := range mainResp.GetSeries() {
		label := s.GetLabel()
		if label == "" {
			if s.GetSensorId() == sensorID && sensorName != "" {
				label = sensorName
			} else {
				label = fmt.Sprintf("Sensor %d", s.GetSensorId())
			}
		}
		if mark := sharedOwnerMarkIn(s, sharedBoards); mark != "" {
			label = label + " · " + mark
		}
		sUnit := s.GetUnit()
		if s.GetSensorId() != sensorID && mainUnit != "" && sUnit != "" && sUnit != mainUnit {
			notices = append(notices, fmt.Sprintf("Skipped %q: unit %q does not match %q.", label, sUnit, mainUnit))
			continue
		}
		if sUnit == "" {
			sUnit = mainUnit
		}
		series = append(series, components.TimeSeries{
			Label:  label,
			Unit:   sUnit,
			Points: convertPoints(s.GetPoints()),
		})
	}

	for _, regionID := range overlayRegionIDs {
		regionLabel := regionNames[regionID]
		if regionLabel == "" {
			regionLabel = fmt.Sprintf("Region %d", regionID)
		}
		if mainType == "" {
			notices = append(notices, fmt.Sprintf("Skipped %q: sensor type is unavailable.", regionLabel))
			continue
		}
		regionReq := &leaflabapipb.QueryReadingsRequest{
			Filter: &leaflabapipb.ReadingFilter{
				RegionIds:   []int64{regionID},
				SensorTypes: []string{mainType},
			},
			From:          timestamppb.New(resFrom),
			To:            timestamppb.New(resTo),
			TimeZone:      tz,
			MaxPoints:     sensorHistoryMaxPoints,
			Grouping:      leaflabapipb.Grouping_GROUPING_AVERAGE,
			BucketWidth:   mainWidth,
			IncludeShared: true,
		}
		regionResp, rErr := app.api.QueryReadings(ctx, regionReq)
		if rErr != nil && regionReq.BucketWidth != nil && isBucketWidthRefusal(rErr) {
			regionReq.BucketWidth = nil
			regionResp, rErr = app.api.QueryReadings(ctx, regionReq)
		}
		if rErr != nil {
			notices = append(notices, fmt.Sprintf("Failed to load %q: %s", regionLabel, apiErrorMessage(rErr)))
			continue
		}

		if n := regionResp.GetExcludedInvalidCount(); n > 0 {
			notices = append(notices, fmt.Sprintf("%d readings for %q were marked invalid and left out.", n, regionLabel))
		}
		if regionResp.GetPlacementInferred() {
			placementInferred = true
		}
		if rw := regionResp.GetBucketWidth(); rw != nil && rw.AsDuration() > 0 {
			bucketed = true
			if !mainBucketed || mainWidth.AsDuration() != rw.AsDuration() {
				notices = append(notices, fmt.Sprintf("%s bucketed into %s averages; shaded band shows lowest and highest.", regionLabel, formatBucketWidth(rw.AsDuration())))
			}
		}

		for _, s := range regionResp.GetSeries() {
			sLabel := s.GetLabel()
			if sLabel == "" {
				sLabel = regionLabel
			}
			sUnit := s.GetUnit()
			if mainUnit != "" && sUnit != "" && sUnit != mainUnit {
				notices = append(notices, fmt.Sprintf("Skipped %q: unit %q does not match %q.", sLabel, sUnit, mainUnit))
				continue
			}
			if sUnit == "" {
				sUnit = mainUnit
			}
			if msg := sensorCountNotice(sLabel, s.GetPoints()); msg != "" {
				notices = append(notices, msg)
			}
			series = append(series, components.TimeSeries{
				Label:  sLabel,
				Unit:   sUnit,
				Points: convertPoints(s.GetPoints()),
			})
		}
	}

	if placementInferred {
		notices = append(notices, "Sensor placement was inferred from current placement rather than recorded at reading time.")
	}

	return components.TimeSeriesData{
		From:     resFrom.Unix(),
		To:       resTo.Unix(),
		TimeZone: tz,
		Bucketed: bucketed,
		Series:   series,
		Notices:  notices,
	}, mainResp, nil
}

func (app *App) loadOverlayPicker(
	ctx context.Context,
	sensorID int64,
	mainResp *leaflabapipb.QueryReadingsResponse,
	from, to time.Time,
	overlaySensorIDs, overlayRegionIDs []int64,
	allRegions []*leaflabapipb.RegionTreeNode,
	sharedBoards map[int64]bool,
) pages.SensorHistoryOverlays {
	selectedSensors := make(map[int64]struct{}, len(overlaySensorIDs))
	for _, id := range overlaySensorIDs {
		selectedSensors[id] = struct{}{}
	}
	selectedRegions := make(map[int64]struct{}, len(overlayRegionIDs))
	for _, id := range overlayRegionIDs {
		selectedRegions[id] = struct{}{}
	}

	sensorNames := make(map[int64]string)
	for _, s := range mainResp.GetSeries() {
		if s.GetSensorId() > 0 && s.GetLabel() != "" {
			sensorNames[s.GetSensorId()] = s.GetLabel()
		}
	}

	var out pages.SensorHistoryOverlays
	resFrom := from
	if mainResp.GetFrom() != nil {
		resFrom = mainResp.GetFrom().AsTime()
	}
	resTo := to
	if mainResp.GetTo() != nil {
		resTo = mainResp.GetTo().AsTime()
	}
	tz := mainResp.GetTimeZone()
	if tz == "" {
		tz = "UTC"
	}

	if mainType := mainSeriesOf(sensorID, mainResp).GetSensorType(); mainType != "" {
		peerResp, err := app.api.QueryReadings(ctx, &leaflabapipb.QueryReadingsRequest{
			Filter: &leaflabapipb.ReadingFilter{
				SensorTypes: []string{mainType},
			},
			From:          timestamppb.New(resFrom),
			To:            timestamppb.New(resTo),
			TimeZone:      tz,
			WholePeriod:   true,
			IncludeShared: true,
		})
		if err != nil {
			app.log().Warn("QueryReadings peer picker failed", "sensor_id", sensorID, "sensor_type", mainType, "err", err)
		} else {
			for _, s := range peerResp.GetSeries() {
				id := s.GetSensorId()
				if id <= 0 || id == sensorID {
					continue
				}
				label := s.GetLabel()
				if label == "" {
					label = fmt.Sprintf("Sensor %d", id)
				}
				if mark := sharedOwnerMarkIn(s, sharedBoards); mark != "" {
					label = label + " · " + mark
				}
				sensorNames[id] = label
				if _, sel := selectedSensors[id]; !sel {
					out.SensorOptions = append(out.SensorOptions, pages.OverlayOption{ID: id, Label: label})
				}
			}
		}
	}

	regionNames := make(map[int64]string, len(allRegions))
	for _, r := range allRegions {
		id := r.GetRegionId()
		if id <= 0 {
			continue
		}
		label := r.GetName()
		if label == "" {
			label = fmt.Sprintf("Region %d", id)
		}
		regionNames[id] = label
		if _, sel := selectedRegions[id]; !sel {
			out.RegionOptions = append(out.RegionOptions, pages.OverlayOption{ID: id, Label: label})
		}
	}

	for _, id := range overlaySensorIDs {
		label := sensorNames[id]
		if label == "" {
			label = fmt.Sprintf("Sensor %d", id)
		}
		out.SelectedSensors = append(out.SelectedSensors, pages.OverlayOption{ID: id, Label: label})
	}
	for _, id := range overlayRegionIDs {
		label := regionNames[id]
		if label == "" {
			label = fmt.Sprintf("Region %d", id)
		}
		out.SelectedRegions = append(out.SelectedRegions, pages.OverlayOption{ID: id, Label: label})
	}

	return out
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
	overlaySensorIDs := parseIDList(query["overlay_sensor"], sensorID)
	overlayRegionIDs := parseIDList(query["overlay_region"], 0)

	userTZ, userLoc := app.userTimeZone(r.Context())
	from, to, rangeErr := parseHistoryRange(query, time.Now().UTC(), userLoc, true)
	if rangeErr != "" {
		http.Error(w, rangeErr, http.StatusBadRequest)
		return
	}

	sharedBoards := app.sharedBoardIDs(r.Context())
	var allRegions []*leaflabapipb.RegionTreeNode
	regionNames := make(map[int64]string)
	if forest, rErr := app.api.GetRegionTree(r.Context(), 0, true); rErr != nil {
		app.log().Warn("GetRegionTree failed for sensor history picker", "sensor_id", sensorID, "err", rErr)
	} else {
		allRegions = pages.FlattenRegions(forest.GetRegions())
		for _, reg := range allRegions {
			if reg.GetRegionId() > 0 && reg.GetName() != "" {
				regionNames[reg.GetRegionId()] = reg.GetName()
			}
		}
	}

	chartData, mainResp, err := app.loadSensorHistoryData(r.Context(), sensorID, sensorName, unit, from, to, overlaySensorIDs, overlayRegionIDs, regionNames, sharedBoards)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if st, ok := status.FromError(err); ok {
			switch st.Code() {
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

	var overlays pages.SensorHistoryOverlays
	if err == nil {
		if mainResp.GetTimeZone() == "" {
			chartData.TimeZone = userTZ
		}
		overlays = app.loadOverlayPicker(r.Context(), sensorID, mainResp, from, to, overlaySensorIDs, overlayRegionIDs, allRegions, sharedBoards)
	}

	layoutData := app.supportLayout(r.Context(), components.LayoutData{
		Title:         "Sensor History",
		User:          user,
		SetupHelp:     app.setupHelpOffered(),
		SupportNotice: app.supportNotice(r.Context()),
	})

	if renderErr := RenderTempl(w, r, "Sensor History", pages.SensorHistory(layoutData, boardID, deviceID, sensorID, sensorName, chartData, overlays, query, err)); renderErr != nil {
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

	_, userLoc := app.userTimeZone(r.Context())
	query := r.URL.Query()
	from, to, rangeErr := parseHistoryRange(query, time.Now().UTC(), userLoc, false)
	if rangeErr != "" {
		http.Error(w, rangeErr, http.StatusBadRequest)
		return
	}

	overlaySensorIDs := parseIDList(query["overlay_sensor"], sensorID)
	overlayRegionIDs := parseIDList(query["overlay_region"], 0)

	data, _, err := app.loadSensorHistoryData(r.Context(), sensorID, query.Get("sensor_name"), query.Get("unit"), from, to, overlaySensorIDs, overlayRegionIDs, nil, app.sharedBoardIDs(r.Context()))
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

	w.Header().Set("Content-Type", "application/json")
	if encErr := json.NewEncoder(w).Encode(data); encErr != nil {
		app.log().Error("failed to encode sensor history JSON", "sensor_id", sensorID, "err", encErr)
	}
}

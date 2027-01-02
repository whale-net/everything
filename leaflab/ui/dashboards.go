package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
)

const (
	defaultDashboardPreset   = "7d"
	defaultDashboardPageSize = uint32(50)
)

var dashboardPresetDurations = map[string]time.Duration{
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// DashboardRange is the resolved, absolute [From, To) window for a dashboard.
type DashboardRange struct {
	From          time.Time
	To            time.Time
	TimeZone      string
	ActivePreset  string
	CanonicalURL  string
	NeedsRedirect bool
}

type dashboardReadingsClient interface {
	QueryReadings(ctx context.Context, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error)
}

func parseDashboardBound(raw string, loc *time.Location) (t time.Time, absolute bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, fmt.Errorf("empty timestamp")
	}
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(unix, 0).UTC(), true, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC(), true, nil
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if parsed, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return parsed.UTC(), false, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("invalid timestamp %q", raw)
}

func canonicalDashboardURL(r *http.Request, from, to time.Time) string {
	q := url.Values{}
	for k, vs := range r.URL.Query() {
		if k == "preset" || k == "from" || k == "to" {
			continue
		}
		cp := make([]string, len(vs))
		copy(cp, vs)
		q[k] = cp
	}
	q.Set("from", strconv.FormatInt(from.Unix(), 10))
	q.Set("to", strconv.FormatInt(to.Unix(), 10))
	return r.URL.Path + "?" + q.Encode()
}

// ParseDashboardRange parses a dashboard request's time window using loc for
// local datetime inputs and defaults to the last 7 days when absent. Presets
// resolve to absolute Unix timestamps in CanonicalURL so reloading or sharing
// always reopens the same window.
func ParseDashboardRange(r *http.Request, loc *time.Location, now time.Time) (DashboardRange, error) {
	if loc == nil {
		loc = time.UTC
	}
	tz := loc.String()
	if tz == "" {
		tz = "UTC"
	}

	q := r.URL.Query()
	preset := strings.TrimSpace(q.Get("preset"))
	fromRaw := strings.TrimSpace(q.Get("from"))
	toRaw := strings.TrimSpace(q.Get("to"))

	var (
		from, to      time.Time
		activePreset  string
		needsRedirect bool
	)

	switch {
	case preset != "":
		dur, ok := dashboardPresetDurations[preset]
		if !ok {
			return DashboardRange{}, fmt.Errorf("unknown preset %q", preset)
		}
		to = now.UTC()
		from = to.Add(-dur)
		activePreset = preset
		needsRedirect = true
	case fromRaw != "" || toRaw != "":
		if fromRaw == "" || toRaw == "" {
			return DashboardRange{}, fmt.Errorf("both from and to are required")
		}
		var fromAbs, toAbs bool
		var err error
		from, fromAbs, err = parseDashboardBound(fromRaw, loc)
		if err != nil {
			return DashboardRange{}, fmt.Errorf("invalid from: %w", err)
		}
		to, toAbs, err = parseDashboardBound(toRaw, loc)
		if err != nil {
			return DashboardRange{}, fmt.Errorf("invalid to: %w", err)
		}
		if !fromAbs || !toAbs {
			needsRedirect = true
		}
	default:
		dur := dashboardPresetDurations[defaultDashboardPreset]
		to = now.UTC()
		from = to.Add(-dur)
		activePreset = defaultDashboardPreset
	}

	if !from.Before(to) {
		return DashboardRange{}, fmt.Errorf("from must be before to")
	}

	return DashboardRange{
		From:          from,
		To:            to,
		TimeZone:      tz,
		ActivePreset:  activePreset,
		CanonicalURL:  canonicalDashboardURL(r, from, to),
		NeedsRedirect: needsRedirect,
	}, nil
}

// FetchAllSeries pages through QueryReadings using page_size and page_token
// until next_page_token is empty so dashboards never silently drop series.
func FetchAllSeries(ctx context.Context, client dashboardReadingsClient, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("query request is required")
	}
	pageSize := req.GetPageSize()
	if pageSize == 0 {
		pageSize = defaultDashboardPageSize
	}

	var merged *leaflabapipb.QueryReadingsResponse
	pageToken := req.GetPageToken()
	seenTokens := make(map[string]struct{})

	for {
		pageReq := &leaflabapipb.QueryReadingsRequest{
			Filter:        req.GetFilter(),
			From:          req.GetFrom(),
			To:            req.GetTo(),
			MaxPoints:     req.GetMaxPoints(),
			BucketWidth:   req.GetBucketWidth(),
			TimeZone:      req.GetTimeZone(),
			Grouping:      req.GetGrouping(),
			WholePeriod:   req.GetWholePeriod(),
			Period:        req.GetPeriod(),
			IncludeShared: true,
			PageSize:      pageSize,
			PageToken:     pageToken,
		}
		resp, err := client.QueryReadings(ctx, pageReq)
		if err != nil {
			return nil, err
		}
		if merged == nil {
			merged = &leaflabapipb.QueryReadingsResponse{
				From:                 resp.GetFrom(),
				To:                   resp.GetTo(),
				TimeZone:             resp.GetTimeZone(),
				BucketWidth:          resp.GetBucketWidth(),
				ExcludedInvalidCount: resp.GetExcludedInvalidCount(),
				PlacementInferred:    resp.GetPlacementInferred(),
				KeptApart:            resp.GetKeptApart(),
				TotalSeriesCount:     resp.GetTotalSeriesCount(),
			}
		} else {
			merged.ExcludedInvalidCount += resp.GetExcludedInvalidCount()
			if resp.GetPlacementInferred() {
				merged.PlacementInferred = true
			}
			if resp.GetKeptApart() {
				merged.KeptApart = true
			}
			if resp.GetTotalSeriesCount() > merged.TotalSeriesCount {
				merged.TotalSeriesCount = resp.GetTotalSeriesCount()
			}
		}
		merged.Series = append(merged.Series, resp.GetSeries()...)

		next := resp.GetNextPageToken()
		if next == "" {
			merged.NextPageToken = ""
			return merged, nil
		}
		if _, dup := seenTokens[next]; dup {
			return nil, fmt.Errorf("QueryReadings returned repeated page_token %q", next)
		}
		seenTokens[next] = struct{}{}
		pageToken = next
	}
}

// FormatSeriesLabel builds a disambiguating series label from sensor_name,
// board_name, and every distinct reading-time location path.
func FormatSeriesLabel(s *leaflabapipb.ReadingSeries) string {
	return FormatSeriesLabelFor(s, nil)
}

// FormatSeriesLabelFor is FormatSeriesLabel with the boards another owner has
// shared with the caller (M17-08): a household member's shared series name
// their owner as a friend's do.
func FormatSeriesLabelFor(s *leaflabapipb.ReadingSeries, sharedBoards map[int64]bool) string {
	if s == nil {
		return ""
	}
	var parts []string

	sensor := strings.TrimSpace(s.GetSensorName())
	if sensor == "" && s.GetSensorId() > 0 {
		sensor = fmt.Sprintf("Sensor %d", s.GetSensorId())
	}
	if sensor != "" {
		parts = append(parts, sensor)
	}

	board := strings.TrimSpace(s.GetBoardName())
	if board == "" && s.GetBoardId() > 0 {
		board = fmt.Sprintf("Board %d", s.GetBoardId())
	}
	if board != "" {
		parts = append(parts, board)
	}

	locs := distinctNonEmpty(s.GetLocationPaths())
	if len(locs) > 0 {
		parts = append(parts, strings.Join(locs, ", "))
	}
	if mark := sharedOwnerMarkIn(s, sharedBoards); mark != "" {
		parts = append(parts, mark)
	}

	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	return s.GetLabel()
}

// sharedOwnerMark names the owner of a view-only shared series so it stands
// apart from the caller's own content.
func sharedOwnerMark(s *leaflabapipb.ReadingSeries) string {
	return sharedOwnerMarkIn(s, nil)
}

// sharedOwnerMarkIn names the owner of a series that is another owner's: a
// view-only share (friend or location viewer), or a board in sharedBoards (a
// household board the caller helps run, whose access level is "change").
func sharedOwnerMarkIn(s *leaflabapipb.ReadingSeries, sharedBoards map[int64]bool) string {
	if s == nil {
		return ""
	}
	if s.GetAccessLevel() != "view" && !sharedBoards[s.GetBoardId()] {
		return ""
	}
	if owner := strings.TrimSpace(s.GetOwnerDisplayName()); owner != "" {
		return "shared by " + owner
	}
	return "shared"
}

// sharedBoardIDs lists the boards another owner has shared with the caller, so
// a household member's dashboards and history name the owner as a friend's do.
// Empty when none (or when the read fails).
func (app *App) sharedBoardIDs(ctx context.Context) map[int64]bool {
	resp, err := app.api.ListBoardsWithState(ctx)
	if err != nil {
		app.log().Warn("ListBoardsWithState failed while naming shared boards", "err", err)
		return nil
	}
	out := make(map[int64]bool)
	for _, b := range resp.GetBoards() {
		if !b.GetOwnedByCaller() {
			out[b.GetBoardId()] = true
		}
	}
	return out
}

func distinctNonEmpty(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	var out []string
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

type chartGroupKey struct {
	sensorType string
	unit       string
}

var chartSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func chartSlug(sensorType, unit string, idx int) string {
	raw := strings.ToLower(strings.TrimSpace(sensorType))
	if u := strings.ToLower(strings.TrimSpace(unit)); u != "" {
		raw += "-" + u
	}
	raw = strings.Trim(chartSlugRe.ReplaceAllString(raw, "-"), "-")
	if raw == "" {
		raw = "series"
	}
	return fmt.Sprintf("dashboard-chart-%s-%d", raw, idx)
}

func chartTitle(sensorType, unit string) string {
	st := strings.TrimSpace(sensorType)
	if st == "" {
		st = "Readings"
	}
	u := strings.TrimSpace(unit)
	if u != "" {
		return fmt.Sprintf("%s (%s)", st, u)
	}
	return st
}

func convertSeriesPoints(points []*leaflabapipb.SeriesPoint) ([]components.TimeSeriesPoint, bool) {
	out := make([]components.TimeSeriesPoint, 0, len(points))
	bucketed := false
	for _, p := range points {
		if p == nil || p.GetTime() == nil {
			continue
		}
		if p.GetCount() > 1 {
			bucketed = true
		}
		out = append(out, components.TimeSeriesPoint{
			T:         p.GetTime().AsTime().Unix(),
			V:         p.GetAverage(),
			Min:       p.GetMin(),
			Max:       p.GetMax(),
			Count:     p.GetCount(),
			GapBefore: p.GetGapBefore(),
		})
	}
	return out, bucketed
}

// BuildDashboardCharts groups reading series by (sensor_type, unit) into
// separate chart models and attaches any matching average series marked with
// IsAverage: true.
func BuildDashboardCharts(series []*leaflabapipb.ReadingSeries, avgSeries []*leaflabapipb.ReadingSeries, from, to int64, tz string) []pages.DashboardChart {
	return BuildDashboardChartsFor(series, avgSeries, from, to, tz, nil)
}

// BuildDashboardChartsFor is BuildDashboardCharts with the boards another
// owner has shared with the caller, so their series labels name the owner.
func BuildDashboardChartsFor(series []*leaflabapipb.ReadingSeries, avgSeries []*leaflabapipb.ReadingSeries, from, to int64, tz string, sharedBoards map[int64]bool) []pages.DashboardChart {
	if tz == "" {
		tz = "UTC"
	}
	type group struct {
		key      chartGroupKey
		series   []components.TimeSeries
		bucketed bool
	}
	groups := make(map[chartGroupKey]*group)
	getGroup := func(k chartGroupKey) *group {
		g, ok := groups[k]
		if !ok {
			g = &group{key: k}
			groups[k] = g
		}
		return g
	}

	for _, s := range series {
		if s == nil {
			continue
		}
		pts, b := convertSeriesPoints(s.GetPoints())
		if len(pts) == 0 {
			continue
		}
		g := getGroup(chartGroupKey{sensorType: s.GetSensorType(), unit: s.GetUnit()})
		if b {
			g.bucketed = true
		}
		g.series = append(g.series, components.TimeSeries{
			Label:  FormatSeriesLabelFor(s, sharedBoards),
			Unit:   s.GetUnit(),
			Points: pts,
		})
	}

	for _, s := range avgSeries {
		if s == nil {
			continue
		}
		pts, b := convertSeriesPoints(s.GetPoints())
		if len(pts) == 0 {
			continue
		}
		g := getGroup(chartGroupKey{sensorType: s.GetSensorType(), unit: s.GetUnit()})
		if b {
			g.bucketed = true
		}
		label := strings.TrimSpace(s.GetLabel())
		if label == "" {
			st := strings.TrimSpace(s.GetSensorType())
			if st == "" {
				st = "Series"
			}
			label = st + " average"
		}
		g.series = append(g.series, components.TimeSeries{
			Label:     label,
			Unit:      s.GetUnit(),
			Points:    pts,
			IsAverage: true,
		})
	}

	if len(groups) == 0 {
		return nil
	}

	keys := make([]chartGroupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].sensorType != keys[j].sensorType {
			return keys[i].sensorType < keys[j].sensorType
		}
		return keys[i].unit < keys[j].unit
	})

	charts := make([]pages.DashboardChart, 0, len(keys))
	for i, k := range keys {
		g := groups[k]
		charts = append(charts, pages.DashboardChart{
			ID:         chartSlug(k.sensorType, k.unit, i),
			Title:      chartTitle(k.sensorType, k.unit),
			SensorType: k.sensorType,
			Unit:       k.unit,
			Data: components.TimeSeriesData{
				From:     from,
				To:       to,
				TimeZone: tz,
				Bucketed: g.bucketed,
				Series:   g.series,
				Notices:  []string{},
			},
		})
	}
	return charts
}

// summaryActive treats an unreported state as active, so nothing hides by mistake.
func summaryActive(s *leaflabapipb.SensorSummary) bool {
	return s.GetState() != leaflabapipb.SensorState_SENSOR_STATE_INACTIVE &&
		s.GetState() != leaflabapipb.SensorState_SENSOR_STATE_RETIRED
}

// FindSilentSensors returns active sensors present in current membership that
// have no plotted readings in series.
func FindSilentSensors(members []*leaflabapipb.SensorSummary, series []*leaflabapipb.ReadingSeries) []*leaflabapipb.SensorSummary {
	hasData := make(map[int64]struct{}, len(series))
	for _, s := range series {
		if s == nil || s.GetSensorId() <= 0 || len(s.GetPoints()) == 0 {
			continue
		}
		hasData[s.GetSensorId()] = struct{}{}
	}
	var silent []*leaflabapipb.SensorSummary
	for _, m := range members {
		if m == nil || !summaryActive(m) {
			continue
		}
		if _, ok := hasData[m.GetSensorId()]; !ok {
			silent = append(silent, m)
		}
	}
	return silent
}

// ToSilentSensorViews converts protobuf SensorSummary entries into page models.
func ToSilentSensorViews(members []*leaflabapipb.SensorSummary) []pages.SilentSensor {
	return ToSilentSensorViewsFor(members, nil)
}

// ToSilentSensorViewsFor is ToSilentSensorViews with the boards another owner
// has shared with the caller, so a household member's silent sensors name the
// owner too.
func ToSilentSensorViewsFor(members []*leaflabapipb.SensorSummary, sharedBoards map[int64]bool) []pages.SilentSensor {
	if len(members) == 0 {
		return nil
	}
	out := make([]pages.SilentSensor, 0, len(members))
	for _, m := range members {
		if m == nil {
			continue
		}
		out = append(out, pages.SilentSensor{
			SensorID:            m.GetSensorId(),
			SensorName:          m.GetSensorName(),
			BoardID:             m.GetBoardId(),
			BoardName:           m.GetBoardName(),
			SensorType:          m.GetSensorType(),
			Unit:                m.GetUnit(),
			CurrentLocationPath: m.GetCurrentLocationPath(),
			OwnerDisplayName:    m.GetOwnerDisplayName(),
			Shared:              m.GetAccessLevel() == "view" || sharedBoards[m.GetBoardId()],
			PlacedNotShared:     m.GetPlacedSomewhereNotShared(),
		})
	}
	return out
}

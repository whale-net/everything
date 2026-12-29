package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestParseDashboardRangeDefaultsTo7Days(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	req := httptest.NewRequest("GET", "/regions/42/dashboard", nil)

	got, err := ParseDashboardRange(req, time.UTC, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantFrom := now.Add(-7 * 24 * time.Hour)
	if !got.From.Equal(wantFrom) || !got.To.Equal(now) {
		t.Fatalf("got [%s, %s), want [%s, %s)", got.From, got.To, wantFrom, now)
	}
	if got.ActivePreset != "7d" {
		t.Errorf("ActivePreset = %q, want 7d", got.ActivePreset)
	}
	if got.TimeZone != "UTC" {
		t.Errorf("TimeZone = %q, want UTC", got.TimeZone)
	}
	if got.NeedsRedirect {
		t.Errorf("expected NeedsRedirect=false for default range")
	}
}

func TestParseDashboardRangePresetResolvesToAbsolute(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	req := httptest.NewRequest("GET", "/boards/7/dashboard?preset=24h", nil)

	got, err := ParseDashboardRange(req, time.UTC, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.NeedsRedirect {
		t.Errorf("expected NeedsRedirect=true for preset")
	}
	if got.ActivePreset != "24h" {
		t.Errorf("ActivePreset = %q, want 24h", got.ActivePreset)
	}
	wantFrom := strconv.FormatInt(now.Add(-24*time.Hour).Unix(), 10)
	wantTo := strconv.FormatInt(now.Unix(), 10)
	if strings.Contains(got.CanonicalURL, "preset=") {
		t.Errorf("CanonicalURL must not retain preset param: %s", got.CanonicalURL)
	}
	if !strings.Contains(got.CanonicalURL, "from="+wantFrom) || !strings.Contains(got.CanonicalURL, "to="+wantTo) {
		t.Errorf("CanonicalURL missing absolute bounds (%s, %s): %s", wantFrom, wantTo, got.CanonicalURL)
	}
}

func TestParseDashboardRangeParsesLocalInTimeZone(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load NY tz: %v", err)
	}
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	req := httptest.NewRequest("GET", "/regions/1/dashboard?from=2026-06-10T08:00:00&to=2026-06-10T10:30:00", nil)

	got, err := ParseDashboardRange(req, ny, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// EDT is UTC-4 in June.
	wantFrom := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	wantTo := time.Date(2026, 6, 10, 14, 30, 0, 0, time.UTC)
	if !got.From.Equal(wantFrom) || !got.To.Equal(wantTo) {
		t.Fatalf("got [%s, %s), want [%s, %s)", got.From, got.To, wantFrom, wantTo)
	}
	if got.TimeZone != "America/New_York" {
		t.Errorf("TimeZone = %q, want America/New_York", got.TimeZone)
	}
	if !got.NeedsRedirect {
		t.Errorf("expected NeedsRedirect=true for local datetime inputs")
	}
}

func TestParseDashboardRangeRFC3339AndErrors(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	req := httptest.NewRequest("GET", "/sensors/type/dashboard?type=temperature&from=2026-06-01T00:00:00Z&to=2026-06-02T00:00:00Z", nil)
	got, err := ParseDashboardRange(req, time.UTC, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.NeedsRedirect {
		t.Errorf("expected NeedsRedirect=false for RFC3339")
	}
	if !strings.Contains(got.CanonicalURL, "type=temperature") {
		t.Errorf("expected extra query preserved: %s", got.CanonicalURL)
	}

	cases := []string{
		"/d?preset=bogus",
		"/d?from=100",
		"/d?from=200&to=100",
		"/d?from=not-a-time&to=200",
	}
	for _, target := range cases {
		if _, err := ParseDashboardRange(httptest.NewRequest("GET", target, nil), time.UTC, now); err == nil {
			t.Errorf("expected error for %s", target)
		}
	}
}

func TestParseDashboardRangeUnixAbsolute(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	req := httptest.NewRequest("GET", "/regions/9/dashboard?from=1700000000&to=1700086400&type=humidity", nil)

	got, err := ParseDashboardRange(req, time.UTC, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.NeedsRedirect {
		t.Errorf("expected NeedsRedirect=false for Unix timestamps")
	}
	if got.From.Unix() != 1700000000 || got.To.Unix() != 1700086400 {
		t.Fatalf("got [%d, %d), want [1700000000, 1700086400)", got.From.Unix(), got.To.Unix())
	}
	if !strings.Contains(got.CanonicalURL, "type=humidity") {
		t.Errorf("expected extra query param preserved: %s", got.CanonicalURL)
	}
}

func TestFetchAllSeriesPropagatesError(t *testing.T) {
	wantErr := fmt.Errorf("backend unavailable")
	client := &fakePagedReadingsClient{
		failErr: wantErr,
	}
	if _, err := FetchAllSeries(context.Background(), client, &leaflabapipb.QueryReadingsRequest{}); err == nil {
		t.Fatal("expected error from QueryReadings to propagate")
	}
}

func TestFormatSeriesLabelFallbacks(t *testing.T) {
	idOnly := &leaflabapipb.ReadingSeries{SensorId: 7, BoardId: 3}
	if got := FormatSeriesLabel(idOnly); got != "Sensor 7 · Board 3" {
		t.Errorf("id fallback label = %q, want %q", got, "Sensor 7 · Board 3")
	}
	labelOnly := &leaflabapipb.ReadingSeries{Label: "Custom"}
	if got := FormatSeriesLabel(labelOnly); got != "Custom" {
		t.Errorf("label fallback = %q, want Custom", got)
	}
	if got := FormatSeriesLabel(nil); got != "" {
		t.Errorf("nil series label = %q, want empty", got)
	}
}

type fakePagedReadingsClient struct {
	pages   map[string]*leaflabapipb.QueryReadingsResponse
	calls   []*leaflabapipb.QueryReadingsRequest
	failErr error
}

func (f *fakePagedReadingsClient) QueryReadings(_ context.Context, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
	f.calls = append(f.calls, req)
	if f.failErr != nil {
		return nil, f.failErr
	}
	resp, ok := f.pages[req.GetPageToken()]
	if !ok {
		return nil, fmt.Errorf("unexpected page token %q", req.GetPageToken())
	}
	return resp, nil
}

func TestFetchAllSeriesMultiPage(t *testing.T) {
	const total = 120
	makeSeries := func(start, end int) []*leaflabapipb.ReadingSeries {
		out := make([]*leaflabapipb.ReadingSeries, 0, end-start)
		for i := start; i < end; i++ {
			out = append(out, &leaflabapipb.ReadingSeries{SensorId: int64(i + 1)})
		}
		return out
	}

	client := &fakePagedReadingsClient{
		pages: map[string]*leaflabapipb.QueryReadingsResponse{
			"": {
				Series:               makeSeries(0, 50),
				NextPageToken:        "tok-50",
				TotalSeriesCount:     total,
				ExcludedInvalidCount: 2,
				PlacementInferred:    true,
			},
			"tok-50": {
				Series:               makeSeries(50, 100),
				NextPageToken:        "tok-100",
				TotalSeriesCount:     total,
				ExcludedInvalidCount: 1,
			},
			"tok-100": {
				Series:               makeSeries(100, total),
				NextPageToken:        "",
				TotalSeriesCount:     total,
				ExcludedInvalidCount: 3,
			},
		},
	}

	req := &leaflabapipb.QueryReadingsRequest{}
	resp, err := FetchAllSeries(context.Background(), client, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.GetSeries()) != total {
		t.Fatalf("got %d series, want %d", len(resp.GetSeries()), total)
	}
	if len(client.calls) != 3 {
		t.Fatalf("got %d calls, want 3", len(client.calls))
	}
	if client.calls[0].GetPageSize() == 0 {
		t.Errorf("expected positive default page_size on first call")
	}
	if resp.GetNextPageToken() != "" {
		t.Errorf("expected empty NextPageToken on merged response, got %q", resp.GetNextPageToken())
	}
	if resp.GetExcludedInvalidCount() != 6 {
		t.Errorf("ExcludedInvalidCount = %d, want 6", resp.GetExcludedInvalidCount())
	}
	if !resp.GetPlacementInferred() {
		t.Errorf("expected PlacementInferred preserved")
	}
	if req.GetPageSize() != 0 {
		t.Errorf("caller request must not be mutated")
	}
}

func TestFetchAllSeriesRejectsRepeatedToken(t *testing.T) {
	client := &fakePagedReadingsClient{
		pages: map[string]*leaflabapipb.QueryReadingsResponse{
			"":    {NextPageToken: "tok"},
			"tok": {NextPageToken: "tok"},
		},
	}
	if _, err := FetchAllSeries(context.Background(), client, &leaflabapipb.QueryReadingsRequest{}); err == nil {
		t.Fatal("expected error for repeated page_token")
	}
}

func TestFormatSeriesLabel(t *testing.T) {
	single := &leaflabapipb.ReadingSeries{
		SensorId:      1,
		SensorName:    "Temp A",
		BoardId:       2,
		BoardName:     "ESP-1",
		LocationPaths: []string{"House / Greenhouse"},
	}
	if got := FormatSeriesLabel(single); got != "Temp A · ESP-1 · House / Greenhouse" {
		t.Errorf("single loc label = %q", got)
	}

	multi := &leaflabapipb.ReadingSeries{
		SensorId:      1,
		SensorName:    "Temp A",
		BoardId:       2,
		BoardName:     "ESP-1",
		LocationPaths: []string{"House / Bay 1", "House / Bay 2", "House / Bay 1"},
	}
	want := "Temp A · ESP-1 · House / Bay 1, House / Bay 2"
	if got := FormatSeriesLabel(multi); got != want {
		t.Errorf("multi loc label = %q, want %q", got, want)
	}
}

func TestBuildDashboardChartsGroupsByTypeAndUnitWithAverage(t *testing.T) {
	ts := timestamppb.New(time.Unix(1000, 0))
	raw := []*leaflabapipb.ReadingSeries{
		{
			SensorId: 1, SensorName: "S1", BoardName: "B1",
			SensorType: "temperature", Unit: "C",
			Points: []*leaflabapipb.SeriesPoint{{Time: ts, Average: 20, Min: 20, Max: 20, Count: 1}},
		},
		{
			SensorId: 2, SensorName: "S2", BoardName: "B1",
			SensorType: "temperature", Unit: "C",
			Points: []*leaflabapipb.SeriesPoint{{Time: ts, Average: 22, Min: 22, Max: 22, Count: 1}},
		},
		{
			SensorId: 3, SensorName: "S3", BoardName: "B1",
			SensorType: "temperature", Unit: "F",
			Points: []*leaflabapipb.SeriesPoint{{Time: ts, Average: 70, Min: 70, Max: 70, Count: 1}},
		},
		{
			SensorId: 4, SensorName: "S4", BoardName: "B1",
			SensorType: "humidity", Unit: "%",
			Points: []*leaflabapipb.SeriesPoint{{Time: ts, Average: 50, Min: 48, Max: 52, Count: 4}},
		},
	}
	avg := []*leaflabapipb.ReadingSeries{
		{
			Label: "Temperature average", SensorType: "temperature", Unit: "C",
			Points: []*leaflabapipb.SeriesPoint{{Time: ts, Average: 21, Min: 20, Max: 22, Count: 2}},
		},
	}

	charts := BuildDashboardCharts(raw, avg, 900, 1100, "UTC")
	if len(charts) != 3 {
		t.Fatalf("got %d charts, want 3 (humidity/%%, temp/C, temp/F)", len(charts))
	}
	if charts[0].SensorType != "humidity" || !charts[0].Data.Bucketed {
		t.Errorf("chart[0] = %+v, want bucketed humidity", charts[0])
	}
	tempC := charts[1]
	if tempC.SensorType != "temperature" || tempC.Unit != "C" {
		t.Fatalf("chart[1] = %s/%s, want temperature/C", tempC.SensorType, tempC.Unit)
	}
	if len(tempC.Data.Series) != 3 {
		t.Fatalf("temp/C has %d series, want 3 (2 sensors + avg)", len(tempC.Data.Series))
	}
	if !tempC.Data.Series[2].IsAverage {
		t.Errorf("expected average series marked IsAverage=true")
	}
	if tempC.Data.Series[0].IsAverage || tempC.Data.Series[1].IsAverage {
		t.Errorf("expected raw sensor series marked IsAverage=false")
	}
}

func TestFindSilentSensors(t *testing.T) {
	members := []*leaflabapipb.SensorSummary{
		{SensorId: 1, SensorName: "Active"},
		{SensorId: 2, SensorName: "EmptySeries"},
		{SensorId: 3, SensorName: "Missing"},
	}
	series := []*leaflabapipb.ReadingSeries{
		{SensorId: 1, Points: []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(time.Unix(100, 0)), Average: 1, Count: 1}}},
		{SensorId: 2, Points: nil},
	}

	silent := FindSilentSensors(members, series)
	if len(silent) != 2 {
		t.Fatalf("got %d silent sensors, want 2", len(silent))
	}
	if silent[0].GetSensorId() != 2 || silent[1].GetSensorId() != 3 {
		t.Errorf("unexpected silent sensor ids: %d, %d", silent[0].GetSensorId(), silent[1].GetSensorId())
	}
}

package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestPresetRange_FourFixedPresets(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		preset   string
		wantSpan time.Duration
	}{
		{"1h", time.Hour},
		{"24h", 24 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
		{"30d", 30 * 24 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.preset, func(t *testing.T) {
			from, to, ok := presetRange(tc.preset, now)
			if !ok {
				t.Fatalf("presetRange(%q) ok = false, want true", tc.preset)
			}
			if !to.Equal(now) {
				t.Errorf("presetRange(%q) to = %v, want %v", tc.preset, to, now)
			}
			if span := to.Sub(from); span != tc.wantSpan {
				t.Errorf("presetRange(%q) span = %v, want %v", tc.preset, span, tc.wantSpan)
			}
		})
	}
}

func TestPresetRange_UnknownPreset_NotOK(t *testing.T) {
	for _, preset := range []string{"", "1d", "90d", "365d", "1y", "all"} {
		if _, _, ok := presetRange(preset, time.Now()); ok {
			t.Errorf("presetRange(%q) ok = true, want false", preset)
		}
	}
}

func newSensorHistoryRequest(sensorID, query string) *http.Request {
	target := "/sensors/" + sensorID + "/history"
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.SetPathValue("sensor_id", sensorID)
	return req
}

func newSensorHistoryDataRequest(sensorID, query string) *http.Request {
	target := "/sensors/" + sensorID + "/history/data"
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.SetPathValue("sensor_id", sensorID)
	return req
}

func TestHandleSensorHistory_DefaultRangeCallsQueryReadings(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
		TimeZone: "UTC",
		Series: []*leaflabapipb.ReadingSeries{{
			Label:    "Soil Moisture",
			SensorId: 7,
			Unit:     "%",
			Points: []*leaflabapipb.SeriesPoint{
				{Time: timestamppb.New(time.Now().Add(-time.Hour)), Average: 42.5, Min: 42.5, Max: 42.5, Count: 1},
			},
		}},
	}}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", "board_id=3&device_id=leaflab-aaaaaaaaaaaa&sensor_name=Soil+Moisture&unit=%25"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReadingsReqs) != 1 {
		t.Fatalf("QueryReadings calls = %d, want 1", len(fake.queryReadingsReqs))
	}
	gotReq := fake.queryReadingsReqs[0]
	if ids := gotReq.GetFilter().GetSensorIds(); len(ids) != 1 || ids[0] != 7 {
		t.Errorf("filter.sensor_ids = %v, want [7]", ids)
	}
	if gotReq.GetMaxPoints() != 2000 {
		t.Errorf("max_points = %d, want 2000", gotReq.GetMaxPoints())
	}
	if gotReq.GetBucketWidth() != nil {
		t.Errorf("bucket_width = %v, want nil", gotReq.GetBucketWidth())
	}
	if gotReq.GetTimeZone() != "" {
		t.Errorf("time_zone = %q, want empty", gotReq.GetTimeZone())
	}
	if span := gotReq.GetTo().AsTime().Sub(gotReq.GetFrom().AsTime()); span < 23*time.Hour || span > 25*time.Hour {
		t.Errorf("default range span = %v, want ~24h", span)
	}
	body := rec.Body.String()
	for _, want := range []string{"Soil Moisture", "leaflab-aaaaaaaaaaaa", "timeseries-chart"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page, got %q", want, body)
		}
	}
}

func TestHandleSensorHistory_CustomRangeOver30DaysPassesThrough(t *testing.T) {
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	fake := &fakeLeafLabAPIClient{queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		TimeZone: "UTC",
	}}
	app := &App{api: &LeafLabClient{api: fake}}

	query := "from=" + strconvFormat(from.Unix()) + "&to=" + strconvFormat(to.Unix())
	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", query))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReadingsReqs) != 1 {
		t.Fatalf("QueryReadings calls = %d, want 1", len(fake.queryReadingsReqs))
	}
	got := fake.queryReadingsReqs[0]
	if got.GetFrom().AsTime().Unix() != from.Unix() || got.GetTo().AsTime().Unix() != to.Unix() {
		t.Errorf("got range [%v, %v), want [%v, %v)", got.GetFrom().AsTime(), got.GetTo().AsTime(), from, to)
	}
}

func TestHandleSensorHistory_BadFromTo_BadRequest(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeLeafLabAPIClient{}}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", "from=abc&to=123"))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestHandleSensorHistory_NoContextQueryParams_StillRendersOK(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsResp: &leaflabapipb.QueryReadingsResponse{}}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Sensor 7") {
		t.Errorf("expected bare-sensor-id fallback heading, got %q", rec.Body.String())
	}
}

func TestHandleSensorHistory_MalformedSensorID_NotFound(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeLeafLabAPIClient{}}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("not-a-number", ""))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestHandleSensorHistory_UnknownSensorID_NotFound(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.NotFound, "sensor 999 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("999", ""))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestHandleSensorHistory_Unauthenticated_RedirectsToLogin(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.Unauthenticated, "token revoked")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", ""))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
}

func TestHandleSensorHistory_InvalidArgument_BadRequest(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.InvalidArgument, "from must be before to")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", "from=200&to=100"))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if !strings.Contains(rec.Body.String(), "from must be before to") {
		t.Errorf("expected error message in body, got %q", rec.Body.String())
	}
}

func TestHandleSensorHistory_GenericError_RendersErrorState(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.Internal, "boom")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "Failed to load reading history") {
		t.Errorf("expected load-error message, got %q", rec.Body.String())
	}
}

func TestHandleSensorHistoryData_Preset_ReturnsTimeSeriesJSON(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	fake := &fakeLeafLabAPIClient{queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
		From:     timestamppb.New(now.Add(-24 * time.Hour)),
		To:       timestamppb.New(now),
		TimeZone: "UTC",
		Series: []*leaflabapipb.ReadingSeries{{
			Label:    "Temp",
			SensorId: 7,
			Unit:     "C",
			Points: []*leaflabapipb.SeriesPoint{
				{Time: timestamppb.New(now), Average: 21.5, Min: 20.0, Max: 23.0, Count: 4, GapBefore: true},
			},
		}},
	}}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "preset=24h"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{`"v":21.5`, `"min":20`, `"max":23`, `"count":4`, `"gap_before":true`, `"bucketed":false`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in JSON body, got %q", want, body)
		}
	}
}

func TestHandleSensorHistoryData_CustomRangeOver30DaysPassesThrough(t *testing.T) {
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 4, 15, 0, 0, 0, 0, time.UTC)
	fake := &fakeLeafLabAPIClient{queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		TimeZone: "UTC",
	}}
	app := &App{api: &LeafLabClient{api: fake}}

	query := "from=" + strconvFormat(from.Unix()) + "&to=" + strconvFormat(to.Unix())
	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", query))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	got := fake.queryReadingsReqs[0]
	if got.GetFrom().AsTime().Unix() != from.Unix() || got.GetTo().AsTime().Unix() != to.Unix() {
		t.Errorf("got range [%v, %v), want [%v, %v)", got.GetFrom().AsTime(), got.GetTo().AsTime(), from, to)
	}
	if !strings.Contains(rec.Body.String(), `"from":`+strconvFormat(from.Unix())) || !strings.Contains(rec.Body.String(), `"to":`+strconvFormat(to.Unix())) {
		t.Errorf("expected from/to echoed in JSON body, got %q", rec.Body.String())
	}
}

func TestHandleSensorHistoryData_BucketedAndExcludedNotices(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
		TimeZone:             "UTC",
		BucketWidth:          durationpb.New(15 * time.Minute),
		ExcludedInvalidCount: 12,
	}}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "preset=30d"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"bucketed":true`,
		`12 readings in this range were marked invalid and left out.`,
		`15 minutes`,
		`lowest and highest`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in JSON body, got %q", want, body)
		}
	}
}

func TestHandleSensorHistoryData_UnknownPreset_BadRequest(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeLeafLabAPIClient{}}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "preset=90d"))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestHandleSensorHistoryData_MissingParams_BadRequest(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeLeafLabAPIClient{}}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", ""))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestHandleSensorHistoryData_InvalidArgument_BadRequest(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.InvalidArgument, "from must be before to")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "from=200&to=100"))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if !strings.Contains(rec.Body.String(), "from must be before to") {
		t.Errorf("expected error message in body, got %q", rec.Body.String())
	}
}

func TestHandleSensorHistoryData_Unauthenticated_Returns401(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.Unauthenticated, "token revoked")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "preset=1h"))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestHandleSensorHistoryData_NotFound_Returns404(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.NotFound, "sensor 999 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("999", "preset=1h"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func strconvFormat(v int64) string {
	return strconv.FormatInt(v, 10)
}

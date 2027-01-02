package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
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

type overlayFakeAPIClient struct {
	leaflabapipb.LeafLabAPIClient
	queryReadingsFn func(req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error)
	queryReqs       []*leaflabapipb.QueryReadingsRequest
	regionTreeResp  *leaflabapipb.GetRegionTreeResponse
	regionTreeRoots []int64
}

func (f *overlayFakeAPIClient) QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, opts ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	f.queryReqs = append(f.queryReqs, in)
	return f.queryReadingsFn(in)
}

// ListBoardsWithState answers no shared boards: these fakes see only own boards.
func (f *overlayFakeAPIClient) ListBoardsWithState(context.Context, *leaflabapipb.ListBoardsWithStateRequest, ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	return &leaflabapipb.ListBoardsWithStateResponse{}, nil
}

func (f *overlayFakeAPIClient) GetRegionTree(ctx context.Context, in *leaflabapipb.GetRegionTreeRequest, opts ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	f.regionTreeRoots = append(f.regionTreeRoots, in.GetRootRegionId())
	if f.regionTreeResp != nil {
		return f.regionTreeResp, nil
	}
	return &leaflabapipb.GetRegionTreeResponse{}, nil
}

func (f *overlayFakeAPIClient) GetUserSettings(ctx context.Context, in *leaflabapipb.GetUserSettingsRequest, opts ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error) {
	return &leaflabapipb.GetUserSettingsResponse{}, nil
}

func TestHandleSensorHistory_OverlayRequestShapesAndPicker(t *testing.T) {
	from := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)

	fake := &overlayFakeAPIClient{
		regionTreeResp: &leaflabapipb.GetRegionTreeResponse{
			Regions: []*leaflabapipb.RegionTreeNode{{
				RegionId: 10,
				Name:     "Greenhouse",
				Children: []*leaflabapipb.RegionTreeNode{{
					RegionId: 11,
					Name:     "North Bench",
				}},
			}},
		},
		queryReadingsFn: func(req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
			f := req.GetFilter()
			switch {
			case len(f.GetSensorIds()) > 0:
				return &leaflabapipb.QueryReadingsResponse{
					From:                 timestamppb.New(from),
					To:                   timestamppb.New(to),
					TimeZone:             "America/New_York",
					BucketWidth:          durationpb.New(5 * time.Minute),
					ExcludedInvalidCount: 2,
					PlacementInferred:    true,
					Series: []*leaflabapipb.ReadingSeries{
						{
							Label:      "Bed A Soil",
							SensorId:   7,
							SensorType: "soil_moisture",
							Unit:       "%",
							Points:     []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(from), Average: 40, Min: 39, Max: 41, Count: 2}},
						},
						{
							Label:      "Bed B Soil",
							SensorId:   8,
							SensorType: "soil_moisture",
							Unit:       "%",
							Points:     []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(from), Average: 45, Min: 44, Max: 46, Count: 2}},
						},
					},
				}, nil
			case len(f.GetRegionIds()) > 0:
				return &leaflabapipb.QueryReadingsResponse{
					From:                 timestamppb.New(from),
					To:                   timestamppb.New(to),
					TimeZone:             "America/New_York",
					BucketWidth:          durationpb.New(5 * time.Minute),
					ExcludedInvalidCount: 3,
					Series: []*leaflabapipb.ReadingSeries{{
						Label:      "Greenhouse avg",
						SensorType: "soil_moisture",
						Unit:       "%",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(from), Average: 42, Min: 39, Max: 46, Count: 4, SensorCount: 2},
						},
					}},
				}, nil
			case req.GetWholePeriod():
				return &leaflabapipb.QueryReadingsResponse{
					Series: []*leaflabapipb.ReadingSeries{
						{Label: "Bed A Soil", SensorId: 7, SensorType: "soil_moisture", Unit: "%"},
						{Label: "Bed B Soil", SensorId: 8, SensorType: "soil_moisture", Unit: "%"},
						{Label: "Bed C Soil", SensorId: 9, SensorType: "soil_moisture", Unit: "%"},
					},
				}, nil
			default:
				t.Fatalf("unexpected QueryReadingsRequest: %v", req)
				return nil, nil
			}
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	q := "from=" + strconvFormat(from.Unix()) + "&to=" + strconvFormat(to.Unix()) +
		"&overlay_sensor=8&overlay_sensor=7&overlay_sensor=8&overlay_region=10"
	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", q))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.regionTreeRoots) != 1 || fake.regionTreeRoots[0] != 0 {
		t.Fatalf("GetRegionTree roots = %v, want [0]", fake.regionTreeRoots)
	}
	if len(fake.queryReqs) != 3 {
		t.Fatalf("QueryReadings calls = %d, want 3 (main+sensors, region, picker)", len(fake.queryReqs))
	}

	mainReq := fake.queryReqs[0]
	if ids := mainReq.GetFilter().GetSensorIds(); len(ids) != 2 || ids[0] != 7 || ids[1] != 8 {
		t.Errorf("main sensor_ids = %v, want [7 8] (self and dup excluded)", ids)
	}

	regionReq := fake.queryReqs[1]
	if rids := regionReq.GetFilter().GetRegionIds(); len(rids) != 1 || rids[0] != 10 {
		t.Errorf("region_ids = %v, want [10]", rids)
	}
	if sts := regionReq.GetFilter().GetSensorTypes(); len(sts) != 1 || sts[0] != "soil_moisture" {
		t.Errorf("region sensor_types = %v, want [soil_moisture]", sts)
	}
	if regionReq.GetGrouping() != leaflabapipb.Grouping_GROUPING_AVERAGE {
		t.Errorf("region grouping = %v, want GROUPING_AVERAGE", regionReq.GetGrouping())
	}
	if regionReq.GetTimeZone() != "America/New_York" {
		t.Errorf("region time_zone = %q, want America/New_York", regionReq.GetTimeZone())
	}
	if regionReq.GetBucketWidth().AsDuration() != 5*time.Minute {
		t.Errorf("region bucket_width = %v, want 5m", regionReq.GetBucketWidth().AsDuration())
	}
	if regionReq.GetFrom().AsTime().Unix() != from.Unix() || regionReq.GetTo().AsTime().Unix() != to.Unix() {
		t.Errorf("region range mismatch")
	}

	pickerReq := fake.queryReqs[2]
	if !pickerReq.GetWholePeriod() {
		t.Errorf("picker whole_period = false, want true")
	}
	if sts := pickerReq.GetFilter().GetSensorTypes(); len(sts) != 1 || sts[0] != "soil_moisture" {
		t.Errorf("picker sensor_types = %v, want [soil_moisture]", sts)
	}
	if pickerReq.GetTimeZone() != "America/New_York" {
		t.Errorf("picker time_zone = %q, want America/New_York", pickerReq.GetTimeZone())
	}

	body := rec.Body.String()
	for _, want := range []string{
		`<option value="sensor:9">Bed C Soil</option>`,
		`<option value="region:11">North Bench</option>`,
		`Greenhouse avg averages 2 sensors.`,
		`2 readings in this range were marked invalid and left out.`,
		`3 readings for`,
		`Sensor placement was inferred from current placement`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page", want)
		}
	}
	if strings.Contains(body, `<option value="sensor:7">`) {
		t.Errorf("expected main sensor 7 excluded from picker options")
	}
}

func TestHandleSensorHistoryData_UnitMismatchNoticeAndBucketWidthFallback(t *testing.T) {
	from := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)

	regionAttempts := 0
	fake := &overlayFakeAPIClient{
		queryReadingsFn: func(req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
			if len(req.GetFilter().GetSensorIds()) > 0 {
				return &leaflabapipb.QueryReadingsResponse{
					From:        timestamppb.New(from),
					To:          timestamppb.New(to),
					TimeZone:    "UTC",
					BucketWidth: durationpb.New(5 * time.Minute),
					Series: []*leaflabapipb.ReadingSeries{
						{
							Label:      "Temp C",
							SensorId:   7,
							SensorType: "temperature",
							Unit:       "C",
							Points:     []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(from), Average: 20, Min: 20, Max: 20, Count: 1}},
						},
						{
							Label:      "Temp F",
							SensorId:   8,
							SensorType: "temperature",
							Unit:       "F",
							Points:     []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(from), Average: 68, Min: 68, Max: 68, Count: 1}},
						},
					},
				}, nil
			}
			regionAttempts++
			if req.GetBucketWidth() != nil {
				return nil, status.Error(codes.InvalidArgument, "unsupported bucket_width 5m0s")
			}
			return &leaflabapipb.QueryReadingsResponse{
				From:        timestamppb.New(from),
				To:          timestamppb.New(to),
				TimeZone:    "UTC",
				BucketWidth: durationpb.New(15 * time.Minute),
				Series: []*leaflabapipb.ReadingSeries{{
					Label:      "Room Avg",
					SensorType: "temperature",
					Unit:       "F",
					Points:     []*leaflabapipb.SeriesPoint{{Time: timestamppb.New(from), Average: 70, Min: 68, Max: 72, Count: 2, SensorCount: 2}},
				}},
			}, nil
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	q := "from=" + strconvFormat(from.Unix()) + "&to=" + strconvFormat(to.Unix()) + "&overlay_sensor=8&overlay_region=10"
	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", q))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if regionAttempts != 2 {
		t.Fatalf("region attempts = %d, want 2 (initial with width + retry without width)", regionAttempts)
	}

	var got components.TimeSeriesData
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(got.Series) != 1 || got.Series[0].Label != "Temp C" {
		t.Fatalf("series = %+v, want only Temp C", got.Series)
	}
	joined := strings.Join(got.Notices, " | ")
	for _, want := range []string{
		`Skipped "Temp F": unit "F" does not match "C".`,
		`Skipped "Room Avg": unit "F" does not match "C".`,
		`15 minutes`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in notices %q", want, joined)
		}
	}
}

func TestHandleSensorHistoryData_TooManySeriesShowsAPIMessage(t *testing.T) {
	fake := &overlayFakeAPIClient{
		queryReadingsFn: func(req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
			return nil, status.Error(codes.InvalidArgument, "too many distinct sensor_ids: 11 exceeds limit 10")
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "preset=1h&overlay_sensor=8"))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if !strings.Contains(rec.Body.String(), "too many distinct sensor_ids: 11 exceeds limit 10") {
		t.Errorf("expected API refusal message in body, got %q", rec.Body.String())
	}
}

func TestHandleSensorHistory_RangeInputParsedInSavedTimeZoneDST(t *testing.T) {
	// July in America/New_York is EDT (UTC-4), January is EST (UTC-5).
	fake := &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"},
		queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
			TimeZone: "America/New_York",
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("7", "from=2026-01-15T12:00:00&to=2026-07-15T12:00:00"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReadingsReqs) != 1 {
		t.Fatalf("QueryReadings calls = %d, want 1", len(fake.queryReadingsReqs))
	}
	got := fake.queryReadingsReqs[0]
	wantFrom := time.Date(2026, 1, 15, 17, 0, 0, 0, time.UTC) // EST: +5h
	wantTo := time.Date(2026, 7, 15, 16, 0, 0, 0, time.UTC)   // EDT: +4h
	if !got.GetFrom().AsTime().Equal(wantFrom) {
		t.Errorf("from = %v, want %v (EST UTC-5)", got.GetFrom().AsTime(), wantFrom)
	}
	if !got.GetTo().AsTime().Equal(wantTo) {
		t.Errorf("to = %v, want %v (EDT UTC-4)", got.GetTo().AsTime(), wantTo)
	}
	if got.GetTimeZone() != "" {
		t.Errorf("time_zone = %q, want empty", got.GetTimeZone())
	}
	body := rec.Body.String()
	for _, want := range []string{"Start (America/New_York)", "End (America/New_York)"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page", want)
		}
	}
}

func TestHandleSensorHistoryData_RangeInputParsedInSavedTimeZoneDST(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"},
		queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
			TimeZone: "America/New_York",
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("7", "from=2026-07-15T08:30:00&to=2026-07-15T09:30:00"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	got := fake.queryReadingsReqs[0]
	wantFrom := time.Date(2026, 7, 15, 12, 30, 0, 0, time.UTC) // EDT: +4h
	wantTo := time.Date(2026, 7, 15, 13, 30, 0, 0, time.UTC)   // EDT: +4h
	if !got.GetFrom().AsTime().Equal(wantFrom) {
		t.Errorf("from = %v, want %v", got.GetFrom().AsTime(), wantFrom)
	}
	if !got.GetTo().AsTime().Equal(wantTo) {
		t.Errorf("to = %v, want %v", got.GetTo().AsTime(), wantTo)
	}
	if got.GetTimeZone() != "" {
		t.Errorf("time_zone = %q, want empty", got.GetTimeZone())
	}
}

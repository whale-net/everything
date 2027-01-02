package main

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type locationDashboardFakeAPIClient struct {
	leaflabapipb.LeafLabAPIClient

	regionTreeResp   *leaflabapipb.GetRegionTreeResponse
	regionTreeErr    error
	userSettingsResp *leaflabapipb.GetUserSettingsResponse
	userSettingsErr  error
	sensorsResp      *leaflabapipb.ListSensorsResponse
	sensorsErr       error

	queryReqs   []*leaflabapipb.QueryReadingsRequest
	queryFunc   func(ctx context.Context, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error)
	sensorsReqs []*leaflabapipb.ListSensorsRequest
}

// ListBoardsWithState answers no shared boards: these fakes see only own boards.
func (f *locationDashboardFakeAPIClient) ListBoardsWithState(context.Context, *leaflabapipb.ListBoardsWithStateRequest, ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	return &leaflabapipb.ListBoardsWithStateResponse{}, nil
}

func (f *locationDashboardFakeAPIClient) GetRegionTree(_ context.Context, _ *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	if f.regionTreeErr != nil {
		return nil, f.regionTreeErr
	}
	if f.regionTreeResp != nil {
		return f.regionTreeResp, nil
	}
	return &leaflabapipb.GetRegionTreeResponse{
		Regions: []*leaflabapipb.RegionTreeNode{
			{RegionId: 42, Name: "Greenhouse"},
		},
	}, nil
}

func (f *locationDashboardFakeAPIClient) GetUserSettings(_ context.Context, _ *leaflabapipb.GetUserSettingsRequest, _ ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error) {
	if f.userSettingsErr != nil {
		return nil, f.userSettingsErr
	}
	if f.userSettingsResp != nil {
		return f.userSettingsResp, nil
	}
	return &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"}, nil
}

func (f *locationDashboardFakeAPIClient) QueryReadings(ctx context.Context, req *leaflabapipb.QueryReadingsRequest, _ ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	f.queryReqs = append(f.queryReqs, req)
	if f.queryFunc != nil {
		return f.queryFunc(ctx, req)
	}
	return &leaflabapipb.QueryReadingsResponse{}, nil
}

func (f *locationDashboardFakeAPIClient) ListSensors(_ context.Context, req *leaflabapipb.ListSensorsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	f.sensorsReqs = append(f.sensorsReqs, req)
	if f.sensorsErr != nil {
		return nil, f.sensorsErr
	}
	if f.sensorsResp != nil {
		return f.sensorsResp, nil
	}
	return &leaflabapipb.ListSensorsResponse{}, nil
}

func newLocationDashboardRequest(regionID, rawQuery string) *http.Request {
	target := "/regions/" + regionID + "/dashboard"
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.SetPathValue("region_id", regionID)
	return req
}

func TestHandleLocationDashboard_Default7dRangeAndSeparateAverage(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fake := &locationDashboardFakeAPIClient{
		queryFunc: func(_ context.Context, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
			if req.GetGrouping() == leaflabapipb.Grouping_GROUPING_AVERAGE {
				return &leaflabapipb.QueryReadingsResponse{
					Series: []*leaflabapipb.ReadingSeries{
						{
							Label:      "temperature average",
							SensorType: "temperature",
							Unit:       "C",
							Points: []*leaflabapipb.SeriesPoint{
								{Time: timestamppb.New(t0), Average: 21.5, Min: 20, Max: 23, Count: 2},
							},
						},
					},
				}, nil
			}
			// Simulate two pages for per-sensor readings.
			if req.GetPageToken() == "" {
				return &leaflabapipb.QueryReadingsResponse{
					Series: []*leaflabapipb.ReadingSeries{
						{
							SensorId:      101,
							SensorName:    "Bench Temp A",
							BoardId:       1,
							BoardName:     "ESP-A",
							SensorType:    "temperature",
							Unit:          "C",
							LocationPaths: []string{"Greenhouse / Bench A"},
							Points: []*leaflabapipb.SeriesPoint{
								{Time: timestamppb.New(t0), Average: 20.0, Min: 20.0, Max: 20.0, Count: 1},
							},
						},
					},
					NextPageToken: "page-2",
				}, nil
			}
			return &leaflabapipb.QueryReadingsResponse{
				Series: []*leaflabapipb.ReadingSeries{
					{
						SensorId:      102,
						SensorName:    "Bench Temp B",
						BoardId:       2,
						BoardName:     "ESP-B",
						SensorType:    "temperature",
						Unit:          "C",
						LocationPaths: []string{"Greenhouse / Bench B"},
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(t0), Average: 23.0, Min: 23.0, Max: 23.0, Count: 1},
						},
					},
				},
			}, nil
		},
	}

	app := &App{api: &LeafLabClient{api: fake}}
	rec := httptest.NewRecorder()
	app.handleLocationDashboard(rec, newLocationDashboardRequest("42", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	// Expect 2 paged per-sensor calls + 1 unpaged GROUPING_AVERAGE call.
	if len(fake.queryReqs) != 3 {
		t.Fatalf("len(queryReqs) = %d, want 3", len(fake.queryReqs))
	}
	perSensorReq1 := fake.queryReqs[0]
	perSensorReq2 := fake.queryReqs[1]
	avgReq := fake.queryReqs[2]

	// Default window should be 7 days.
	dur := perSensorReq1.GetTo().AsTime().Sub(perSensorReq1.GetFrom().AsTime())
	if dur != 7*24*time.Hour {
		t.Errorf("default range duration = %v, want 168h0m0s", dur)
	}
	if perSensorReq1.GetPageSize() == 0 {
		t.Errorf("per-sensor request should be paged (page_size > 0)")
	}
	if perSensorReq2.GetPageToken() != "page-2" {
		t.Errorf("second per-sensor page_token = %q, want %q", perSensorReq2.GetPageToken(), "page-2")
	}

	// Separate unpaged GROUPING_AVERAGE request for the exact same [from, to) and time_zone.
	if avgReq.GetGrouping() != leaflabapipb.Grouping_GROUPING_AVERAGE {
		t.Errorf("average req grouping = %v, want GROUPING_AVERAGE", avgReq.GetGrouping())
	}
	if avgReq.GetPageSize() != 0 {
		t.Errorf("average req page_size = %d, want 0 (unpaged)", avgReq.GetPageSize())
	}
	if len(avgReq.GetFilter().GetRegionIds()) != 1 || avgReq.GetFilter().GetRegionIds()[0] != 42 {
		t.Errorf("average req region_ids = %v, want [42]", avgReq.GetFilter().GetRegionIds())
	}
	if !avgReq.GetFrom().AsTime().Equal(perSensorReq1.GetFrom().AsTime()) || !avgReq.GetTo().AsTime().Equal(perSensorReq1.GetTo().AsTime()) {
		t.Errorf("average req range [%v, %v) != per-sensor range [%v, %v)",
			avgReq.GetFrom().AsTime(), avgReq.GetTo().AsTime(),
			perSensorReq1.GetFrom().AsTime(), perSensorReq1.GetTo().AsTime())
	}
	if avgReq.GetTimeZone() != "America/New_York" || perSensorReq1.GetTimeZone() != "America/New_York" {
		t.Errorf("time_zone mismatch: per-sensor=%q avg=%q, want America/New_York", perSensorReq1.GetTimeZone(), avgReq.GetTimeZone())
	}

	// ListSensors filtered by region_id = 42.
	if len(fake.sensorsReqs) != 1 || fake.sensorsReqs[0].RegionId == nil || fake.sensorsReqs[0].GetRegionId() != 42 {
		t.Fatalf("sensorsReqs = %+v, want single request with region_id=42", fake.sensorsReqs)
	}

	body := html.UnescapeString(rec.Body.String())
	for _, want := range []string{
		"Greenhouse Dashboard",
		`href="/regions/42"`,
		"America/New_York",
		"Bench Temp A · ESP-A · Greenhouse / Bench A",
		"Bench Temp B · ESP-B · Greenhouse / Bench B",
		"temperature average",
		`"is_average":true`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("response body missing %q", want)
		}
	}
}

func TestHandleLocationDashboard_ExplicitFromToQueryParams(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	fake := &locationDashboardFakeAPIClient{}
	app := &App{api: &LeafLabClient{api: fake}}

	q := url.Values{}
	q.Set("from", "1796083200")
	q.Set("to", "1796342400")
	rec := httptest.NewRecorder()
	app.handleLocationDashboard(rec, newLocationDashboardRequest("42", q.Encode()))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReqs) != 2 {
		t.Fatalf("len(queryReqs) = %d, want 2 (per-sensor + average)", len(fake.queryReqs))
	}
	for i, qr := range fake.queryReqs {
		if qr.GetFrom().AsTime().Unix() != from.Unix() || qr.GetTo().AsTime().Unix() != to.Unix() {
			t.Errorf("queryReqs[%d] range = [%d, %d), want [%d, %d)",
				i, qr.GetFrom().AsTime().Unix(), qr.GetTo().AsTime().Unix(), from.Unix(), to.Unix())
		}
	}
	if fake.queryReqs[1].GetGrouping() != leaflabapipb.Grouping_GROUPING_AVERAGE {
		t.Errorf("second request grouping = %v, want GROUPING_AVERAGE", fake.queryReqs[1].GetGrouping())
	}
}

func TestHandleLocationDashboard_SilentSensorsAndEmptyState(t *testing.T) {
	fake := &locationDashboardFakeAPIClient{
		sensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{
					SensorId:            201,
					SensorName:          "Silent Soil Probe",
					BoardId:             7,
					BoardName:           "Board-7",
					SensorType:          "soil_moisture",
					Unit:                "%",
					CurrentLocationPath: "Greenhouse / Bench C",
				},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleLocationDashboard(rec, newLocationDashboardRequest("42", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"No data in this range",
		"Silent Soil Probe",
		"Board-7",
		"Greenhouse / Bench C",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("response body missing %q", want)
		}
	}
}

func TestHandleLocationDashboard_SilentSensorExcludesSensorWithData(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fake := &locationDashboardFakeAPIClient{
		sensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 101, SensorName: "Active Sensor", BoardId: 1, BoardName: "ESP-A", SensorType: "temperature", Unit: "C"},
				{SensorId: 102, SensorName: "Quiet Sensor", BoardId: 2, BoardName: "ESP-B", SensorType: "temperature", Unit: "C"},
			},
		},
		queryFunc: func(_ context.Context, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
			if req.GetGrouping() == leaflabapipb.Grouping_GROUPING_AVERAGE {
				return &leaflabapipb.QueryReadingsResponse{}, nil
			}
			return &leaflabapipb.QueryReadingsResponse{
				Series: []*leaflabapipb.ReadingSeries{
					{
						SensorId:   101,
						SensorName: "Active Sensor",
						BoardId:    1,
						BoardName:  "ESP-A",
						SensorType: "temperature",
						Unit:       "C",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(t0), Average: 22.0, Min: 22.0, Max: 22.0, Count: 1},
						},
					},
				},
			}, nil
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleLocationDashboard(rec, newLocationDashboardRequest("42", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	silentIdx := strings.Index(body, "dashboard-silent-sensors")
	if silentIdx < 0 {
		t.Fatalf("expected silent sensors section in body")
	}
	silentSection := body[silentIdx:]
	if !strings.Contains(silentSection, "Quiet Sensor") {
		t.Errorf("expected Quiet Sensor in silent sensors section")
	}
	if strings.Contains(silentSection, "Active Sensor") {
		t.Errorf("Active Sensor should not be listed as silent")
	}
}

func TestHandleLocationDashboard_UnauthenticatedRedirectPreservesQuery(t *testing.T) {
	fake := &locationDashboardFakeAPIClient{
		regionTreeErr: status.Error(codes.Unauthenticated, "token expired"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleLocationDashboard(rec, newLocationDashboardRequest("42", "from=1796083200&to=1796342400"))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	loc := rec.Header().Get("Location")
	want := "/auth/login?next=" + url.QueryEscape("/regions/42/dashboard?from=1796083200&to=1796342400")
	if loc != want {
		t.Errorf("Location = %q, want %q", loc, want)
	}
}

func TestHandleLocationDashboard_RegionsDetailIncludesDashboardLink(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		regionTreeByRoot: map[int64]*leaflabapipb.GetRegionTreeResponse{
			0: {Regions: regionForestFixture()},
			1: {Regions: []*leaflabapipb.RegionTreeNode{regionForestFixture()[0]}},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleRegionDetail(rec, newRegionDetailGetRequest("1"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `href="/regions/1/dashboard"`) {
		t.Errorf("expected location detail page to link to /regions/1/dashboard")
	}
}

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type boardDashboardFakeAPIClient struct {
	leaflabapipb.LeafLabAPIClient

	userSettingsResp *leaflabapipb.GetUserSettingsResponse
	userSettingsErr  error

	queryPages []*leaflabapipb.QueryReadingsResponse
	queryErr   error
	queryReqs  []*leaflabapipb.QueryReadingsRequest

	listSensorsResp *leaflabapipb.ListSensorsResponse
	listSensorsErr  error
	listSensorsReqs []*leaflabapipb.ListSensorsRequest
}

// ListBoardsWithState answers no shared boards: these fakes see only own boards.
func (f *boardDashboardFakeAPIClient) ListBoardsWithState(context.Context, *leaflabapipb.ListBoardsWithStateRequest, ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	return &leaflabapipb.ListBoardsWithStateResponse{}, nil
}

func (f *boardDashboardFakeAPIClient) GetUserSettings(ctx context.Context, in *leaflabapipb.GetUserSettingsRequest, opts ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error) {
	if f.userSettingsErr != nil {
		return nil, f.userSettingsErr
	}
	if f.userSettingsResp != nil {
		return f.userSettingsResp, nil
	}
	return &leaflabapipb.GetUserSettingsResponse{TimeZone: "UTC"}, nil
}

func (f *boardDashboardFakeAPIClient) QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, opts ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	f.queryReqs = append(f.queryReqs, in)
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	idx := len(f.queryReqs) - 1
	if idx < len(f.queryPages) {
		return f.queryPages[idx], nil
	}
	return &leaflabapipb.QueryReadingsResponse{}, nil
}

func (f *boardDashboardFakeAPIClient) ListSensors(ctx context.Context, in *leaflabapipb.ListSensorsRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	f.listSensorsReqs = append(f.listSensorsReqs, in)
	if f.listSensorsErr != nil {
		return nil, f.listSensorsErr
	}
	if f.listSensorsResp != nil {
		return f.listSensorsResp, nil
	}
	return &leaflabapipb.ListSensorsResponse{}, nil
}

func newBoardDashboardReq(target string, boardID string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.SetPathValue("board_id", boardID)
	return req
}

func TestHandleBoardDashboard_Default7dRange(t *testing.T) {
	fake := &boardDashboardFakeAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"},
		queryPages: []*leaflabapipb.QueryReadingsResponse{
			{
				Series: []*leaflabapipb.ReadingSeries{
					{
						SensorId:      10,
						SensorName:    "Air Temp",
						BoardId:       7,
						BoardName:     "Greenhouse Node",
						SensorType:    "temperature",
						Unit:          "C",
						LocationPaths: []string{"Yard / Greenhouse"},
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(time.Unix(1700000000, 0)), Average: 22.5, Count: 1},
						},
					},
				},
			},
		},
		listSensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 10, SensorName: "Air Temp", BoardId: 7, BoardName: "Greenhouse Node", SensorType: "temperature", Unit: "C"},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq("/boards/7/dashboard", "7"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReqs) != 1 {
		t.Fatalf("got %d QueryReadings calls, want 1", len(fake.queryReqs))
	}
	qReq := fake.queryReqs[0]
	if got := qReq.GetFilter().GetBoardIds(); len(got) != 1 || got[0] != 7 {
		t.Errorf("QueryReadings board_ids = %v, want [7]", got)
	}
	if qReq.GetTimeZone() != "America/New_York" {
		t.Errorf("QueryReadings time_zone = %q, want America/New_York", qReq.GetTimeZone())
	}
	dur := qReq.GetTo().AsTime().Sub(qReq.GetFrom().AsTime())
	if dur != 7*24*time.Hour {
		t.Errorf("default range duration = %v, want 168h", dur)
	}
	if len(fake.listSensorsReqs) != 1 || fake.listSensorsReqs[0].GetBoardId() != 7 {
		t.Errorf("ListSensors reqs = %v, want single call with board_id=7", fake.listSensorsReqs)
	}
	body := rec.Body.String()
	for _, want := range []string{"Greenhouse Node Dashboard", `/boards/7`, "America/New_York", "Air Temp"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
}

func TestHandleBoardDashboard_ExplicitFromTo(t *testing.T) {
	from := int64(1700000000)
	to := int64(1700086400)
	fake := &boardDashboardFakeAPIClient{
		queryPages: []*leaflabapipb.QueryReadingsResponse{{}},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	target := "/boards/42/dashboard?from=" + strconv.FormatInt(from, 10) + "&to=" + strconv.FormatInt(to, 10)
	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq(target, "42"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReqs) != 1 {
		t.Fatalf("got %d QueryReadings calls, want 1", len(fake.queryReqs))
	}
	qReq := fake.queryReqs[0]
	if got := qReq.GetFrom().AsTime().Unix(); got != from {
		t.Errorf("from = %d, want %d", got, from)
	}
	if got := qReq.GetTo().AsTime().Unix(); got != to {
		t.Errorf("to = %d, want %d", got, to)
	}
}

func TestHandleBoardDashboard_MultipleTypesAndUnitsSeparateCharts(t *testing.T) {
	from := int64(1700000000)
	to := int64(1700086400)
	fake := &boardDashboardFakeAPIClient{
		queryPages: []*leaflabapipb.QueryReadingsResponse{
			{
				Series: []*leaflabapipb.ReadingSeries{
					{
						SensorId:   1,
						SensorName: "Temp C",
						BoardId:    9,
						BoardName:  "Lab Board",
						SensorType: "temperature",
						Unit:       "C",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(time.Unix(from+60, 0)), Average: 20, Count: 1},
						},
					},
				},
				NextPageToken: "page-2",
			},
			{
				Series: []*leaflabapipb.ReadingSeries{
					{
						SensorId:   2,
						SensorName: "Temp F",
						BoardId:    9,
						BoardName:  "Lab Board",
						SensorType: "temperature",
						Unit:       "F",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(time.Unix(from+60, 0)), Average: 68, Count: 1},
						},
					},
					{
						SensorId:   3,
						SensorName: "RH",
						BoardId:    9,
						BoardName:  "Lab Board",
						SensorType: "humidity",
						Unit:       "%",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(time.Unix(from+60, 0)), Average: 55, Count: 1},
						},
					},
				},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	target := "/boards/9/dashboard?from=" + strconv.FormatInt(from, 10) + "&to=" + strconv.FormatInt(to, 10)
	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq(target, "9"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReqs) != 2 {
		t.Fatalf("got %d QueryReadings pages, want 2", len(fake.queryReqs))
	}
	body := rec.Body.String()
	if got := strings.Count(body, "dashboard-chart-card"); got != 3 {
		t.Errorf("got %d chart cards, want 3 (temperature/C, temperature/F, humidity/%%)", got)
	}
	for _, want := range []string{"temperature (C)", "temperature (F)", "humidity (%)"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected chart title %q in body", want)
		}
	}
}

func TestHandleBoardDashboard_SilentSensorsShown(t *testing.T) {
	from := int64(1700000000)
	to := int64(1700086400)
	fake := &boardDashboardFakeAPIClient{
		queryPages: []*leaflabapipb.QueryReadingsResponse{
			{
				Series: []*leaflabapipb.ReadingSeries{
					{
						SensorId:   1,
						SensorName: "Active Sensor",
						BoardId:    5,
						BoardName:  "Bench Board",
						SensorType: "temperature",
						Unit:       "C",
						Points: []*leaflabapipb.SeriesPoint{
							{Time: timestamppb.New(time.Unix(from+60, 0)), Average: 21, Count: 1},
						},
					},
				},
			},
		},
		listSensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 1, SensorName: "Active Sensor", BoardId: 5, BoardName: "Bench Board", SensorType: "temperature", Unit: "C"},
				{SensorId: 2, SensorName: "Quiet Sensor", BoardId: 5, BoardName: "Bench Board", SensorType: "humidity", Unit: "%", CurrentLocationPath: "Room A"},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	target := "/boards/5/dashboard?from=" + strconv.FormatInt(from, 10) + "&to=" + strconv.FormatInt(to, 10)
	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq(target, "5"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"dashboard-silent-sensors", "Quiet Sensor", "Room A"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
}

func TestHandleBoardDashboard_EmptyStateWhenNoReadings(t *testing.T) {
	from := int64(1700000000)
	to := int64(1700086400)
	fake := &boardDashboardFakeAPIClient{
		queryPages: []*leaflabapipb.QueryReadingsResponse{{}},
		listSensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 2, SensorName: "Idle Probe", BoardId: 3, BoardName: "Patio", SensorType: "temperature", Unit: "C"},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	target := "/boards/3/dashboard?from=" + strconv.FormatInt(from, 10) + "&to=" + strconv.FormatInt(to, 10)
	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq(target, "3"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"dashboard-empty-state", "No data in this range", "Idle Probe"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
	if strings.Contains(body, "dashboard-chart-card") {
		t.Errorf("did not expect chart cards when there are no readings")
	}
}

func TestHandleBoardDashboard_UnauthenticatedRedirectPreservesQuery(t *testing.T) {
	fake := &boardDashboardFakeAPIClient{
		queryErr: status.Error(codes.Unauthenticated, "token expired"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	target := "/boards/12/dashboard?from=1700000000&to=1700086400"
	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq(target, "12"))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	wantLoc := "/auth/login?next=" + url.QueryEscape(target)
	if got := rec.Header().Get("Location"); got != wantLoc {
		t.Errorf("Location = %q, want %q", got, wantLoc)
	}
}

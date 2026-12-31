package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Every owner-only route answers an API NotFound (a board, sensor or region
// the caller does not own) with HTTP 404, never a 500 or a 200 error banner.

func TestOwnedRouteNotFound_BoardDashboard_Returns404(t *testing.T) {
	fake := &boardDashboardFakeAPIClient{queryErr: status.Error(codes.NotFound, "board 7 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq("/boards/7/dashboard", "7"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestOwnedRouteNotFound_LocationDashboard_Returns404(t *testing.T) {
	fake := &locationDashboardFakeAPIClient{regionTreeErr: status.Error(codes.NotFound, "region 42 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleLocationDashboard(rec, newLocationDashboardRequest("42", ""))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestOwnedRouteNotFound_RegionDetail_Returns404(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		regionTreeErrByRoot: map[int64]error{42: status.Error(codes.NotFound, "region 42 not found")},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/regions/42", nil)
	req.SetPathValue("region_id", "42")
	app.handleRegionDetail(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestOwnedRouteNotFound_SensorTimeline_Returns404(t *testing.T) {
	fake := newSensorTimelineFake()
	fake.err = status.Error(codes.NotFound, "board 7 not found")

	if code, _ := sensorTimelinePage(t, fake, ""); code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", code, http.StatusNotFound)
	}
}

func TestOwnedRouteNotFound_SensorHistory_Returns404(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.NotFound, "sensor 9 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistory(rec, newSensorHistoryRequest("9", ""))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestOwnedRouteNotFound_SensorHistoryData_Returns404(t *testing.T) {
	fake := &fakeLeafLabAPIClient{queryReadingsErr: status.Error(codes.NotFound, "sensor 9 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSensorHistoryData(rec, newSensorHistoryDataRequest("9", "preset=1h"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestOwnedRouteNotFound_BoardDetail_Returns404(t *testing.T) {
	fake := &fakeLeafLabAPIClient{boardDetailErr: status.Error(codes.NotFound, "board 7 not found")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleBoardDetail(rec, newBoardDetailRequest("7"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestHandleSensorTypePicker_ListsTypes(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		listSensorTypesResp: &leaflabapipb.ListSensorTypesResponse{
			SensorTypes: []string{"humidity", "temperature"},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types", nil)
	app.handleSensorTypePicker(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`href="/dashboards/types/humidity"`,
		"humidity",
		`href="/dashboards/types/temperature"`,
		"temperature",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("picker HTML missing %q", want)
		}
	}
}

func TestHandleSensorTypePicker_EmptyList(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		listSensorTypesResp: &leaflabapipb.ListSensorTypesResponse{},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types", nil)
	app.handleSensorTypePicker(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "No sensor types found") {
		t.Errorf("expected empty state message, got %s", rec.Body.String())
	}
}

func TestHandleSensorTypePicker_UnauthenticatedRedirects(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		listSensorTypesErr: status.Error(codes.Unauthenticated, "token expired"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types", nil)
	app.handleSensorTypePicker(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	wantLoc := "/auth/login?next=" + url.QueryEscape("/dashboards/types")
	if got := rec.Header().Get("Location"); got != wantLoc {
		t.Errorf("Location = %q, want %q", got, wantLoc)
	}
}

func TestHandleSensorTypeDashboard_DefaultSevenDayRange(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"},
		queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
			Series: []*leaflabapipb.ReadingSeries{
				{
					SensorId:      1,
					SensorName:    "Bench A Temp",
					BoardId:       10,
					BoardName:     "ESP-1",
					SensorType:    "temperature",
					Unit:          "C",
					LocationPaths: []string{"Greenhouse / Bench A"},
					Points: []*leaflabapipb.SeriesPoint{
						{Time: timestamppb.New(time.Unix(1700001000, 0)), Average: 22.5, Min: 22.5, Max: 22.5, Count: 1},
					},
				},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature", nil)
	req.SetPathValue("sensor_type", "temperature")
	app.handleSensorTypeDashboard(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.queryReadingsReqs) != 1 {
		t.Fatalf("QueryReadings calls = %d, want 1", len(fake.queryReadingsReqs))
	}
	qReq := fake.queryReadingsReqs[0]
	if got := qReq.GetFilter().GetSensorTypes(); len(got) != 1 || got[0] != "temperature" {
		t.Errorf("SensorTypes filter = %v, want [temperature]", got)
	}
	if got := qReq.GetTimeZone(); got != "America/New_York" {
		t.Errorf("TimeZone = %q, want America/New_York", got)
	}
	span := qReq.GetTo().AsTime().Sub(qReq.GetFrom().AsTime())
	if span < 7*24*time.Hour-time.Minute || span > 7*24*time.Hour+time.Minute {
		t.Errorf("default span = %v, want ~7d", span)
	}
	if len(fake.listSensorsReqs) != 1 || fake.listSensorsReqs[0].GetSensorType() != "temperature" {
		t.Errorf("ListSensors reqs = %v, want single request for temperature", fake.listSensorsReqs)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"temperature Dashboard",
		`href="/dashboards/types"`,
		"America/New_York",
		"Bench A Temp",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard HTML missing %q", want)
		}
	}
}

func TestHandleSensorTypeDashboard_ExplicitRangeAcrossLocationsAndSilentSensors(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		queryReadingsResp: &leaflabapipb.QueryReadingsResponse{
			Series: []*leaflabapipb.ReadingSeries{
				{
					SensorId:      1,
					SensorName:    "Temp North",
					BoardId:       10,
					BoardName:     "ESP-North",
					SensorType:    "temperature",
					Unit:          "C",
					LocationPaths: []string{"Greenhouse / North", "Greenhouse / Bench B"},
					Points: []*leaflabapipb.SeriesPoint{
						{Time: timestamppb.New(time.Unix(1700010000, 0)), Average: 21.0, Min: 21.0, Max: 21.0, Count: 1},
					},
				},
				{
					SensorId:      2,
					SensorName:    "Temp South",
					BoardId:       20,
					BoardName:     "ESP-South",
					SensorType:    "temperature",
					Unit:          "F",
					LocationPaths: []string{"Shed / South"},
					Points: []*leaflabapipb.SeriesPoint{
						{Time: timestamppb.New(time.Unix(1700010000, 0)), Average: 70.0, Min: 70.0, Max: 70.0, Count: 1},
					},
				},
			},
		},
		listSensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 1, SensorName: "Temp North", BoardName: "ESP-North", SensorType: "temperature", Unit: "C"},
				{SensorId: 2, SensorName: "Temp South", BoardName: "ESP-South", SensorType: "temperature", Unit: "F"},
				{SensorId: 3, SensorName: "Quiet Temp", BoardName: "ESP-East", SensorType: "temperature", Unit: "C", CurrentLocationPath: "Nursery / East"},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature?from=1700000000&to=1700086400", nil)
	req.SetPathValue("sensor_type", "temperature")
	app.handleSensorTypeDashboard(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	qReq := fake.queryReadingsReqs[0]
	if qReq.GetFrom().AsTime().Unix() != 1700000000 || qReq.GetTo().AsTime().Unix() != 1700086400 {
		t.Errorf("QueryReadings window = [%d, %d), want [1700000000, 1700086400)", qReq.GetFrom().AsTime().Unix(), qReq.GetTo().AsTime().Unix())
	}
	body := rec.Body.String()
	// Both C and F charts render separately.
	if got := strings.Count(body, "dashboard-chart-card"); got != 2 {
		t.Errorf("dashboard-chart-card count = %d, want 2 (separate charts for C and F)", got)
	}
	for _, want := range []string{
		"temperature (C)",
		"temperature (F)",
		"Temp North · ESP-North · Greenhouse / North, Greenhouse / Bench B",
		"Temp South · ESP-South · Shed / South",
		"Quiet Temp",
		"ESP-East",
		"Nursery / East",
		"No data",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard HTML missing %q", want)
		}
	}
}

func TestHandleSensorTypeDashboard_EmptyStateWhenNoReadings(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		queryReadingsResp: &leaflabapipb.QueryReadingsResponse{},
		listSensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 3, SensorName: "Silent Sensor", BoardName: "ESP-3", SensorType: "temperature"},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature?from=1700000000&to=1700086400", nil)
	req.SetPathValue("sensor_type", "temperature")
	app.handleSensorTypeDashboard(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "No data in this range") {
		t.Errorf("expected empty state message")
	}
	if strings.Contains(body, "dashboard-chart-card") {
		t.Errorf("must not render empty chart cards")
	}
	if !strings.Contains(body, "Silent Sensor") {
		t.Errorf("expected silent sensor listed in empty state")
	}
}

func TestHandleSensorTypeDashboard_UnauthenticatedPreservesQueryString(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		queryReadingsErr: status.Error(codes.Unauthenticated, "token revoked"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rawURI := "/dashboards/types/temperature?from=1700000000&to=1700086400"
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, rawURI, nil)
	req.SetPathValue("sensor_type", "temperature")
	app.handleSensorTypeDashboard(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	wantLoc := "/auth/login?next=" + url.QueryEscape(rawURI)
	if got := rec.Header().Get("Location"); got != wantLoc {
		t.Errorf("Location = %q, want %q", got, wantLoc)
	}
}

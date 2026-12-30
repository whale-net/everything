package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	inactiveDashRange = "from=1700000000&to=1700086400"
	inactiveDashLive  = "Live Plotted"
	inactiveDashQuiet = "Live Quiet"
	inactiveDashOld   = "Old With Readings"
	inactiveDashEmpty = "Old Without Readings"
	inactiveDashGone  = "Retired Probe"
)

func inactiveDashSensors() *leaflabapipb.ListSensorsResponse {
	sensor := func(id int64, name string, state leaflabapipb.SensorState) *leaflabapipb.SensorSummary {
		return &leaflabapipb.SensorSummary{SensorId: id, SensorName: name, BoardId: 7, SensorType: "temperature", Unit: "C", State: state}
	}
	return &leaflabapipb.ListSensorsResponse{Sensors: []*leaflabapipb.SensorSummary{
		sensor(1, inactiveDashLive, leaflabapipb.SensorState_SENSOR_STATE_ACTIVE),
		sensor(2, inactiveDashQuiet, leaflabapipb.SensorState_SENSOR_STATE_ACTIVE),
		sensor(3, inactiveDashOld, leaflabapipb.SensorState_SENSOR_STATE_INACTIVE),
		sensor(4, inactiveDashEmpty, leaflabapipb.SensorState_SENSOR_STATE_INACTIVE),
		sensor(5, inactiveDashGone, leaflabapipb.SensorState_SENSOR_STATE_RETIRED),
	}}
}

// inactiveDashReadings has readings for sensors 1, 3 and 5, and an empty
// series for sensor 4.
func inactiveDashReadings() *leaflabapipb.QueryReadingsResponse {
	series := func(id int64, name, unit string, points int) *leaflabapipb.ReadingSeries {
		s := &leaflabapipb.ReadingSeries{SensorId: id, SensorName: name, BoardId: 7, SensorType: "temperature", Unit: unit}
		for i := 0; i < points; i++ {
			s.Points = append(s.Points, &leaflabapipb.SeriesPoint{Time: timestamppb.New(time.Unix(1700000060, 0)), Average: 20, Count: 1})
		}
		return s
	}
	return &leaflabapipb.QueryReadingsResponse{Series: []*leaflabapipb.ReadingSeries{
		series(1, inactiveDashLive, "C", 1),
		series(3, inactiveDashOld, "C", 1),
		series(3, inactiveDashOld, "F", 1),
		series(4, inactiveDashEmpty, "C", 0),
		series(5, inactiveDashGone, "C", 1),
	}}
}

func renderInactiveBoardDashboard(t *testing.T, query string) string {
	t.Helper()
	app := &App{api: &LeafLabClient{api: &boardDashboardFakeAPIClient{
		queryPages:      []*leaflabapipb.QueryReadingsResponse{inactiveDashReadings()},
		listSensorsResp: inactiveDashSensors(),
	}}}
	rec := httptest.NewRecorder()
	app.handleBoardDashboard(rec, newBoardDashboardReq("/boards/7/dashboard?"+query, "7"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return html.UnescapeString(rec.Body.String())
}

// inactiveDashNoData is the "no data in this range" sensor list, if rendered.
func inactiveDashNoData(body string) string {
	_, after, found := strings.Cut(body, "Sensors with no data in this range")
	if !found {
		return ""
	}
	list, _, _ := strings.Cut(after, "</ul>")
	return list
}

func TestHandleBoardDashboard_DefaultShowsActiveSensorsOnly(t *testing.T) {
	body := renderInactiveBoardDashboard(t, inactiveDashRange)

	assert.Contains(t, body, inactiveDashLive)
	for _, hidden := range []string{inactiveDashOld, inactiveDashEmpty, inactiveDashGone} {
		assert.NotContains(t, body, hidden)
	}
	assert.Contains(t, inactiveDashNoData(body), inactiveDashQuiet)
	assert.Contains(t, body, "1 inactive sensor hidden")
	assert.Contains(t, body, `href="/boards/7/dashboard?from=1700000000&sensors=all&to=1700086400"`)
}

func TestHandleBoardDashboard_SensorsAllShowsInactiveWithReadingsMarked(t *testing.T) {
	body := renderInactiveBoardDashboard(t, inactiveDashRange+"&sensors=all")

	assert.Contains(t, body, inactiveDashOld+" (inactive)", "chart series is marked")
	_, control, found := strings.Cut(body, "dashboard-inactive-control")
	require.True(t, found)
	control, _, _ = strings.Cut(control, "</ul>")
	assert.Equal(t, 1, strings.Count(control, inactiveDashOld), "listed once across units")
	assert.Contains(t, control, "Inactive")

	assert.Contains(t, body, inactiveDashLive)
	assert.NotContains(t, body, inactiveDashLive+" (inactive)")
	assert.NotContains(t, body, inactiveDashEmpty)
	assert.NotContains(t, body, inactiveDashGone)

	noData := inactiveDashNoData(body)
	assert.Contains(t, noData, inactiveDashQuiet)
	assert.NotContains(t, noData, inactiveDashOld)
	assert.Contains(t, body, `href="/boards/7/dashboard?from=1700000000&to=1700086400"`)
}

func TestHandleBoardDashboard_SensorsAllSurvivesRangeChange(t *testing.T) {
	body := renderInactiveBoardDashboard(t, inactiveDashRange+"&sensors=all")
	// The Apply form, and the preset buttons and drag-select script.
	assert.Contains(t, body, `<input type="hidden" name="sensors" value="all">`)
	assert.Contains(t, body, `data-extra-query="sensors=all"`)

	// Server-side redirects to the canonical range keep it too.
	for _, query := range []string{"preset=24h&sensors=all", "from=2026-12-01T00:00&to=2026-12-02T00:00&sensors=all"} {
		app := &App{api: &LeafLabClient{api: &boardDashboardFakeAPIClient{}}}
		rec := httptest.NewRecorder()
		app.handleBoardDashboard(rec, newBoardDashboardReq("/boards/7/dashboard?"+query, "7"))
		require.Equal(t, http.StatusSeeOther, rec.Code, query)
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "all", loc.Query().Get("sensors"), query)
	}
}

// With no readings at all, an inactive sensor must not show up as "no data".
func TestDashboards_InactiveAndRetiredNeverListedAsNoData(t *testing.T) {
	render := map[string]func(rec *httptest.ResponseRecorder, query string){
		"board": func(rec *httptest.ResponseRecorder, query string) {
			app := &App{api: &LeafLabClient{api: &boardDashboardFakeAPIClient{listSensorsResp: inactiveDashSensors()}}}
			app.handleBoardDashboard(rec, newBoardDashboardReq("/boards/7/dashboard?"+query, "7"))
		},
		"location": func(rec *httptest.ResponseRecorder, query string) {
			app := &App{api: &LeafLabClient{api: &locationDashboardFakeAPIClient{sensorsResp: inactiveDashSensors()}}}
			app.handleLocationDashboard(rec, newLocationDashboardRequest("42", query))
		},
		"type": func(rec *httptest.ResponseRecorder, query string) {
			app := &App{api: &LeafLabClient{api: &fakeLeafLabAPIClient{listSensorsResp: inactiveDashSensors()}}}
			req := httptest.NewRequest(http.MethodGet, "/dashboards/types/temperature?"+query, nil)
			req.SetPathValue("sensor_type", "temperature")
			app.handleSensorTypeDashboard(rec, req)
		},
	}
	for name, handle := range render {
		for _, query := range []string{inactiveDashRange, inactiveDashRange + "&sensors=all"} {
			t.Run(name+"?"+query, func(t *testing.T) {
				rec := httptest.NewRecorder()
				handle(rec, query)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				body := html.UnescapeString(rec.Body.String())

				noData := inactiveDashNoData(body)
				assert.Contains(t, noData, inactiveDashLive)
				assert.Contains(t, noData, inactiveDashQuiet)
				for _, hidden := range []string{inactiveDashOld, inactiveDashEmpty, inactiveDashGone} {
					assert.NotContains(t, body, hidden)
				}
			})
		}
	}
}

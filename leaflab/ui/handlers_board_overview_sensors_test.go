package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	hiddenRootRow  = `<h3 class="font-medium break-words">root-temp</h3>`
	listedCanopy   = `<h3 class="font-medium break-words">canopy-temp</h3>`
	eventsAllQuery = `hx-sse:connect="/boards/7/events?tab=overview&amp;sensors=all"`
)

// hiddenSensorFake is a board whose inactive root-temp has a change in status.
type hiddenSensorFake struct {
	*chipPageFake
	status leaflabapipb.SensorChangeStatus
}

func newHiddenSensorFake(status leaflabapipb.SensorChangeStatus) *hiddenSensorFake {
	fake := newChipPageFake(true)
	fake.boardDetailResp.Sensors = append(fake.boardDetailResp.Sensors, &leaflabapipb.SensorDetail{
		SensorId: 11, SensorName: "root-temp",
		State:          leaflabapipb.SensorState_SENSOR_STATE_INACTIVE,
		ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_STALE,
	})
	return &hiddenSensorFake{chipPageFake: fake, status: status}
}

func (f *hiddenSensorFake) ListSensorChanges(ctx context.Context, in *leaflabapipb.ListSensorChangesRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSensorChangesResponse, error) {
	resp, err := f.chipPageFake.ListSensorChanges(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	out := proto.Clone(resp).(*leaflabapipb.ListSensorChangesResponse)
	out.Changes[0].Status = f.status
	return out, nil
}

func hiddenSensorPage(t *testing.T, api leaflabapipb.LeafLabAPIClient, query string) string {
	t.Helper()
	app := &App{api: &LeafLabClient{api: api}}
	req := newBoardDetailRequest("7")
	req.URL.RawQuery = query
	rec := httptest.NewRecorder()
	app.handleBoardDetail(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

// Overview holds no change list or wiring history; the sensor changes tab does,
// and a waiting or rejected change shows there while its sensor is hidden.
func TestBoardOverviewHandler_ChangeShowsOnlyOnSensorChangesTab(t *testing.T) {
	for label, status := range map[string]leaflabapipb.SensorChangeStatus{
		"Waiting for the board": leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING,
		"Rejected":              leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED,
	} {
		t.Run(label, func(t *testing.T) {
			fake := newHiddenSensorFake(status)

			overview := hiddenSensorPage(t, fake, "")
			assert.Contains(t, overview, listedCanopy)
			assert.NotContains(t, overview, hiddenRootRow)
			assert.Contains(t, overview, "1 sensor hidden")
			assert.NotContains(t, overview, label)
			assert.NotContains(t, overview, "Wiring history")

			changes := hiddenSensorPage(t, fake, "tab=sensor-history")
			assert.Contains(t, changes, label)
			assert.Contains(t, changes, "root-temp")
		})
	}
}

func TestBoardOverviewHandler_SensorsAllListsHiddenAndKeepsTheChoice(t *testing.T) {
	fake := newHiddenSensorFake(leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING)

	body := hiddenSensorPage(t, fake, "sensors=all")

	assert.Contains(t, body, hiddenRootRow)
	assert.Contains(t, body, ">Inactive<")
	assert.Contains(t, body, eventsAllQuery)
	assert.NotContains(t, hiddenSensorPage(t, fake, ""), eventsAllQuery)
}

// Pushed updates keep the choice the stream was opened with.
func TestBoardOverviewEvents_KeepTheSensorsChoice(t *testing.T) {
	fake := newHiddenSensorFake(leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING)
	hub, closeBroker := newBoardEventsHub("", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { closeBroker() }) //nolint:errcheck
	srv := newLiveServer(t, fake, hub)

	all := nextFrame(t, openStream(t, srv.URL+"/boards/7/events?tab=overview&sensors=all"), 2*time.Second)
	assert.Contains(t, all, hiddenRootRow)

	active := nextFrame(t, openStream(t, srv.URL+"/boards/7/events?tab=overview"), 2*time.Second)
	assert.NotContains(t, active, hiddenRootRow)
	assert.Contains(t, active, "1 sensor hidden")
}

// A form post carries the choice in the address htmx reports.
func TestShowAllSensors_PostReadsTheCurrentAddress(t *testing.T) {
	for current, want := range map[string]bool{
		"https://leaflab.test/boards/7?sensors=all":  true,
		"https://leaflab.test/boards/7?tab=overview": false,
		"": false,
	} {
		req := httptest.NewRequest(http.MethodPost, "/boards/7/x", nil)
		req.Header.Set("HX-Current-URL", current)
		assert.Equal(t, want, showAllSensors(req), current)
	}
}

// The saved zone reaches the reading time on both the page and pushed updates.
func TestBoardOverview_LastReadingUsesTheSavedZone(t *testing.T) {
	const want = "Last reading 2026-12-30 20:12"
	fake := newHiddenSensorFake(leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING)
	fake.userSettingsResp = &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"}
	fake.boardDetailResp.Sensors[0].LatestReading = &leaflabapipb.LatestReading{
		Value: 20, Valid: true,
		RecordedAt: timestamppb.New(time.Date(2026, 12, 31, 1, 12, 7, 0, time.UTC)),
	}
	hub, closeBroker := newBoardEventsHub("", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { closeBroker() }) //nolint:errcheck
	srv := newLiveServer(t, fake, hub)

	assert.Contains(t, hiddenSensorPage(t, fake, ""), want)
	assert.Contains(t, nextFrame(t, openStream(t, srv.URL+"/boards/7/events?tab=overview"), 2*time.Second), want)
}

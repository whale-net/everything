package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type sensorTimelineFake struct {
	*fakeLeafLabAPIClient
	err error
}

func (f sensorTimelineFake) GetBoardSensorTimeline(context.Context, *leaflabapipb.GetBoardSensorTimelineRequest, ...grpc.CallOption) (*leaflabapipb.GetBoardSensorTimelineResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	start := timestamppb.New(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	end := timestamppb.New(time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC))
	address := uint32(0x44)
	return &leaflabapipb.GetBoardSensorTimelineResponse{
		DeviceId: "dev-7",
		Sensors: []*leaflabapipb.SensorTimelineRow{
			{
				SensorId: 1, SensorName: "canopy-temp", RegionName: "bench",
				State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
				Periods: []*leaflabapipb.SensorTimelinePeriod{
					{SensorName: "old-name", I2CAddress: &address, Start: start, End: end},
					{SensorName: "canopy-temp", RegionName: "bench", Start: end},
				},
			},
			{SensorId: 2, SensorName: "root-temp", State: leaflabapipb.SensorState_SENSOR_STATE_INACTIVE},
			{SensorId: 3, SensorName: "soil", State: leaflabapipb.SensorState_SENSOR_STATE_RETIRED},
		},
	}, nil
}

func sensorTimelinePage(t *testing.T, fake sensorTimelineFake, query string) (int, string) {
	t.Helper()
	app := &App{api: &LeafLabClient{api: fake}}
	req := newBoardDetailRequest("7")
	req.URL.RawQuery = query
	rec := httptest.NewRecorder()
	app.handleSensorTimeline(rec, req)
	return rec.Code, rec.Body.String()
}

func newSensorTimelineFake() sensorTimelineFake {
	return sensorTimelineFake{fakeLeafLabAPIClient: &fakeLeafLabAPIClient{
		userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "America/New_York"},
	}}
}

func TestSensorTimelinePage_ActiveOnlyByDefault(t *testing.T) {
	code, body := sensorTimelinePage(t, newSensorTimelineFake(), "")
	require.Equal(t, http.StatusOK, code)

	assert.Contains(t, body, `id="sensor-timeline-1"`)
	assert.NotContains(t, body, `id="sensor-timeline-2"`)
	assert.NotContains(t, body, `id="sensor-timeline-3"`)
	assert.Contains(t, body, "2 sensors hidden")
	assert.Contains(t, body, `href="/boards/7/timeline?sensors=all"`)
	assert.Contains(t, body, `href="/boards/7"`)
	assert.Contains(t, body, "/sensors/1/history?")
	// Start and end in the user's zone, and bars placed on the axis.
	assert.Contains(t, body, "2026-03-01 07:00")
	assert.Contains(t, body, "2026-03-02 07:00")
	assert.Contains(t, body, "America/New_York")
	assert.Contains(t, body, "old-name")
	assert.Contains(t, body, "Direct, 0x44")
	assert.Contains(t, body, "left:0.00%;width:")
}

func TestSensorTimelinePage_IncludesOthersWhenAsked(t *testing.T) {
	code, body := sensorTimelinePage(t, newSensorTimelineFake(), "sensors=all")
	require.Equal(t, http.StatusOK, code)

	for _, want := range []string{
		`id="sensor-timeline-2"`, `id="sensor-timeline-3"`, ">Inactive<", ">Retired<",
		"/sensors/2/history?", "/sensors/3/history?", "Active sensors only",
	} {
		assert.Contains(t, body, want)
	}
}

func TestSensorTimelinePage_UnknownBoardIsNotFound(t *testing.T) {
	fake := newSensorTimelineFake()
	fake.err = status.Error(codes.NotFound, "no board")
	code, _ := sensorTimelinePage(t, fake, "")
	assert.Equal(t, http.StatusNotFound, code)
}

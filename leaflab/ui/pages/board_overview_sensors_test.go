package pages

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	overviewHiddenEmptyText = "No active sensors."
	overviewShowAllHref     = `href="/boards/7?sensors=all"`
	overviewShowActiveHref  = `href="/boards/7"`
)

func overviewRow(name string) string {
	return `<h3 class="font-medium break-words">` + name + `</h3>`
}

func overviewSensor(id int64, name string, state leaflabapipb.SensorState) *leaflabapipb.SensorDetail {
	return &leaflabapipb.SensorDetail{
		SensorId: id, SensorName: name, State: state,
		ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_STALE,
	}
}

func overviewBody(t *testing.T, showAll bool, sensors ...*leaflabapipb.SensorDetail) string {
	t.Helper()
	page := view(TabOverview, boardDetailResp(7, "leaflab-aaaaaaaaaaaa", "", false, nil, sensors))
	page.ShowAll = showAll
	return renderPage(t, BoardDetail(layoutData(), page))
}

func mixedOverviewSensors() []*leaflabapipb.SensorDetail {
	return []*leaflabapipb.SensorDetail{
		overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE),
		overviewSensor(2, "soil-temp", leaflabapipb.SensorState_SENSOR_STATE_INACTIVE),
		overviewSensor(3, "old-temp", leaflabapipb.SensorState_SENSOR_STATE_RETIRED),
	}
}

func TestBoardOverview_HidesOtherSensorsAndCountsThem(t *testing.T) {
	body := overviewBody(t, false, mixedOverviewSensors()...)

	assert.Contains(t, body, overviewRow("air-temp"))
	assert.NotContains(t, body, overviewRow("soil-temp"))
	assert.NotContains(t, body, overviewRow("old-temp"))
	assert.Contains(t, body, "2 sensors hidden")
	assert.Contains(t, body, overviewShowAllHref)
	assert.Contains(t, body, `hx-push-url="true"`)
	assert.Contains(t, body, `id="board-page"`)
	assert.Contains(t, body, `href="/boards/7/timeline"`)
	assert.NotContains(t, body, overviewHiddenEmptyText)
}

func TestBoardOverview_AllHiddenStillOffersTheControl(t *testing.T) {
	body := overviewBody(t, false, mixedOverviewSensors()[1])

	assert.NotContains(t, body, overviewRow("soil-temp"))
	assert.Contains(t, body, "1 sensor hidden")
	assert.Contains(t, body, overviewShowAllHref)
	assert.Contains(t, body, overviewHiddenEmptyText)
}

func TestBoardOverview_ShowAllBadgesInactiveAndRetired(t *testing.T) {
	body := overviewBody(t, true, mixedOverviewSensors()...)

	for _, name := range []string{"air-temp", "soil-temp", "old-temp"} {
		assert.Contains(t, body, overviewRow(name))
	}
	assert.Contains(t, body, ">Inactive<")
	assert.Contains(t, body, ">Retired<")
	assert.NotContains(t, body, "hidden</span>")
	assert.Contains(t, body, "Show active only")
	assert.Contains(t, body, overviewShowActiveHref)
}

// An unreported state counts as active, and a board with nothing hidden gets
// no control either way.
func TestBoardOverview_NoControlWhenEverySensorIsActive(t *testing.T) {
	for _, showAll := range []bool{false, true} {
		body := overviewBody(t, showAll,
			overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE),
			overviewSensor(2, "new-temp", leaflabapipb.SensorState_SENSOR_STATE_UNSPECIFIED))

		assert.Contains(t, body, overviewRow("new-temp"))
		assert.NotContains(t, body, "Show all sensors")
		assert.NotContains(t, body, "Show active only")
		assert.NotContains(t, body, ">Inactive<")
	}
}

func TestBoardOverview_DisabledBadge(t *testing.T) {
	sensor := overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE)
	assert.NotContains(t, overviewBody(t, false, sensor), ">Disabled<")

	sensor.Disabled = true
	assert.Contains(t, overviewBody(t, false, sensor), ">Disabled<")
}

func TestBoardOverview_SaysWhenTheLastReadingArrived(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	sensor := overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE)
	sensor.LatestReading = &leaflabapipb.LatestReading{Value: 20, Valid: true, RecordedAt: timestamppb.New(at)}

	assert.Contains(t, overviewBody(t, false, sensor), "Last reading 2026-05-01 12:00")
}

// The reading time follows the viewer's zone, including across a date change.
func TestBoardOverview_LastReadingIsInTheViewersZone(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	sensor := overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE)
	sensor.LatestReading = &leaflabapipb.LatestReading{
		Value: 20, Valid: true,
		RecordedAt: timestamppb.New(time.Date(2026, 12, 31, 1, 12, 7, 0, time.UTC)),
	}
	page := view(TabOverview, boardDetailResp(7, "leaflab-aaaaaaaaaaaa", "", false, nil, []*leaflabapipb.SensorDetail{sensor}))
	page.TimeZone, page.TimeLocation = "America/New_York", loc

	body := renderPage(t, BoardDetail(layoutData(), page))

	assert.Contains(t, body, "Last reading 2026-12-30 20:12")
	assert.NotContains(t, body, "2026-12-31")
}

func TestBoardOverview_LatestValueIsRounded(t *testing.T) {
	for name, tc := range map[string]struct {
		value     float64
		unit      string
		valid     bool
		want, raw string
	}{
		"long float":         {1903.8753662109375, "lx", true, "1903.88 lx", "1903.875"},
		"negative":           {-4.126999855041504, "degC", true, "-4.13 degC", "-4.126"},
		"no unit":            {0.3333333432674408, "", true, "0.33", "0.333"},
		"invalid is rounded": {999.9000244140625, "degC", false, "999.9 degC", "999.9000"},
	} {
		t.Run(name, func(t *testing.T) {
			sensor := overviewSensor(1, "light", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE)
			sensor.Unit = tc.unit
			sensor.LatestReading = &leaflabapipb.LatestReading{Value: tc.value, Valid: tc.valid, RecordedAt: timestamppb.Now()}

			body := overviewBody(t, false, sensor)

			assert.Contains(t, body, tc.want)
			assert.NotContains(t, body, tc.raw)
		})
	}
}

const overviewWaitingText = "Waiting for a first reading."

func ownedOverviewBody(t *testing.T, sensors ...*leaflabapipb.SensorDetail) string {
	t.Helper()
	page := view(TabOverview, boardDetailResp(7, "leaflab-aaaaaaaaaaaa", "", true, nil, sensors))
	return renderPage(t, BoardDetail(layoutData(), page))
}

func TestBoardOverview_WaitingNoticeWhenNoSensorHasAReading(t *testing.T) {
	body := ownedOverviewBody(t,
		overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE),
		overviewSensor(2, "soil-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE))

	assert.Contains(t, body, overviewWaitingText)
	assert.Contains(t, body, overviewRow("air-temp"))
}

func TestBoardOverview_NoWaitingNoticeWhenAReadingIsVisible(t *testing.T) {
	read := overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE)
	read.LatestReading = &leaflabapipb.LatestReading{Value: 20, Valid: true, RecordedAt: timestamppb.Now()}

	body := ownedOverviewBody(t, read,
		overviewSensor(2, "soil-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE))

	assert.NotContains(t, body, overviewWaitingText)
}

func TestBoardOverview_NoSensorsSaysWaitingForFirstReading(t *testing.T) {
	body := ownedOverviewBody(t)

	assert.Contains(t, body, overviewWaitingText)
	assert.Contains(t, body, "This board has no sensors yet.")
}

func TestBoardOverview_WaitingNoticeOnlyForTheOwner(t *testing.T) {
	sensor := overviewSensor(1, "air-temp", leaflabapipb.SensorState_SENSOR_STATE_ACTIVE)
	body := overviewBody(t, false, sensor)

	assert.NotContains(t, body, overviewWaitingText)
}

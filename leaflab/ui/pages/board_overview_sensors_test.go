package pages

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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

	assert.Contains(t, overviewBody(t, false, sensor), "Last reading "+formatReadingTime(at))
}

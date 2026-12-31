package pages

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func statusBadgeSensor(state leaflabapipb.SensorState, reporting leaflabapipb.ReportingState) *leaflabapipb.SensorDetail {
	return &leaflabapipb.SensorDetail{SensorId: 1, SensorName: "air-temp", State: state, ReportingState: reporting}
}

// reportedSensorsCard is the Edit tab's card alone, without the table below it
// which badges sensor state on its own.
func reportedSensorsCard(t *testing.T, sensor *leaflabapipb.SensorDetail) string {
	t.Helper()
	body := renderPage(t, BoardDetail(layoutData(), view(TabEdit,
		boardDetailResp(7, "leaflab-aaaaaaaaaaaa", "", false, nil, []*leaflabapipb.SensorDetail{sensor}))))
	_, card, found := strings.Cut(body, "Reported sensors</h2>")
	require.True(t, found)
	card, _, found = strings.Cut(card, "</ul>")
	require.True(t, found)
	require.Contains(t, card, "air-temp")
	return card
}

// overviewSensorRow is the sensor's Overview row alone, without the board's own
// badge in the page header.
func overviewSensorRow(t *testing.T, sensor *leaflabapipb.SensorDetail) string {
	t.Helper()
	_, row, found := strings.Cut(overviewBody(t, true, sensor), overviewRow("air-temp"))
	require.True(t, found)
	row, _, found = strings.Cut(row, "</li>")
	require.True(t, found)
	return row
}

// Both sensor listings badge a sensor's state the same way.
func TestSensorStatusBadges_CardAndOverview(t *testing.T) {
	const (
		active   = leaflabapipb.SensorState_SENSOR_STATE_ACTIVE
		inactive = leaflabapipb.SensorState_SENSOR_STATE_INACTIVE
		retired  = leaflabapipb.SensorState_SENSOR_STATE_RETIRED
		unknown  = leaflabapipb.SensorState_SENSOR_STATE_UNSPECIFIED

		reporting = leaflabapipb.ReportingState_REPORTING_STATE_REPORTING
		stale     = leaflabapipb.ReportingState_REPORTING_STATE_STALE
		never     = leaflabapipb.ReportingState_REPORTING_STATE_UNSPECIFIED
	)
	badges := []string{"Reporting", "Stale", "Never reported", "Inactive", "Retired"}

	for _, tc := range []struct {
		name      string
		state     leaflabapipb.SensorState
		reporting leaflabapipb.ReportingState
		want      []string
	}{
		{"active reporting", active, reporting, []string{"Reporting"}},
		{"active stale", active, stale, []string{"Stale"}},
		{"active never reported", active, never, []string{"Never reported"}},
		{"unspecified state", unknown, reporting, []string{"Reporting"}},
		{"retired just now", retired, reporting, []string{"Retired"}},
		{"inactive just now", inactive, reporting, []string{"Inactive"}},
		{"retired stale", retired, stale, []string{"Stale", "Retired"}},
		{"inactive stale", inactive, stale, []string{"Stale", "Inactive"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sensor := statusBadgeSensor(tc.state, tc.reporting)
			for listing, body := range map[string]string{
				"card":     reportedSensorsCard(t, sensor),
				"overview": overviewSensorRow(t, sensor),
			} {
				for _, badge := range badges {
					count := 0
					for _, want := range tc.want {
						if want == badge {
							count = 1
						}
					}
					assert.Equal(t, count, strings.Count(body, ">"+badge+"<"), "%s: %q badge", listing, badge)
				}
			}
		})
	}
}

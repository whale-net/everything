package pages

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestSensorChangeStatusBadge_EveryStatus(t *testing.T) {
	for status, want := range map[leaflabapipb.SensorChangeStatus][2]string{
		leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING:                {"Waiting for the board", "badge-warning"},
		leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED:               {"Rejected", "badge-error"},
		leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_ACCEPTED_NOT_REPORTED:  {"Accepted, sensor not reported", "badge-warning"},
		leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_CONFIGURED_NO_READINGS: {"Configured, no readings yet", "badge-info"},
		leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_LIVE:                   {"Live", "badge-success"},
	} {
		var b strings.Builder
		require.NoError(t, SensorChangeStatusBadge(status).Render(context.Background(), &b))
		assert.Contains(t, b.String(), want[0], status.String())
		assert.Contains(t, b.String(), want[1], status.String())
	}
}

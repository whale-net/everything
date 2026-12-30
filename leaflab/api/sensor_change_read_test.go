package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/sensorchange"
)

func TestSensorChangeProto_BoardOfflineAndRejectionReason(t *testing.T) {
	now := time.Now()
	recent, stale := now.Add(-reportingThreshold), now.Add(-reportingThreshold-time.Second)

	assert.True(t, sensorChangeProto(sensorchange.Record{}, now).BoardOffline, "never heard from")
	assert.True(t, sensorChangeProto(sensorchange.Record{BoardLastHeardAt: &stale}, now).BoardOffline)
	assert.False(t, sensorChangeProto(sensorchange.Record{BoardLastHeardAt: &recent}, now).BoardOffline)

	no, yes := false, true
	rejected := sensorChangeProto(sensorchange.Record{Accepted: &no, AnswerReason: "too_many_sensors"}, now)
	assert.Equal(t, pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED, rejected.Status)
	assert.Equal(t, "too_many_sensors", rejected.RejectionReason)
	assert.Empty(t, sensorChangeProto(sensorchange.Record{Accepted: &yes, AnswerReason: "x"}, now).RejectionReason)
}

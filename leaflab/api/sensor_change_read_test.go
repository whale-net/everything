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

func TestChangeInWindowDropsPreOwnershipChangesAndHiddenSensors(t *testing.T) {
	windowStart := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	before := windowStart.Add(-time.Hour)
	hiddenID, shownID := int64(5), int64(6)
	v := VisibleBoard{BoardID: 1, HistoryFrom: windowStart}
	hidden := map[int64]bool{hiddenID: true}

	_, ok := changeInWindow(sensorchange.Record{SubmittedAt: before}, v, hidden)
	assert.False(t, ok, "a change submitted before the window is not returned")

	rec := sensorchange.Record{
		SubmittedAt:      windowStart.Add(time.Hour),
		BoardLastHeardAt: &before,
		Submission: sensorchange.Submission{Sensors: []sensorchange.Sensor{
			{SensorID: &hiddenID}, {SensorID: &shownID},
		}},
	}
	got, ok := changeInWindow(rec, v, hidden)
	assert.True(t, ok)
	assert.Nil(t, got.BoardLastHeardAt, "a last-heard time before the window reads as never heard")
	if assert.Len(t, got.Sensors, 1) {
		assert.Equal(t, shownID, *got.Sensors[0].SensorID)
	}
	assert.Len(t, rec.Sensors, 2, "the input record is not modified")
}

func TestChangeInWindowFullHistoryKeepsEverything(t *testing.T) {
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	id := int64(9)
	rec := sensorchange.Record{SubmittedAt: old, BoardLastHeardAt: &old,
		Submission: sensorchange.Submission{Sensors: []sensorchange.Sensor{{SensorID: &id}}}}
	got, ok := changeInWindow(rec, VisibleBoard{BoardID: 1}, nil)
	assert.True(t, ok)
	assert.Equal(t, &old, got.BoardLastHeardAt)
	assert.Len(t, got.Sensors, 1)
}

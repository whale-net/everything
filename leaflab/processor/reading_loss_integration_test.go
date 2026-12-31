//go:build integration

// Real-Postgres coverage for readings that must reach the right sensor
// whatever its name, and however late the board's report is processed.
package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	"github.com/whale-net/everything/libs/go/rmq"
)

// restartPreloaded restarts as main does, with the cache filled from the DB.
func (b *autoSendBoard) restartPreloaded() {
	b.t.Helper()
	b.restart()
	entries, err := b.h.repo.(*Repository).LoadSensorCache(context.Background())
	require.NoError(b.t, err)
	b.h.cache.Load(entries)
}

// The MQTT plugin turns '/' into '.', which is also the routing key separator.
func TestReadingLoss_NamesWithSeparatorsAreStored(t *testing.T) {
	b := newAutoSendBoard(t)
	b.manifest("canopy.top", "bed/left")
	dotted, slashed := b.sensorID(0x23), b.sensorID(0x5c)

	b.reading("canopy.top", 1)
	b.reading("bed.left", 2)
	b.restart()
	b.reading("canopy.top", 3)
	b.reading("bed.left", 4)
	b.restartPreloaded()
	b.reading("bed.left", 5)

	assert.Equal(t, []float64{1, 3}, b.readings(dotted))
	assert.Equal(t, []float64{2, 4, 5}, b.readings(slashed))
}

func TestReadingLoss_ReadingAheadOfItsManifestIsRetried(t *testing.T) {
	b := newAutoSendBoard(t)
	body, err := proto.Marshal(&firmwarepb.SensorReading{Value: 7, UptimeMs: 1000})
	require.NoError(t, err)
	msg := autoSendMessage("sensor.new", body)

	err = b.h.Handle(context.Background(), msg)
	require.Error(t, err, "a reading for a sensor not reported yet must not be acked")
	assert.False(t, rmq.IsPermanentError(err))

	b.manifest("new", "b")
	require.NoError(t, b.h.Handle(context.Background(), msg))
	assert.Equal(t, []float64{7}, b.readings(b.sensorID(0x23)))
}

// Sensor A is renamed a->x and sensor B takes a, neither applied by the board,
// which therefore still publishes A's readings as "a".
func TestReadingLoss_ChainedWaitingRenamesSurviveRestart(t *testing.T) {
	b := newAutoSendBoard(t)
	first, second := b.sensorID(0x23), b.sensorID(0x5c)
	b.apiRenames(0x23, "x")
	b.apiRenames(0x5c, "a")

	b.restart()
	b.reading("a", 1)
	b.reading("b", 2)
	b.restartPreloaded()
	b.reading("a", 3)
	b.reading("b", 4)

	assert.Equal(t, []float64{1, 3}, b.readings(first))
	assert.Equal(t, []float64{2, 4}, b.readings(second))
}

// A reading held back by an outage keeps the time it arrived.
func TestReadingLoss_DelayedReadingKeepsItsArrivalTime(t *testing.T) {
	b := newAutoSendBoard(t)
	body, err := proto.Marshal(&firmwarepb.SensorReading{Value: 7, UptimeMs: 1000})
	require.NoError(t, err)
	msg := autoSendMessage("sensor.a", body)
	msg.ReceivedAt = time.Now().Add(-time.Hour)

	require.NoError(t, b.h.Handle(context.Background(), msg))

	var recordedAt time.Time
	require.NoError(t, b.pool.QueryRow(context.Background(),
		`SELECT recorded_at FROM sensor_reading WHERE sensor_id = $1`, b.sensorID(0x23)).Scan(&recordedAt))
	assert.WithinDuration(t, msg.ReceivedAt, recordedAt, time.Second)
}

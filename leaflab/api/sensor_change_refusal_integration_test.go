//go:build integration

// Real-Postgres coverage for refusing a sensor change: what holds is read from
// stored readings and the board's last-heard time, and a refusal saves nothing.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func (b *ownerPushBoard) refusalExec(sql string, args ...any) {
	b.t.Helper()
	_, err := b.pool.Exec(context.Background(), sql, args...)
	require.NoError(b.t, err)
}

func (b *ownerPushBoard) assertNothingSaved() {
	b.t.Helper()
	assert.Zero(b.t, b.count("sensor_desired_change"))
	assert.Zero(b.t, b.count("device_config"))
	assert.Empty(b.t, b.retired())
}

// The board went quiet a week ago: a sensor still reading then holds its name,
// one already silent for an hour by then does not.
func TestSensorChangeRefusal_OfflineBoardJudgedAsOfLastHeard(t *testing.T) {
	b := newOwnerPushBoard(t)
	live := b.sensor("live", 0x23)
	wanted := b.sensor("wanted", 0x5c)
	b.refusalExec(`UPDATE board SET last_seen_at = NOW() - INTERVAL '7 days' WHERE board_id = $1`, b.boardID)
	readingAged := func(age string) {
		b.refusalExec(`INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at)
			VALUES ($1, 1, TRUE, 1, NOW() - $2::text::interval)`, wanted, age)
	}
	readingAged("7 days 1 minute")
	rename := &pb.RenameSensorRequest{SensorId: live, Name: "wanted", RetireSensorIds: []int64{wanted}}

	_, err := b.srv.RenameSensor(b.ctx, rename)
	assert.Equal(t, string(RefusalNameHeld), refusalReasonOf(err), "err: %v", err)
	b.assertNothingSaved()

	// Replaced, not updated: an UPDATE cannot move a row into another hypertable chunk.
	b.refusalExec(`DELETE FROM sensor_reading WHERE sensor_id = $1`, wanted)
	readingAged("7 days 1 hour")
	_, err = b.srv.RenameSensor(b.ctx, rename)
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{wanted: true}, b.retired())
}

func TestSensorChangeRefusal_SavesAndSendsNothing(t *testing.T) {
	b := newOwnerPushBoard(t)
	live := b.sensor("live", 0x23)
	b.reading(live)

	_, err := b.srv.AddSensorChip(b.ctx, &pb.AddSensorChipRequest{BoardId: b.boardID, ChipType: refusalSHT3x,
		I2CAddress: 0x44, Sensors: []*pb.ChipSensorName{refusalNew("live")}})
	assert.Equal(t, string(RefusalNameHeld), refusalReasonOf(err), "err: %v", err)

	_, err = b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: []*configpb.SensorConfig{{I2CAddress: 0x23, Name: "a+b"}}})
	assert.Equal(t, string(RefusalNameInvalid), refusalReasonOf(err), "err: %v", err)

	_, err = b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: live, Name: "a#b"})
	assert.Equal(t, string(RefusalNameInvalid), refusalReasonOf(err), "err: %v", err)

	b.assertNothingSaved()
}

//go:build integration

// Real-Postgres coverage for consent to retire: a change needing a quiet
// sensor's name or position applies only when the submission names it.
package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

func (b *ownerPushBoard) reading(sensorID int64) {
	b.t.Helper()
	_, err := b.pool.Exec(context.Background(),
		`INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at) VALUES ($1, 1, TRUE, 1, NOW())`, sensorID)
	require.NoError(b.t, err)
}

func (b *ownerPushBoard) retired() map[int64]bool {
	b.t.Helper()
	ids, err := desiredstate.RetiredSensorIDs(context.Background(), b.pool, b.boardID)
	require.NoError(b.t, err)
	return ids
}

func (b *ownerPushBoard) count(table string) (n int) {
	b.t.Helper()
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM `+table).Scan(&n))
	return n
}

func refusedSensors(t *testing.T, err error) []int64 {
	t.Helper()
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "err: %v", err)
	var ids []int64
	for _, d := range status.Convert(err).Details() {
		if consent, ok := d.(*pb.RetireConsentRequired); ok {
			for _, s := range consent.Sensors {
				ids = append(ids, s.SensorId)
			}
		}
	}
	return ids
}

func TestRetireConsent_Rename(t *testing.T) {
	b := newOwnerPushBoard(t)
	live := b.sensor("live", 0x23)
	quiet := b.sensor("wanted", 0x5c)
	b.reading(live)

	_, err := b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: live, Name: "wanted"})
	assert.Equal(t, []int64{quiet}, refusedSensors(t, err))
	assert.Contains(t, status.Convert(err).Message(), "wanted")
	assert.Empty(t, b.retired())
	assert.Zero(t, b.count("sensor_desired_change"))

	_, err = b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: live, Name: "wanted", RetireSensorIds: []int64{quiet}})
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{quiet: true}, b.retired())
	assert.Equal(t, map[string]uint32{"wanted": 0x23}, b.push())
}

func TestRetireConsent_DeliveringSensorIsNeverRetired(t *testing.T) {
	b := newOwnerPushBoard(t)
	a := b.sensor("a", 0x23)
	other := b.sensor("b", 0x5c)
	b.reading(a)
	b.reading(other)

	_, err := b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: a, Name: "b", RetireSensorIds: []int64{other}})
	assert.Empty(t, refusedSensors(t, err))
	_, err = b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: []*configpb.SensorConfig{{I2CAddress: 0x23, Name: "b"}}, RetireSensorIds: []int64{other}})
	assert.Empty(t, refusedSensors(t, err))
	assert.Empty(t, b.retired())
}

func TestRetireConsent_PushTakingAQuietName(t *testing.T) {
	b := newOwnerPushBoard(t)
	live := b.sensor("live", 0x23)
	quiet := b.sensor("wanted", 0x5c)
	b.reading(live)
	rename := &configpb.SensorConfig{I2CAddress: 0x23, Name: "wanted"}

	_, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{
		DeviceId: ownerPushDevice, Sensors: []*configpb.SensorConfig{rename}})
	assert.Equal(t, []int64{quiet}, refusedSensors(t, err))
	assert.Zero(t, b.count("device_config"))
	assert.Zero(t, b.count("sensor_desired_change"))

	_, err = b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: []*configpb.SensorConfig{rename}, RetireSensorIds: []int64{quiet}})
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{quiet: true}, b.retired())
	assert.Equal(t, map[string]uint32{"wanted": 0x23}, b.push())
}

func TestRetireConsent_PushMovingOntoAQuietPosition(t *testing.T) {
	b := newOwnerPushBoard(t)
	live := b.sensor("live", 0x23)
	quiet := b.sensor("dead", 0x5c)
	b.reading(live)
	move := &configpb.SensorConfig{I2CAddress: 0x5c, Name: "live"}

	_, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{
		DeviceId: ownerPushDevice, Sensors: []*configpb.SensorConfig{move}})
	assert.Equal(t, []int64{quiet}, refusedSensors(t, err))

	_, err = b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: []*configpb.SensorConfig{move}, RetireSensorIds: []int64{quiet}})
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{quiet: true}, b.retired())
	assert.Equal(t, map[string]uint32{"live": 0x5c}, b.push())
}

func TestRetireConsent_PartialConsentSavesNothing(t *testing.T) {
	b := newOwnerPushBoard(t)
	first := b.sensor("first", 0x23)
	second := b.sensor("second", 0x44)
	quietA := b.sensor("wanted", 0x5c)
	quietB := b.sensor("other", 0x60)
	bystander := b.sensor("bystander", 0x61)
	b.reading(first)
	b.reading(second)
	renames := []*configpb.SensorConfig{{I2CAddress: 0x23, Name: "wanted"}, {I2CAddress: 0x44, Name: "other"}}

	_, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: renames, RetireSensorIds: []int64{quietA}})
	assert.ElementsMatch(t, []int64{quietA, quietB}, refusedSensors(t, err))
	assert.Empty(t, b.retired())
	assert.Zero(t, b.count("device_config"))
	assert.Zero(t, b.count("sensor_desired_change"))

	// An id the change does not need is ignored, not retired.
	_, err = b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: renames, RetireSensorIds: []int64{quietA, quietB, bystander}})
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{quietA: true, quietB: true}, b.retired())
}

func TestRetireConsent_PushOverCapacity(t *testing.T) {
	b := newOwnerPushBoard(t)
	for i := 0; i < configcompose.MaxBoardSensors-1; i++ {
		b.reading(b.sensor(fmt.Sprintf("live-%d", i), 0x10+i))
	}
	quiet := b.sensor("dead", 0x60)
	added := &configpb.SensorConfig{I2CAddress: 0x70, Name: "added"}

	_, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{
		DeviceId: ownerPushDevice, Sensors: []*configpb.SensorConfig{added}})
	assert.Equal(t, []int64{quiet}, refusedSensors(t, err))
	assert.Zero(t, b.count("device_config"))

	_, err = b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
		Sensors: []*configpb.SensorConfig{added}, RetireSensorIds: []int64{quiet}})
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{quiet: true}, b.retired())
}

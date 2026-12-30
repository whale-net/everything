//go:build integration

// Real-Postgres coverage for identified_sensors pushes and the wiring history
// read.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func (b *submitBoard) pushIdentified(sensors ...*pb.IdentifiedSensor) error {
	_, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{
		DeviceId: ownerPushDevice, IdentifiedSensors: sensors})
	return err
}

func TestPushIdentifiedSensors_RenameAndRewireOneSensor(t *testing.T) {
	b := newSubmitBoard(t)
	id := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.acceptedConfig()

	require.NoError(t, b.pushIdentified(&pb.IdentifiedSensor{SensorId: id,
		Config: &configpb.SensorConfig{Name: "canopy", I2CAddress: 0x45}}))

	sent := b.lastSent()
	require.Len(t, sent, 2)
	assertWired(t, sent["canopy"], 0x45)
	assertWired(t, sent["light"], 0x23)
	var fields []string
	require.NoError(t, b.pool.QueryRow(context.Background(), `
		SELECT array_agg(field ORDER BY field) FROM sensor_desired_change
		WHERE sensor_id = $1 AND valid_to IS NULL`, id).Scan(&fields))
	assert.Equal(t, []string{"name", "wiring"}, fields)

	// The waiting values are carried by a later push that names nothing.
	b.push()
	assertWired(t, b.lastSent()["canopy"], 0x45)
}

func TestPushIdentifiedSensors_Refusals(t *testing.T) {
	b := newSubmitBoard(t)
	id := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.acceptedConfig()
	named := func(sensorID int64, cfg *configpb.SensorConfig) *pb.IdentifiedSensor {
		return &pb.IdentifiedSensor{SensorId: sensorID, Config: cfg}
	}
	rename := &configpb.SensorConfig{Name: "canopy"}
	sent := len(b.pub.sent)

	for name, c := range map[string]struct {
		entries []*pb.IdentifiedSensor
		reason  RefusalReason
	}{
		"unknown sensor": {[]*pb.IdentifiedSensor{named(id+1000, rename)}, RefusalSensorLeftOut},
		"twice":          {[]*pb.IdentifiedSensor{named(id, rename), named(id, rename)}, RefusalInvalidArgument},
		"no config":      {[]*pb.IdentifiedSensor{named(id, nil)}, RefusalInvalidArgument},
		"held name":      {[]*pb.IdentifiedSensor{named(id, &configpb.SensorConfig{Name: "light"})}, RefusalNameHeld},
		"held hardware":  {[]*pb.IdentifiedSensor{named(id, &configpb.SensorConfig{I2CAddress: 0x23})}, RefusalHardwareHeld},
	} {
		err := b.pushIdentified(c.entries...)
		assert.Equal(t, string(c.reason), refusalReasonOf(err), "%s: %v", name, err)
	}
	assert.Len(t, b.pub.sent, sent, "a refused push sends nothing")
}

func TestGetSensorWiringHistory(t *testing.T) {
	b := newSubmitBoard(t)
	id := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.refusalExec(`INSERT INTO sensor_hw_history (sensor_id, mux_path, valid_from, valid_to)
		VALUES ($1, '[]', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z')`, id)
	b.refusalExec(`INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path, valid_from)
		VALUES ($1, 68, '[{"muxAddress":112,"muxChannel":3}]', '2026-01-02T00:00:00Z')`, id)

	res, err := b.srv.GetSensorWiringHistory(b.ctx, &pb.GetSensorWiringHistoryRequest{SensorId: id})
	require.NoError(t, err)
	require.Len(t, res.Periods, 2)
	current, old := res.Periods[0], res.Periods[1]
	assert.Equal(t, uint32(0x44), current.GetI2CAddress())
	require.Len(t, current.MuxPath, 1)
	assert.Equal(t, uint32(3), current.MuxPath[0].GetMuxChannel())
	assert.Nil(t, current.ValidTo)
	assert.Nil(t, old.I2CAddress)
	assert.Equal(t, current.ValidFrom.AsTime(), old.ValidTo.AsTime())

	_, err = b.srv.GetSensorWiringHistory(b.ctx, &pb.GetSensorWiringHistoryRequest{SensorId: id + 1000})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

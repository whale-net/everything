//go:build integration

// Real-Postgres coverage for where a submitted sensor change stands as the
// board answers, reports and is read.
package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/sensorchange"
)

type changeStatusEvents struct{ kinds []sensorchange.BoardEventKind }

func (e *changeStatusEvents) Publish(_ context.Context, _, _ string, body interface{}) error {
	e.kinds = append(e.kinds, body.(sensorchange.BoardEvent).Kind)
	return nil
}

// submitAdd records an added sensor "air" at 0x29 the way leaflab-api does and
// returns the change and the config version carrying it.
func (b *autoSendBoard) submitAdd() (changeID int64, version uint64) {
	b.t.Helper()
	ctx := context.Background()
	var userID int64
	require.NoError(b.t, b.pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub) VALUES (gen_random_uuid()::text)
		RETURNING leaflab_user_id`).Scan(&userID))
	tx, err := b.pool.Begin(ctx)
	require.NoError(b.t, err)
	require.NoError(b.t, tx.QueryRow(ctx, `
		INSERT INTO sensor_change (board_id, kind, chip_type, i2c_address, sensors, submitted_by_user_id)
		VALUES ($1, 'add', 'BH1750', 41, '[{"sensor_type":"illuminance","name":"air"}]', $2)
		RETURNING sensor_change_id`, b.boardID, userID).Scan(&changeID))
	require.NoError(b.t, desiredstate.RecordSubmittedChanges(ctx, tx, b.boardID, changeID,
		[]configcompose.DesiredChange{{Field: configcompose.FieldAdd, Value: &configpb.SensorConfig{
			Name: "air", SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, I2CAddress: 41}}}))
	raw, err := protojson.Marshal(&configpb.DeviceConfig{DeviceId: autoSendDevice})
	require.NoError(b.t, err)
	v, err := desiredstate.InsertConfig(ctx, tx, b.boardID, raw, 0)
	require.NoError(b.t, err)
	require.NoError(b.t, desiredstate.MarkOpenSent(ctx, tx, b.boardID, v))
	require.NoError(b.t, tx.Commit(ctx))
	return changeID, uint64(v)
}

func (b *autoSendBoard) changeStatus(changeID int64) sensorchange.Status {
	b.t.Helper()
	var r sensorchange.Record
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT accepted, reported_at, first_reading_at FROM sensor_change WHERE sensor_change_id = $1`,
		changeID).Scan(&r.Accepted, &r.ReportedAt, &r.FirstReadingAt))
	return r.Status()
}

func (b *autoSendBoard) reportWithAir() {
	b.t.Helper()
	sensor := func(name string, address uint32) *firmwarepb.SensorDescriptor {
		return &firmwarepb.SensorDescriptor{Name: name, Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE,
			Unit: "lx", I2CAddress: address, ChipModel: "BH1750"}
	}
	b.handle("manifest", &firmwarepb.DeviceManifest{DeviceId: autoSendDevice,
		Sensors: []*firmwarepb.SensorDescriptor{sensor("a", 0x23), sensor("b", 0x5c), sensor("air", 41)}})
}

func (b *autoSendBoard) read(name string) {
	b.t.Helper()
	b.handle("sensor."+name, &firmwarepb.SensorReading{Value: 1})
}

func TestChangeStatus_WaitingThroughLive(t *testing.T) {
	b := newAutoSendBoard(t)
	events := &changeStatusEvents{}
	b.h.events = events
	id, version := b.submitAdd()
	assert.Equal(t, sensorchange.StatusWaiting, b.changeStatus(id))

	b.ack(version, false, desiredstate.StaleVersion)
	assert.Equal(t, sensorchange.StatusWaiting, b.changeStatus(id))

	// The re-issued config is the one accepted.
	b.ack(b.lastSent().GetVersion(), true, "")
	assert.Equal(t, sensorchange.StatusAcceptedNotReported, b.changeStatus(id))

	events.kinds = nil
	b.reportWithAir()
	assert.Equal(t, sensorchange.StatusConfiguredNoReadings, b.changeStatus(id))
	assert.Equal(t, []sensorchange.BoardEventKind{sensorchange.EventSensorReport, sensorchange.EventChangeStatus}, events.kinds)

	b.read("a")
	assert.Equal(t, sensorchange.StatusConfiguredNoReadings, b.changeStatus(id), "another sensor's reading")

	events.kinds = nil
	b.read("air")
	assert.Equal(t, sensorchange.StatusLive, b.changeStatus(id))
	assert.Equal(t, []sensorchange.BoardEventKind{sensorchange.EventFirstReading, sensorchange.EventChangeStatus}, events.kinds)

	events.kinds = nil
	b.read("air")
	b.reportWithAir()
	assert.Empty(t, events.kinds)
}

func TestChangeStatus_Rejected(t *testing.T) {
	b := newAutoSendBoard(t)
	id, version := b.submitAdd()
	b.ack(version, false, "too_many_sensors")
	b.reportWithAir()
	b.read("air")

	assert.Equal(t, sensorchange.StatusRejected, b.changeStatus(id))
	var reason string
	require.NoError(t, b.pool.QueryRow(context.Background(),
		`SELECT answer_reason FROM sensor_change WHERE sensor_change_id = $1`, id).Scan(&reason))
	assert.Equal(t, "too_many_sensors", reason)
}

// reportSHT3x reports "a", "b" and the two sensors of one SHT3x, each where
// given; a mux of 0 is the root bus.
func (b *autoSendBoard) reportSHT3x(airAddress, airMux, dampAddress, dampMux uint32) {
	b.t.Helper()
	sensor := func(name string, kind firmwarepb.SensorType, chip string, address, mux uint32) *firmwarepb.SensorDescriptor {
		d := &firmwarepb.SensorDescriptor{Name: name, Type: kind, Unit: "u", I2CAddress: address, ChipModel: chip}
		if mux > 0 {
			d.MuxAddress, d.MuxChannel = mux, 2
		}
		return d
	}
	b.handle("manifest", &firmwarepb.DeviceManifest{DeviceId: autoSendDevice, Sensors: []*firmwarepb.SensorDescriptor{
		sensor("a", firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, "BH1750", 0x23, 0),
		sensor("b", firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, "BH1750", 0x5c, 0),
		sensor("air", firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, "SHT3x", airAddress, airMux),
		sensor("damp", firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY, "SHT3x", dampAddress, dampMux),
	}})
}

// submitRewire records a move of the SHT3x to 0x45, behind channel 2 of mux
// when mux is not 0, the way leaflab-api does.
func (b *autoSendBoard) submitRewire(mux uint32) (changeID int64) {
	b.t.Helper()
	ctx := context.Background()
	var userID, air, damp int64
	require.NoError(b.t, b.pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub) VALUES (gen_random_uuid()::text)
		RETURNING leaflab_user_id`).Scan(&userID))
	for name, id := range map[string]*int64{"air": &air, "damp": &damp} {
		require.NoError(b.t, b.pool.QueryRow(ctx,
			`SELECT sensor_id FROM sensor WHERE board_id = $1 AND name = $2`, b.boardID, name).Scan(id))
	}
	muxPath := "[]"
	var hops []*configpb.MuxHop
	if mux > 0 {
		muxPath = fmt.Sprintf(`[{"muxAddress":%d,"muxChannel":2}]`, mux)
		hops = []*configpb.MuxHop{{MuxAddress: mux, MuxChannel: 2}}
	}
	sensors := fmt.Sprintf(`[{"sensor_id":%d,"sensor_type":"temperature","name":"air"},
		{"sensor_id":%d,"sensor_type":"humidity","name":"damp"}]`, air, damp)

	tx, err := b.pool.Begin(ctx)
	require.NoError(b.t, err)
	require.NoError(b.t, tx.QueryRow(ctx, `
		INSERT INTO sensor_change (board_id, kind, chip_type, i2c_address, mux_path, sensors, submitted_by_user_id)
		VALUES ($1, 'rewire', 'SHT3x', 69, $2::jsonb, $3::jsonb, $4)
		RETURNING sensor_change_id`, b.boardID, muxPath, sensors, userID).Scan(&changeID))
	require.NoError(b.t, desiredstate.RecordSubmittedChanges(ctx, tx, b.boardID, changeID,
		[]configcompose.DesiredChange{
			{SensorID: &air, Field: configcompose.FieldWiring, Value: &configpb.SensorConfig{I2CAddress: 0x45, MuxPath: hops}},
			{SensorID: &damp, Field: configcompose.FieldWiring, Value: &configpb.SensorConfig{I2CAddress: 0x45, MuxPath: hops}},
		}))
	require.NoError(b.t, tx.Commit(ctx))
	return changeID
}

func TestChangeStatus_RewireNeedsEverySensorReportedAndRead(t *testing.T) {
	b := newAutoSendBoard(t)
	b.reportSHT3x(0x44, 0, 0x44, 0)
	id := b.submitRewire(0x70)

	for name, report := range map[string][4]uint32{
		"old wiring":            {0x44, 0, 0x44, 0},
		"address without mux":   {0x45, 0, 0x45, 0},
		"only one sensor moved": {0x45, 0x70, 0x44, 0},
	} {
		b.reportSHT3x(report[0], report[1], report[2], report[3])
		assert.Equal(t, sensorchange.StatusWaiting, b.changeStatus(id), name)
	}

	b.read("air")
	b.reportSHT3x(0x45, 0x70, 0x45, 0x70)
	assert.Equal(t, sensorchange.StatusConfiguredNoReadings, b.changeStatus(id), "read only before the report")

	b.read("air")
	assert.Equal(t, sensorchange.StatusConfiguredNoReadings, b.changeStatus(id), "one of two sensors read")

	b.read("damp")
	assert.Equal(t, sensorchange.StatusLive, b.changeStatus(id))
}

func TestChangeStatus_ReplacedChangeIsNotAdvanced(t *testing.T) {
	b := newAutoSendBoard(t)
	b.reportSHT3x(0x44, 0, 0x44, 0)
	first := b.submitRewire(0)
	second := b.submitRewire(0x70)

	// The board applies the replaced wiring.
	b.reportSHT3x(0x45, 0, 0x45, 0)
	b.read("air")
	b.read("damp")
	assert.Equal(t, sensorchange.StatusWaiting, b.changeStatus(first))
	assert.Equal(t, sensorchange.StatusWaiting, b.changeStatus(second))

	b.reportSHT3x(0x45, 0x70, 0x45, 0x70)
	b.read("air")
	b.read("damp")
	assert.Equal(t, sensorchange.StatusLive, b.changeStatus(second))
	assert.Equal(t, sensorchange.StatusWaiting, b.changeStatus(first))
}

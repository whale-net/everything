//go:build integration

// Real-Postgres coverage for sending unanswered owner changes again, on
// reconnect and periodically.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// submit stores a change and its config the way leaflab-api does, without
// delivering it: the board is offline.
func (b *autoSendBoard) submit(changes ...configcompose.DesiredChange) *configpb.DeviceConfig {
	b.t.Helper()
	ctx := context.Background()
	tx, err := b.pool.Begin(ctx)
	require.NoError(b.t, err)
	require.NoError(b.t, desiredstate.RecordChanges(ctx, tx, b.boardID, changes))
	require.NoError(b.t, tx.Commit(ctx))

	input, err := b.h.composeInput(ctx, autoSendDevice, b.boardID)
	require.NoError(b.t, err)
	cfg := &configpb.DeviceConfig{DeviceId: autoSendDevice, Sensors: configcompose.Compose(input)}
	raw, err := protojson.Marshal(cfg)
	require.NoError(b.t, err)

	tx, err = b.pool.Begin(ctx)
	require.NoError(b.t, err)
	version, err := desiredstate.InsertConfig(ctx, tx, b.boardID, raw, 0)
	require.NoError(b.t, err)
	require.NoError(b.t, desiredstate.MarkOpenSent(ctx, tx, b.boardID, version))
	require.NoError(b.t, tx.Commit(ctx))
	cfg.Version = uint64(version)
	return cfg
}

func (b *autoSendBoard) moveLight(address uint32) configcompose.DesiredChange {
	id := b.sensorID(0x23)
	return configcompose.DesiredChange{SensorID: &id, Field: configcompose.FieldWiring,
		Value: &configpb.SensorConfig{I2CAddress: address, SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE}}
}

func sentAddresses(cfg *configpb.DeviceConfig) map[string]uint32 {
	out := map[string]uint32{}
	for _, s := range cfg.GetSensors() {
		out[s.GetName()] = s.GetI2CAddress()
	}
	return out
}

// appliedConfig is the config the board holds before the change under test.
func (b *autoSendBoard) appliedConfig() *configpb.DeviceConfig {
	b.t.Helper()
	b.ownerRenames(0x23, "canopy")
	b.connect(nil)
	applied := b.lastSent()
	b.apply(applied, "canopy", "b")
	return applied
}

func TestPendingResend_OfflineSubmissionIsSentOnReconnect(t *testing.T) {
	b := newAutoSendBoard(t)
	applied := b.appliedConfig()
	added := configcompose.DesiredChange{Field: configcompose.FieldAdd, Value: &configpb.SensorConfig{
		Name: "air", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE,
		ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44}}
	queued := b.submit(added)
	sends := len(b.pub.sent)

	b.connect(applied)

	require.Len(t, b.pub.sent, sends+1)
	assert.Equal(t, queued.GetVersion(), b.lastSent().GetVersion())
	assert.Equal(t, map[string]uint32{"canopy": 0x23, "b": 0x5c, "air": 0x44}, sentAddresses(b.lastSent()))
}

func TestPendingResend_ReplacedWiringIsNeverSentAgain(t *testing.T) {
	ctx := context.Background()
	b := newAutoSendBoard(t)
	applied := b.appliedConfig()
	b.submit(b.moveLight(0x40))
	b.submit(b.moveLight(0x41))
	sends := len(b.pub.sent)

	b.connect(applied)
	b.h.ResendPendingChanges(ctx)
	b.connect(nil)

	require.Len(t, b.pub.sent, sends+3)
	for _, cfg := range b.pub.sent[sends:] {
		assert.Equal(t, map[string]uint32{"canopy": 0x41, "b": 0x5c}, sentAddresses(cfg))
	}
}

func TestPendingResend_RepeatsUntilTheBoardAnswers(t *testing.T) {
	for name, accepted := range map[string]bool{"accepted": true, "rejected": false} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			b := newAutoSendBoard(t)
			b.appliedConfig()
			queued := b.submit(b.moveLight(0x40))
			versions, sends := b.versions(), len(b.pub.sent)

			b.h.ResendPendingChanges(ctx)
			b.h.ResendPendingChanges(ctx)
			require.Len(t, b.pub.sent, sends+2)
			assert.Equal(t, queued.GetVersion(), b.lastSent().GetVersion())
			assert.Equal(t, versions, b.versions(), "resending creates no version")

			// A stale_version answer is not an answer to the change.
			b.ack(queued.GetVersion(), false, desiredstate.StaleVersion)
			sends = len(b.pub.sent)
			b.h.ResendPendingChanges(ctx)
			require.Greater(t, len(b.pub.sent), sends)

			b.ack(b.lastSent().GetVersion(), accepted, "")
			sends = len(b.pub.sent)
			b.h.ResendPendingChanges(ctx)
			assert.Len(t, b.pub.sent, sends)
		})
	}
}

func TestPendingResend_SkipsAnOfflineBoard(t *testing.T) {
	ctx := context.Background()
	b := newAutoSendBoard(t)
	b.appliedConfig()
	b.submit(b.moveLight(0x40))
	_, err := b.pool.Exec(ctx,
		`UPDATE board SET last_seen_at = NOW() - INTERVAL '11 minutes' WHERE board_id = $1`, b.boardID)
	require.NoError(t, err)
	sends := len(b.pub.sent)

	b.h.ResendPendingChanges(ctx)
	assert.Len(t, b.pub.sent, sends)

	// A recent reading shows the board is online.
	_, err = b.pool.Exec(ctx, `INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at)
		VALUES ($1, 1, TRUE, 1, NOW())`, b.sensorID(0x5c))
	require.NoError(t, err)
	b.h.ResendPendingChanges(ctx)
	assert.Len(t, b.pub.sent, sends+1)
}

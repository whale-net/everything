//go:build integration

// Real-Postgres coverage for automatic config sends: a board connects,
// reports and acks through MessageHandler while owner changes are waiting.
package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/libs/go/rmq"
)

type autoSendCapture struct{ sent []*configpb.DeviceConfig }

func (c *autoSendCapture) Publish(_ context.Context, _, _ string, body interface{}) error {
	cfg := &configpb.DeviceConfig{}
	if err := proto.Unmarshal(body.([]byte), cfg); err != nil {
		return err
	}
	c.sent = append(c.sent, cfg)
	return nil
}

type autoSendBoard struct {
	t       *testing.T
	h       *MessageHandler
	pool    *pgxpool.Pool
	pub     *autoSendCapture
	boardID int64
}

const autoSendDevice = "autosend-board"

// newAutoSendBoard registers a board reporting light sensors "a" and "b".
func newAutoSendBoard(t *testing.T) *autoSendBoard {
	t.Helper()
	repo, pool := newProcessorIntegrationTestDB(t)
	pub := &autoSendCapture{}
	b := &autoSendBoard{t: t, pool: pool, pub: pub,
		h: NewMessageHandler(slog.Default(), repo, NewSensorCache(), pub)}
	b.manifest("a", "b")
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT board_id FROM board WHERE device_id = $1`, autoSendDevice).Scan(&b.boardID))
	return b
}

func (b *autoSendBoard) handle(suffix string, msg proto.Message) {
	b.t.Helper()
	body, err := proto.Marshal(msg)
	require.NoError(b.t, err)
	require.NoError(b.t, b.h.Handle(context.Background(), autoSendMessage(suffix, body)))
}

func (b *autoSendBoard) manifest(first, second string) {
	b.t.Helper()
	b.handle("manifest", &firmwarepb.DeviceManifest{DeviceId: autoSendDevice, Sensors: []*firmwarepb.SensorDescriptor{
		{Name: first, Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx", I2CAddress: 0x23, ChipModel: "BH1750"},
		{Name: second, Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx", I2CAddress: 0x5c, ChipModel: "BH1750"},
	}})
}

// connect sends the firmware report of a board holding applied (nil = none).
func (b *autoSendBoard) connect(applied *configpb.DeviceConfig) {
	b.t.Helper()
	b.handle("firmware.report", &firmwarepb.FirmwareReport{ConfigHash: configcompose.ConfigHash(applied)})
}

func (b *autoSendBoard) ack(version uint64, accepted bool, reason string) {
	b.t.Helper()
	b.handle("config.ack", &configpb.DeviceConfigAck{AppliedVersion: version, Accepted: accepted, Reason: reason})
}

// apply answers cfg as firmware does on acceptance: manifest, then ack.
func (b *autoSendBoard) apply(cfg *configpb.DeviceConfig, first, second string) {
	b.t.Helper()
	b.manifest(first, second)
	b.ack(cfg.GetVersion(), true, "")
}

func (b *autoSendBoard) sensorID(address int) int64 {
	b.t.Helper()
	var id int64
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT sensor_id FROM sensor WHERE board_id = $1 AND i2c_address = $2`, b.boardID, address).Scan(&id))
	return id
}

func (b *autoSendBoard) ownerRenames(address int, name string) {
	b.t.Helper()
	ctx := context.Background()
	id := b.sensorID(address)
	tx, err := b.pool.Begin(ctx)
	require.NoError(b.t, err)
	require.NoError(b.t, desiredstate.RecordChanges(ctx, tx, b.boardID, []configcompose.DesiredChange{
		{SensorID: &id, Field: configcompose.FieldName, Value: &configpb.SensorConfig{Name: name}},
	}))
	require.NoError(b.t, tx.Commit(ctx))
}

func (b *autoSendBoard) versions() int {
	b.t.Helper()
	var n int
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM device_config WHERE board_id = $1`, b.boardID).Scan(&n))
	return n
}

func (b *autoSendBoard) lastSent() *configpb.DeviceConfig {
	b.t.Helper()
	require.NotEmpty(b.t, b.pub.sent)
	return b.pub.sent[len(b.pub.sent)-1]
}

func sentNames(cfg *configpb.DeviceConfig) []string {
	var out []string
	for _, s := range cfg.GetSensors() {
		out = append(out, s.GetName())
	}
	return out
}

func TestAutoSend_UnackedChangeIsCarriedWithoutNewVersions(t *testing.T) {
	b := newAutoSendBoard(t)

	b.ownerRenames(0x23, "canopy")
	b.connect(nil)
	first := b.lastSent()
	require.Equal(t, []string{"canopy", "b"}, sentNames(first))
	require.NotZero(t, first.GetVersion())

	// Reconnects before the ack, with a manifest still carrying the old name.
	for range 3 {
		b.manifest("a", "b")
		b.connect(nil)
		assert.Equal(t, []string{"canopy", "b"}, sentNames(b.lastSent()))
		assert.Equal(t, first.GetVersion(), b.lastSent().GetVersion())
	}
	assert.Equal(t, 1, b.versions())

	b.apply(first, "canopy", "b")
	sends := len(b.pub.sent)
	for range 3 {
		b.connect(first)
	}
	assert.Equal(t, 1, b.versions())
	assert.Len(t, b.pub.sent, sends, "a board holding the wanted config is sent nothing")
}

func TestAutoSend_RejectedChangeIsNotCarried(t *testing.T) {
	b := newAutoSendBoard(t)
	b.ownerRenames(0x23, "canopy")
	b.connect(nil)
	accepted := b.lastSent()
	b.apply(accepted, "canopy", "b")

	b.ownerRenames(0x5c, "refused")
	b.connect(accepted)
	rejected := b.lastSent()
	require.Contains(t, sentNames(rejected), "refused")
	b.ack(rejected.GetVersion(), false, "too_many_sensors")

	sends := len(b.pub.sent)
	b.connect(accepted)
	b.connect(nil)
	for _, cfg := range b.pub.sent[sends:] {
		assert.Equal(t, []string{"canopy", "b"}, sentNames(cfg))
	}
	assert.Equal(t, 2, b.versions())
}

func TestAutoSend_StaleVersionDoesNotRejectTheChange(t *testing.T) {
	b := newAutoSendBoard(t)
	b.ownerRenames(0x23, "canopy")
	b.connect(nil)
	b.ack(b.lastSent().GetVersion(), false, desiredstate.StaleVersion)

	open, err := desiredstate.OpenChanges(context.Background(), b.pool, b.boardID)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.False(t, open[0].Accepted)

	sends := len(b.pub.sent)
	b.connect(nil)
	require.Greater(t, len(b.pub.sent), sends)
	assert.Equal(t, []string{"canopy", "b"}, sentNames(b.lastSent()))
}

func TestAutoSend_RetiredSensorIsLeftOut(t *testing.T) {
	ctx := context.Background()
	b := newAutoSendBoard(t)
	b.ownerRenames(0x23, "canopy")
	b.connect(nil)
	accepted := b.lastSent()
	b.apply(accepted, "canopy", "b")

	tx, err := b.pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, desiredstate.Retire(ctx, tx, []int64{b.sensorID(0x5c)}))
	require.NoError(t, tx.Commit(ctx))

	b.connect(nil)
	assert.Equal(t, []string{"canopy"}, sentNames(b.lastSent()))
}

func autoSendMessage(suffix string, body []byte) rmq.Message {
	return rmq.Message{RoutingKey: "leaflab." + autoSendDevice + "." + suffix, Body: body}
}

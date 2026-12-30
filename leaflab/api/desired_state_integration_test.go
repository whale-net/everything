//go:build integration

// Real-Postgres coverage for owner submissions: PushDeviceConfig and
// RenameSensor record desired state that every later config carries.
package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

type ownerPushBoard struct {
	t       *testing.T
	srv     *LeafLabAPIServer
	pool    *pgxpool.Pool
	ctx     context.Context
	boardID int64
}

const ownerPushDevice = "owner-push-board"

func newOwnerPushBoard(t *testing.T) *ownerPushBoard {
	t.Helper()
	repo, pool := newTestRepository(t)
	boardID := seedBoard(t, pool, ownerPushDevice)
	openBoardOwnerHistory(t, pool, boardID, seedLeafLabUser(t, pool, "owner-push-sub"))
	return &ownerPushBoard{t: t, pool: pool, boardID: boardID,
		srv: NewLeafLabAPIServer(repo, boardRegionNopPublisher{}, slog.Default()),
		ctx: boardRegionCallerCtx("owner-push-sub")}
}

func (b *ownerPushBoard) sensor(name string, address int) int64 {
	b.t.Helper()
	var id int64
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit, i2c_address)
		VALUES ($1, (SELECT sensor_type_id FROM sensor_type WHERE name = 'temperature'), $2, 'C', $3)
		RETURNING sensor_id`, b.boardID, name, address).Scan(&id))
	return id
}

// push submits sensors and returns the composed config as name -> address.
func (b *ownerPushBoard) push(sensors ...*configpb.SensorConfig) map[string]uint32 {
	b.t.Helper()
	res, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice, Sensors: sensors})
	require.NoError(b.t, err)
	var raw []byte
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT config_json FROM device_config WHERE board_id = $1 AND version = $2`,
		b.boardID, int64(res.Version)).Scan(&raw))
	var cfg configpb.DeviceConfig
	require.NoError(b.t, protojson.Unmarshal(raw, &cfg))
	out := map[string]uint32{}
	for _, s := range cfg.Sensors {
		_, duplicate := out[s.GetName()]
		require.False(b.t, duplicate, "duplicate name %q", s.GetName())
		out[s.GetName()] = s.GetI2CAddress()
	}
	require.Len(b.t, out, len(cfg.Sensors))
	return out
}

func TestOwnerPush_UnacceptedChangeIsCarriedByLaterPushes(t *testing.T) {
	b := newOwnerPushBoard(t)
	b.sensor("a", 0x23)
	b.sensor("b", 0x5c)

	b.push(&configpb.SensorConfig{I2CAddress: 0x23, Name: "canopy"})

	assert.Equal(t, map[string]uint32{"canopy": 0x23, "b": 0x5c}, b.push())
}

func TestOwnerPush_RenameAfterRewireKeepsBoth(t *testing.T) {
	b := newOwnerPushBoard(t)
	a := b.sensor("a", 0x23)
	other := b.sensor("b", 0x5c)

	b.push(&configpb.SensorConfig{I2CAddress: 0x44, Name: "a"})
	_, err := b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: a, Name: "canopy"})
	require.NoError(t, err)

	assert.Equal(t, map[string]uint32{"canopy": 0x44, "b": 0x5c}, b.push())

	// The board still reporting the old name does not free the waiting one.
	_, err = b.pool.Exec(context.Background(), `UPDATE sensor SET name = 'a' WHERE sensor_id = $1`, a)
	require.NoError(t, err)
	_, err = b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: other, Name: "canopy"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestOwnerPush_StaleRowWithoutReadingsDoesNotBlockName(t *testing.T) {
	b := newOwnerPushBoard(t)
	live := b.sensor("live", 0x23)
	b.sensor("wanted", 0x5c)
	_, err := b.pool.Exec(context.Background(),
		`INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at) VALUES ($1, 1, TRUE, 1, NOW())`, live)
	require.NoError(t, err)

	got := b.push(&configpb.SensorConfig{I2CAddress: 0x23, Name: "wanted"})

	assert.Equal(t, map[string]uint32{"wanted": 0x23}, got)
}

func TestOwnerPush_RetiredSensorIsLeftOut(t *testing.T) {
	ctx := context.Background()
	b := newOwnerPushBoard(t)
	b.sensor("a", 0x23)
	gone := b.sensor("gone", 0x5c)
	tx, err := b.pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, desiredstate.Retire(ctx, tx, []int64{gone}))
	require.NoError(t, tx.Commit(ctx))

	assert.Equal(t, map[string]uint32{"a": 0x23}, b.push())
}

// A board may hold a counted-up version from records LeafLab no longer has.
func TestOwnerPush_FirstVersionIsAboveAnyCountedOne(t *testing.T) {
	b := newOwnerPushBoard(t)
	b.sensor("canopy", 0x40)
	before := uint64(time.Now().Add(-time.Minute).UnixMilli())

	first, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	second, err := b.srv.PushDeviceConfig(b.ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)

	assert.Greater(t, first.Version, before)
	assert.Greater(t, second.Version, first.Version)
}

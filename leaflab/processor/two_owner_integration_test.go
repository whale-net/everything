//go:build integration

// Real-Postgres check that a board's broker messages write only that board's
// rows, and that an unknown device creates only an unowned board record.
package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	"github.com/whale-net/everything/libs/go/rmq"
)

// twoOwnerRowsOf returns each row of a single-column text query as a string.
func twoOwnerRowsOf(t *testing.T, pool *pgxpool.Pool, query string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), query, args...)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

// twoOwnerSnapshot is everything one board owns: its board row (including
// last-seen time), its sensors, its readings and its ownership history.
func twoOwnerSnapshot(t *testing.T, pool *pgxpool.Pool, board int64) map[string][]string {
	t.Helper()
	return map[string][]string{
		"board":   twoOwnerRowsOf(t, pool, `SELECT row_to_json(b)::text FROM board b WHERE board_id = $1`, board),
		"sensor":  twoOwnerRowsOf(t, pool, `SELECT row_to_json(s)::text FROM sensor s WHERE board_id = $1 ORDER BY sensor_id`, board),
		"reading": twoOwnerRowsOf(t, pool, `SELECT row_to_json(r)::text FROM sensor_reading r JOIN sensor s USING (sensor_id) WHERE s.board_id = $1 ORDER BY reading_id`, board),
		"owner":   twoOwnerRowsOf(t, pool, `SELECT row_to_json(o)::text FROM board_owner_history o WHERE board_id = $1`, board),
	}
}

// twoOwnerBoardID returns the board id for a device, or 0 when it has none.
func twoOwnerBoardID(t *testing.T, pool *pgxpool.Pool, device string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `SELECT board_id FROM board WHERE device_id = $1`, device).Scan(&id)
	if err != nil {
		return 0
	}
	return id
}

func TestTwoOwner_BrokerMessagesWriteOnlyTheirBoard_Integration(t *testing.T) {
	repo, pool := newProcessorIntegrationTestDB(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO sensor_chip (name) VALUES ('BH1750') ON CONFLICT (name) DO NOTHING`)
	require.NoError(t, err)
	pub := &autoSendCapture{}
	h := NewMessageHandler(slog.Default(), repo, NewSensorCache(), pub)

	send := func(device, suffix string, msg proto.Message) {
		t.Helper()
		body, err := proto.Marshal(msg)
		require.NoError(t, err)
		require.NoError(t, h.Handle(ctx, rmq.Message{RoutingKey: "leaflab." + device + "." + suffix, Body: body}))
	}
	manifest := func(device, sensor string) {
		t.Helper()
		send(device, "manifest", &firmwarepb.DeviceManifest{DeviceId: device, Sensors: []*firmwarepb.SensorDescriptor{
			{Name: sensor, Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx", I2CAddress: 0x23, ChipModel: "BH1750"},
		}})
	}
	reading := func(device, sensor string, value float32) {
		t.Helper()
		send(device, "sensor."+sensor, &firmwarepb.SensorReading{Value: value, UptimeMs: 1000})
	}

	manifest("two-owner-a", "lux-a")
	manifest("two-owner-b", "lux-b")
	reading("two-owner-b", "lux-b", 7)
	boardA := twoOwnerBoardID(t, pool, "two-owner-a")
	boardB := twoOwnerBoardID(t, pool, "two-owner-b")
	require.NotZero(t, boardA)
	require.NotZero(t, boardB)
	beforeB := twoOwnerSnapshot(t, pool, boardB)
	require.Len(t, beforeB["reading"], 1)

	t.Run("A's readings and renames change only A", func(t *testing.T) {
		beforeA := twoOwnerSnapshot(t, pool, boardA)
		reading("two-owner-a", "lux-a", 3)
		manifest("two-owner-a", "lux-a-renamed")

		afterA := twoOwnerSnapshot(t, pool, boardA)
		assert.NotEqual(t, beforeA["reading"], afterA["reading"], "A's reading is stored for A")
		assert.NotEqual(t, beforeA["sensor"], afterA["sensor"], "A's rename reaches A's sensors")
		assert.Equal(t, beforeB, twoOwnerSnapshot(t, pool, boardB), "B's rows are unchanged")
	})

	t.Run("an unknown device creates only an unowned board record", func(t *testing.T) {
		send("two-owner-ghost", "manifest", &firmwarepb.DeviceManifest{DeviceId: "two-owner-ghost"})
		ghost := twoOwnerBoardID(t, pool, "two-owner-ghost")
		require.NotZero(t, ghost)
		snap := twoOwnerSnapshot(t, pool, ghost)
		assert.Len(t, snap["board"], 1)
		assert.Empty(t, snap["owner"], "no owner is assigned by a broker message")
		assert.Empty(t, snap["sensor"])
		assert.Equal(t, beforeB, twoOwnerSnapshot(t, pool, boardB), "B's rows are unchanged")
	})
}

// TestTwoOwner_BrokerIngestionUnaffectedByShare_Integration: an open friend
// share on a board does not change broker ingestion; readings and manifests
// still write the board's own rows, and the share stays open.
func TestTwoOwner_BrokerIngestionUnaffectedByShare_Integration(t *testing.T) {
	repo, pool := newProcessorIntegrationTestDB(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO sensor_chip (name) VALUES ('BH1750') ON CONFLICT (name) DO NOTHING`)
	require.NoError(t, err)
	h := NewMessageHandler(slog.Default(), repo, NewSensorCache(), &autoSendCapture{})
	send := func(suffix string, msg proto.Message) {
		t.Helper()
		body, err := proto.Marshal(msg)
		require.NoError(t, err)
		require.NoError(t, h.Handle(ctx, rmq.Message{RoutingKey: "leaflab.share-ingest-a." + suffix, Body: body}))
	}
	send("manifest", &firmwarepb.DeviceManifest{DeviceId: "share-ingest-a", Sensors: []*firmwarepb.SensorDescriptor{
		{Name: "lux-a", Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx", I2CAddress: 0x23, ChipModel: "BH1750"},
	}})
	board := twoOwnerBoardID(t, pool, "share-ingest-a")
	require.NotZero(t, board)
	var ownerID, friendID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO leaflab_user (oidc_sub) VALUES ('share-ingest-owner') RETURNING leaflab_user_id`).Scan(&ownerID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO leaflab_user (oidc_sub) VALUES ('share-ingest-friend') RETURNING leaflab_user_id`).Scan(&friendID))
	var historyID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id)
		VALUES ($1, $2) RETURNING board_owner_history_id`, board, ownerID).Scan(&historyID))
	var shareID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO board_share
		(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3, $4) RETURNING board_share_id`, board, friendID, historyID, ownerID).Scan(&shareID))
	beforeOpen, beforeTotal := 0, 0
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE valid_to IS NULL), count(*) FROM board_share
		WHERE board_id = $1`, board).Scan(&beforeOpen, &beforeTotal))

	// Send a reading and a rename after sharing.
	send("sensor.lux-a", &firmwarepb.SensorReading{Value: 42, UptimeMs: 1000})
	send("manifest", &firmwarepb.DeviceManifest{DeviceId: "share-ingest-a", Sensors: []*firmwarepb.SensorDescriptor{
		{Name: "lux-a-renamed", Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx", I2CAddress: 0x23, ChipModel: "BH1750"},
	}})

	snap := twoOwnerSnapshot(t, pool, board)
	assert.NotEmpty(t, snap["reading"], "reading still ingested while shared")
	assert.Len(t, snap["sensor"], 1, "rename still reaches the sensor while shared")
	afterOpen, afterTotal := 0, 0
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE valid_to IS NULL), count(*) FROM board_share
		WHERE board_id = $1`, board).Scan(&afterOpen, &afterTotal))
	assert.Equal(t, beforeOpen, afterOpen, "ingestion does not end the share")
	assert.Equal(t, beforeTotal, afterTotal, "ingestion adds no share rows")
	var validTo *time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT valid_to FROM board_share WHERE board_share_id = $1`, shareID).Scan(&validTo))
	assert.Nil(t, validTo, "the open share is untouched")

	// An open household board share and location share also leave ingestion
	// alone: the reading still lands and neither household share is disturbed.
	var householdID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO household (created_by_leaflab_user_id) VALUES ($1) RETURNING household_id`, ownerID).Scan(&householdID))
	_, err = pool.Exec(ctx, `INSERT INTO household_membership (household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $2)`, householdID, ownerID)
	require.NoError(t, err)
	var regionID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO region (name, owner_leaflab_user_id) VALUES ('share-ingest-room', $1) RETURNING region_id`, ownerID).Scan(&regionID))
	var householdBoardShareID, householdLocationShareID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO household_share (household_id, board_id, board_owner_history_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3, $4) RETURNING household_share_id`, householdID, board, historyID, ownerID).Scan(&householdBoardShareID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO household_share (household_id, region_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3) RETURNING household_share_id`, householdID, regionID, ownerID).Scan(&householdLocationShareID))

	send("sensor.lux-a", &firmwarepb.SensorReading{Value: 43, UptimeMs: 2000})
	snap = twoOwnerSnapshot(t, pool, board)
	assert.NotEmpty(t, snap["reading"], "reading still ingested while shared with the household")
	for _, id := range []int64{householdBoardShareID, householdLocationShareID} {
		var householdValidTo *time.Time
		require.NoError(t, pool.QueryRow(ctx, `SELECT valid_to FROM household_share WHERE household_share_id = $1`, id).Scan(&householdValidTo))
		assert.Nilf(t, householdValidTo, "ingestion does not end household share %d", id)
	}
}

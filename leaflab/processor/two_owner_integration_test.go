//go:build integration

// Real-Postgres check that a board's broker messages write only that board's
// rows, and that an unknown device creates only an unowned board record.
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

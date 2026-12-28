//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// migration022Row is one sensor_measure_history interval, with valid_to nil while open.
type migration022Row struct {
	SensorTypeName string
	Unit           string
	FromBeginning  bool         // valid_from is '-infinity' (backfilled row)
	ValidFrom      sql.NullTime // nil when FromBeginning
	ValidTo        sql.NullTime
}

// measureHistoryTableExists reports whether sensor_measure_history is present.
func measureHistoryTableExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.tables
		WHERE table_name = 'sensor_measure_history'`).Scan(&n))
	return n == 1
}

// measureHistoryIntervals returns a sensor's history rows, oldest first.
func measureHistoryIntervals(t *testing.T, db *sql.DB, sensorID int64) []migration022Row {
	t.Helper()
	rows, err := db.Query(`SELECT st.name, h.unit, h.valid_from = '-infinity',
		       CASE WHEN h.valid_from = '-infinity' THEN NULL ELSE h.valid_from END, h.valid_to
		FROM sensor_measure_history h
		JOIN sensor_type st ON st.sensor_type_id = h.sensor_type_id
		WHERE h.sensor_id = $1
		ORDER BY h.valid_from, h.history_id`, sensorID)
	require.NoError(t, err)
	defer rows.Close()
	var out []migration022Row
	for rows.Next() {
		var r migration022Row
		require.NoError(t, rows.Scan(&r.SensorTypeName, &r.Unit, &r.FromBeginning, &r.ValidFrom, &r.ValidTo))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

// migration022Board inserts a board and returns its id.
func migration022Board(t *testing.T, db *sql.DB, deviceID string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ($1) RETURNING board_id`, deviceID).Scan(&id))
	return id
}

// migration022Sensor inserts a sensor of the named type and unit and returns its id.
func migration022Sensor(t *testing.T, db *sql.DB, boardID int64, name, typeName, unit string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.QueryRow(`INSERT INTO sensor (board_id, sensor_type_id, name, unit)
		VALUES ($1, (SELECT sensor_type_id FROM sensor_type WHERE name = $2), $3, $4)
		RETURNING sensor_id`, boardID, typeName, name, unit).Scan(&id))
	return id
}

// migration022Pause ensures the next statement's NOW() differs from the previous one.
func migration022Pause() { time.Sleep(5 * time.Millisecond) }

// TestSensorMeasureHistory proves migration 022 backfills one open row per sensor,
// keeps history in step with unit and type changes through the trigger, and reverses cleanly.
func TestSensorMeasureHistory(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	// Migration 022 is the subject; reach it by absolute target so later migrations don't move it.
	require.NoError(t, runner.Migrate(21))
	require.False(t, measureHistoryTableExists(t, db), "history table absent before 022")

	boardID := migration022Board(t, db, "dev-022-backfill")
	sensorID := migration022Sensor(t, db, boardID, "probe", "temperature", "degC")

	// Pre-existing sensor rows must be backfilled by the up migration.
	require.NoError(t, runner.Migrate(22))
	require.True(t, measureHistoryTableExists(t, db), "history table added by up migration")

	backfilled := measureHistoryIntervals(t, db, sensorID)
	require.Len(t, backfilled, 1, "one open backfill row per existing sensor")
	assert.Equal(t, "temperature", backfilled[0].SensorTypeName)
	assert.Equal(t, "degC", backfilled[0].Unit)
	assert.True(t, backfilled[0].FromBeginning, "backfill valid_from is -infinity")
	assert.False(t, backfilled[0].ValidTo.Valid, "backfill row is open")

	// A unit change closes the open row and opens a new one carrying the new unit.
	migration022Pause()
	_, err = db.Exec(`UPDATE sensor SET unit = 'K' WHERE sensor_id = $1`, sensorID)
	require.NoError(t, err)

	afterUnit := measureHistoryIntervals(t, db, sensorID)
	require.Len(t, afterUnit, 2, "unit change adds one interval")
	assert.Equal(t, "degC", afterUnit[0].Unit)
	assert.True(t, afterUnit[0].ValidTo.Valid, "old interval closed")
	assert.Equal(t, "K", afterUnit[1].Unit)
	assert.False(t, afterUnit[1].ValidTo.Valid, "new interval open")
	assert.True(t, afterUnit[0].ValidTo.Time.Equal(afterUnit[1].ValidFrom.Time), "intervals touch with no gap")

	// Writing the same value again is a no-op.
	migration022Pause()
	_, err = db.Exec(`UPDATE sensor SET unit = 'K', sensor_type_id = sensor_type_id WHERE sensor_id = $1`, sensorID)
	require.NoError(t, err)
	assert.Len(t, measureHistoryIntervals(t, db, sensorID), 2, "same-value update adds no interval")

	// A type change is recorded with the unit in force at the time.
	migration022Pause()
	_, err = db.Exec(`UPDATE sensor SET sensor_type_id = (SELECT sensor_type_id FROM sensor_type WHERE name = 'illuminance'),
		unit = 'lx' WHERE sensor_id = $1`, sensorID)
	require.NoError(t, err)
	afterType := measureHistoryIntervals(t, db, sensorID)
	require.Len(t, afterType, 3, "type change adds one interval")
	assert.Equal(t, "illuminance", afterType[2].SensorTypeName)
	assert.Equal(t, "lx", afterType[2].Unit)
	assert.Equal(t, "K", afterType[1].Unit, "earlier interval keeps its unit")
	assert.Equal(t, "temperature", afterType[1].SensorTypeName, "earlier interval keeps its type")

	// Two changes in one transaction share NOW(), so the open row is rewritten rather than closed empty.
	migration022Pause()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE sensor SET unit = 'mK' WHERE sensor_id = $1`, sensorID)
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE sensor SET unit = 'cK' WHERE sensor_id = $1`, sensorID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	sameTxn := measureHistoryIntervals(t, db, sensorID)
	require.Len(t, sameTxn, 4, "one extra interval for the transaction, not one per statement")
	last := sameTxn[3]
	assert.Equal(t, "cK", last.Unit, "open interval holds the final unit of the transaction")
	assert.False(t, last.ValidTo.Valid)
	for _, r := range sameTxn[:3] {
		assert.True(t, r.ValidTo.Valid, "all earlier intervals closed")
	}
	assert.False(t, sameTxn[2].ValidFrom.Time.Equal(sameTxn[3].ValidFrom.Time), "transaction interval starts after the prior one")

	// A sensor inserted after the migration is tracked from its first row.
	newSensorID := migration022Sensor(t, db, boardID, "probe-2", "temperature", "degC")
	fresh := measureHistoryIntervals(t, db, newSensorID)
	require.Len(t, fresh, 1, "insert opens one interval")
	assert.Equal(t, "degC", fresh[0].Unit)
	assert.False(t, fresh[0].ValidTo.Valid)

	// Down drops the table and trigger; up re-creates them and backfills again.
	require.NoError(t, runner.Steps(-1))
	assert.False(t, measureHistoryTableExists(t, db), "history table dropped by down migration")
	var triggers int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.triggers
		WHERE trigger_name = 'trg_sensor_measure_history'`).Scan(&triggers))
	assert.Equal(t, 0, triggers, "trigger dropped by down migration")

	require.NoError(t, runner.Steps(1))
	require.True(t, measureHistoryTableExists(t, db), "history table restored by re-applying up")
	reapplied := measureHistoryIntervals(t, db, sensorID)
	require.Len(t, reapplied, 1, "re-running up backfills one open row per sensor")
	assert.Equal(t, "cK", reapplied[0].Unit, "backfill reflects current sensor state")
	assert.Equal(t, "illuminance", reapplied[0].SensorTypeName)
}

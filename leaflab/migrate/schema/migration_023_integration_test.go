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

// migration023Row is one region_parent_history interval.
type migration023Row struct {
	ParentRegionID sql.NullInt64
	ValidFrom      time.Time
	ValidTo        sql.NullTime
	Inferred       bool
}

// inferredColumnExists reports whether region_parent_history.inferred is present.
func inferredColumnExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'region_parent_history' AND column_name = 'inferred'`).Scan(&n))
	return n == 1
}

// regionParentIntervals returns a region's history rows ordered oldest first.
func regionParentIntervals(t *testing.T, db *sql.DB, regionID int64) []migration023Row {
	t.Helper()
	rows, err := db.Query(`SELECT parent_region_id, valid_from, valid_to, inferred
		FROM region_parent_history
		WHERE region_id = $1
		ORDER BY valid_from, history_id`, regionID)
	require.NoError(t, err)
	defer rows.Close()
	var out []migration023Row
	for rows.Next() {
		var r migration023Row
		require.NoError(t, rows.Scan(&r.ParentRegionID, &r.ValidFrom, &r.ValidTo, &r.Inferred))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

// insertRegionAt inserts a region with an explicit created_at timestamp.
func insertRegionAt(t *testing.T, db *sql.DB, name string, parentID *int64, createdAt time.Time) int64 {
	t.Helper()
	var id int64
	require.NoError(t, db.QueryRow(`INSERT INTO region (name, parent_region_id, created_at)
		VALUES ($1, $2, $3) RETURNING region_id`, name, parentID, createdAt).Scan(&id))
	return id
}

// TestInferredRegionParent proves migration 023 inserts closed inferred parent
// rows before migration 017's backfill for pre-existing nested regions, skips
// top-level regions and regions created with their history row in one
// transaction, feeds v_sensor_reading_enriched, and reverses cleanly.
func TestInferredRegionParent(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(16))

	tGrandparent := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	tParent := time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC)
	tChild := time.Date(2025, 1, 20, 0, 0, 0, 0, time.UTC)

	grandparentID := insertRegionAt(t, db, "house", nil, tGrandparent)
	parentID := insertRegionAt(t, db, "greenhouse", &grandparentID, tParent)
	childID := insertRegionAt(t, db, "shelf-a", &parentID, tChild)

	// Reach migration 22 so 017's backfill creates open rows at NOW().
	require.NoError(t, runner.Migrate(22))
	require.False(t, inferredColumnExists(t, db), "inferred column absent before 023")

	// Capture original valid_from timestamps written by migration 017.
	var origParentValidFrom, origChildValidFrom time.Time
	require.NoError(t, db.QueryRow(`SELECT valid_from FROM region_parent_history
		WHERE region_id = $1 AND valid_to IS NULL`, parentID).Scan(&origParentValidFrom))
	require.NoError(t, db.QueryRow(`SELECT valid_from FROM region_parent_history
		WHERE region_id = $1 AND valid_to IS NULL`, childID).Scan(&origChildValidFrom))

	// A region created with its history row in one transaction has start >= valid_from.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var sameTxID int64
	require.NoError(t, tx.QueryRow(`INSERT INTO region (name, parent_region_id, created_at)
		VALUES ('shelf-b', $1, NOW()) RETURNING region_id`, parentID).Scan(&sameTxID))
	_, err = tx.Exec(`INSERT INTO region_parent_history (region_id, parent_region_id, valid_from)
		VALUES ($1, $2, NOW())`, sameTxID, parentID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	// Seed a reading taken before migration 017's backfill to confirm the view walk picks up inferred rows.
	var boardID, sensorID int64
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ('dev-023') RETURNING board_id`).Scan(&boardID))
	require.NoError(t, db.QueryRow(`INSERT INTO sensor (board_id, sensor_type_id, name, unit, region_id)
		VALUES ($1, (SELECT sensor_type_id FROM sensor_type WHERE name = 'temperature'), 'probe', 'degC', $2)
		RETURNING sensor_id`, boardID, childID).Scan(&sensorID))
	readingTime := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	_, err = db.Exec(`INSERT INTO sensor_reading (sensor_id, region_id, value, valid, uptime_s, recorded_at)
		VALUES ($1, $2, 22.5, true, 100, $3)`, sensorID, childID, readingTime)
	require.NoError(t, err)

	// Apply migration 023.
	require.NoError(t, runner.Migrate(23))
	require.True(t, inferredColumnExists(t, db), "inferred column added by up migration")

	// Grandparent (top-level) gets no inferred row.
	gpRows := regionParentIntervals(t, db, grandparentID)
	require.Len(t, gpRows, 1, "top-level region gets no inferred row")
	assert.False(t, gpRows[0].ParentRegionID.Valid)
	assert.False(t, gpRows[0].ValidTo.Valid)
	assert.False(t, gpRows[0].Inferred)

	// Parent gets an inferred row from GREATEST(parent.created_at, grandparent.created_at) to original valid_from.
	pRows := regionParentIntervals(t, db, parentID)
	require.Len(t, pRows, 2, "nested parent region gets one inferred row")
	assert.True(t, pRows[0].Inferred)
	assert.Equal(t, grandparentID, pRows[0].ParentRegionID.Int64)
	assert.True(t, pRows[0].ValidFrom.Equal(tParent))
	require.True(t, pRows[0].ValidTo.Valid)
	assert.True(t, pRows[0].ValidTo.Time.Equal(origParentValidFrom))
	assert.False(t, pRows[1].Inferred)
	assert.True(t, pRows[1].ValidFrom.Equal(origParentValidFrom))
	assert.False(t, pRows[1].ValidTo.Valid)

	// Child gets an inferred row from GREATEST(child.created_at, parent.created_at) to original valid_from.
	cRows := regionParentIntervals(t, db, childID)
	require.Len(t, cRows, 2, "nested child region gets one inferred row")
	assert.True(t, cRows[0].Inferred)
	assert.Equal(t, parentID, cRows[0].ParentRegionID.Int64)
	assert.True(t, cRows[0].ValidFrom.Equal(tChild))
	require.True(t, cRows[0].ValidTo.Valid)
	assert.True(t, cRows[0].ValidTo.Time.Equal(origChildValidFrom))
	assert.False(t, cRows[1].Inferred)
	assert.True(t, cRows[1].ValidFrom.Equal(origChildValidFrom))
	assert.False(t, cRows[1].ValidTo.Valid)

	// Region created with its history row in one transaction gets no inferred row.
	sameTxRows := regionParentIntervals(t, db, sameTxID)
	require.Len(t, sameTxRows, 1, "same-transaction region gets no inferred row")
	assert.False(t, sameTxRows[0].Inferred)
	assert.False(t, sameTxRows[0].ValidTo.Valid)

	// v_sensor_reading_enriched walks the inferred rows for pre-backfill readings.
	var pathName string
	require.NoError(t, db.QueryRow(`SELECT region_path_name FROM v_sensor_reading_enriched
		WHERE sensor_id = $1 AND recorded_at = $2`, sensorID, readingTime).Scan(&pathName))
	assert.Equal(t, "house / greenhouse / shelf-a", pathName)

	// Still exactly one open row per region.
	var maxOpen int
	require.NoError(t, db.QueryRow(`SELECT MAX(c) FROM (
		SELECT count(*) AS c FROM region_parent_history WHERE valid_to IS NULL GROUP BY region_id
	) t`).Scan(&maxOpen))
	assert.Equal(t, 1, maxOpen)

	// Down removes inferred rows and drops the inferred column.
	require.NoError(t, runner.Steps(-1))
	assert.False(t, inferredColumnExists(t, db), "inferred column dropped by down migration")
	var totalRows int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM region_parent_history`).Scan(&totalRows))
	assert.Equal(t, 4, totalRows, "only the four original open rows remain after down")

	// Re-applying up restores the inferred column and rows.
	require.NoError(t, runner.Steps(1))
	require.True(t, inferredColumnExists(t, db))
	assert.Len(t, regionParentIntervals(t, db, childID), 2)

	// Confirm the runner reports the latest embedded migration version.
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	ver, _, err := runner.Version()
	require.NoError(t, err)
	assert.Equal(t, latest, ver)
}

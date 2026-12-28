//go:build integration

package schema_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

// measureHistoryTableExists reports whether sensor_measure_history is present.
func measureHistoryTableExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.tables
		WHERE table_name = 'sensor_measure_history'`).Scan(&n))
	return n == 1
}

//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

func exportAuditTableExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var exists bool
	require.NoError(t, db.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name = 'leaflab_export_audit'
	)`).Scan(&exists))
	return exists
}

// TestExportAuditMigration verifies migration 027 creates and drops
// leaflab_export_audit cleanly, anchored to runner.LatestVersion().
func TestExportAuditMigration(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)

	// Up to latest.
	require.NoError(t, runner.Migrate(latest))
	ver, _, err := runner.Version()
	require.NoError(t, err)
	assert.Equal(t, latest, ver)
	assert.True(t, exportAuditTableExists(t, db), "leaflab_export_audit must exist after migrate up")

	// Verify expected columns and absence of any raw credential column.
	rows, err := db.Query(`SELECT column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'leaflab_export_audit'
		ORDER BY ordinal_position`)
	require.NoError(t, err)
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		cols = append(cols, c)
		lower := strings.ToLower(c)
		for _, forbidden := range []string{"token", "secret", "bearer", "password", "authorization"} {
			assert.NotContains(t, lower, forbidden, "column %q must not store raw credentials", c)
		}
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{
		"id",
		"requested_at",
		"user_id",
		"oidc_sub",
		"credential_id",
		"selection_json",
		"range_start",
		"range_end",
		"time_zone",
		"format",
		"row_count",
		"outcome",
		"error_code",
	}, cols)

	// Anchor to version 27 before stepping down so later migrations do not shift Steps(-1).
	require.NoError(t, runner.Migrate(27))
	require.NoError(t, runner.Steps(-1))
	assert.False(t, exportAuditTableExists(t, db), "leaflab_export_audit must be dropped by down migration")

	// Re-applying up recreates leaflab_export_audit at version 27.
	require.NoError(t, runner.Steps(1))
	assert.True(t, exportAuditTableExists(t, db), "leaflab_export_audit must exist after re-applying up migration")
	ver, _, err = runner.Version()
	require.NoError(t, err)
	assert.Equal(t, uint(27), ver)
	// Return to latest so the schema state matches the start of the test.
	require.NoError(t, runner.Migrate(latest))
}

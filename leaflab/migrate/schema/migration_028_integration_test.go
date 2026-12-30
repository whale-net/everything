//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

func apiTokenHasOriginColumn(t *testing.T, db *sql.DB) (exists bool, isNullable string) {
	t.Helper()
	err := db.QueryRow(`SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'leaflab_api_token' AND column_name = 'origin'`).Scan(&isNullable)
	if err == sql.ErrNoRows {
		return false, ""
	}
	require.NoError(t, err)
	return true, isNullable
}

// TestGrantCredentialOriginMigration verifies migration 028 adds and drops
// the nullable origin column on leaflab_api_token cleanly, anchored to
// runner.LatestVersion().
func TestGrantCredentialOriginMigration(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)

	require.NoError(t, runner.Migrate(latest))
	ver, _, err := runner.Version()
	require.NoError(t, err)
	assert.Equal(t, latest, ver)

	exists, nullable := apiTokenHasOriginColumn(t, db)
	assert.True(t, exists, "origin column must exist after migrate up")
	assert.Equal(t, "YES", nullable, "origin column must be nullable")

	// Existing/legacy NULL origin and tagged origins are both accepted by schema.
	_, err = db.Exec(`INSERT INTO leaflab_api_token (identity, token_hash, name, origin) VALUES ($1, $2, $3, $4)`,
		"sub-a", "hash-null", "legacy", nil)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO leaflab_api_token (identity, token_hash, name, origin) VALUES ($1, $2, $3, $4)`,
		"sub-a", "hash-signin", "agent", "sign_in")
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO leaflab_api_token (identity, token_hash, name, origin) VALUES ($1, $2, $3, $4)`,
		"sub-a", "hash-named", "laptop", "named")
	require.NoError(t, err)

	// Down one step from 028 drops the origin column.
	require.NoError(t, runner.Migrate(28))
	require.NoError(t, runner.Steps(-1))
	exists, _ = apiTokenHasOriginColumn(t, db)
	assert.False(t, exists, "origin column must be dropped by down migration")

	// Re-applying up restores the nullable origin column.
	require.NoError(t, runner.Steps(1))
	require.NoError(t, runner.Migrate(latest))
	exists, nullable = apiTokenHasOriginColumn(t, db)
	assert.True(t, exists, "origin column must exist after re-applying up migration")
	assert.Equal(t, "YES", nullable, "re-applied origin column must be nullable")
	ver, _, err = runner.Version()
	require.NoError(t, err)
	assert.Equal(t, latest, ver)
}

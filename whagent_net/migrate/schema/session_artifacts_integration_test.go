//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
)

func TestMigrationSessionArtifacts_SchemaAndReversibility(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Up())

	version, dirty, err := runner.Version()
	require.NoError(t, err)
	assert.False(t, dirty)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	assert.Equal(t, latest, version)

	rows, err := sqlDB.QueryContext(ctx, `
		SELECT column_name, is_nullable
		FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'session_artifacts'
	`)
	require.NoError(t, err)
	defer rows.Close()

	nullableByCol := make(map[string]string)
	for rows.Next() {
		var col, nullable string
		require.NoError(t, rows.Scan(&col, &nullable))
		nullableByCol[col] = nullable
	}
	require.NoError(t, rows.Err())

	for _, col := range []string{
		"id", "session_id", "event_id", "virtual_path",
		"s3_bucket", "s3_key", "content_type", "size_bytes", "sha256", "created_at",
	} {
		_, ok := nullableByCol[col]
		assert.True(t, ok, "expected column %q on session_artifacts", col)
	}
	assert.Equal(t, "YES", nullableByCol["event_id"])
	assert.Equal(t, "NO", nullableByCol["session_id"])
	assert.Equal(t, "NO", nullableByCol["s3_key"])

	var idxExists bool
	require.NoError(t, sqlDB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_indexes
			WHERE schemaname = 'public'
			  AND tablename = 'session_artifacts'
			  AND indexname = 'idx_session_artifacts_session_created'
		)
	`).Scan(&idxExists))
	assert.True(t, idxExists, "expected idx_session_artifacts_session_created index")

	// Anchor reversibility check to migration 025 directly.
	const sessionArtifactsVersion = 25
	require.NoError(t, runner.Migrate(sessionArtifactsVersion))
	require.NoError(t, runner.Steps(-1))

	var tableExists bool
	require.NoError(t, sqlDB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = 'session_artifacts'
		)
	`).Scan(&tableExists))
	assert.False(t, tableExists, "down migration should drop session_artifacts")

	require.NoError(t, runner.Steps(1))
	require.NoError(t, sqlDB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = 'session_artifacts'
		)
	`).Scan(&tableExists))
	assert.True(t, tableExists, "re-up migration should recreate session_artifacts")
}

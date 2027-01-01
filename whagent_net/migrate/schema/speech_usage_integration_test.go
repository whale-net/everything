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

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
)

// Migration 032 is the subject of this test, so its version is pinned here
// rather than derived from head.
func TestMigration032_SpeechUsage_UpDownUp(t *testing.T) {
	ctx := context.Background()
	const speechUsageVersion = 32

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(speechUsageVersion))
	version, dirty, err := runner.Version()
	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, uint(speechUsageVersion), version)

	assert.True(t, tableExists(t, ctx, db, "speech_usage"))

	rows, err := sqlDB.QueryContext(ctx, `
		SELECT column_name, is_nullable
		FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'speech_usage'
	`)
	require.NoError(t, err)
	nullableByCol := make(map[string]string)
	for rows.Next() {
		var col, nullable string
		require.NoError(t, rows.Scan(&col, &nullable))
		nullableByCol[col] = nullable
	}
	require.NoError(t, rows.Close())
	require.NoError(t, rows.Err())

	notNullCols := []string{"id", "session_id", "agent_definition_id", "payer_iss", "payer_sub", "direction", "model", "requested_at"}
	nullCols := []string{"generation_id", "cost_usd", "unknown_cost_flagged_at"}
	for _, col := range notNullCols {
		assert.Equal(t, "NO", nullableByCol[col], "column %s must be NOT NULL", col)
	}
	for _, col := range nullCols {
		assert.Equal(t, "YES", nullableByCol[col], "column %s must be nullable", col)
	}
	assert.Len(t, nullableByCol, len(notNullCols)+len(nullCols))

	var precision, scale int
	require.NoError(t, sqlDB.QueryRowContext(ctx, `
		SELECT numeric_precision, numeric_scale
		FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'speech_usage' AND column_name = 'cost_usd'
	`).Scan(&precision, &scale))
	assert.Equal(t, 18, precision)
	assert.Equal(t, 10, scale)

	indexes := map[string]string{}
	idxRows, err := sqlDB.QueryContext(ctx, `
		SELECT indexname, indexdef FROM pg_indexes
		WHERE schemaname = 'public' AND tablename = 'speech_usage'
	`)
	require.NoError(t, err)
	for idxRows.Next() {
		var name, def string
		require.NoError(t, idxRows.Scan(&name, &def))
		indexes[name] = def
	}
	require.NoError(t, idxRows.Close())
	require.NoError(t, idxRows.Err())
	assert.Contains(t, indexes, "idx_speech_usage_requested_at")
	partial, ok := indexes["idx_speech_usage_unknown_cost"]
	require.True(t, ok, "expected the partial unknown-cost index")
	assert.Contains(t, partial, "cost_usd IS NULL")

	constraintDefs := []string{}
	cRows, err := sqlDB.QueryContext(ctx, `
		SELECT pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'speech_usage'::regclass AND contype = 'c'
	`)
	require.NoError(t, err)
	for cRows.Next() {
		var def string
		require.NoError(t, cRows.Scan(&def))
		constraintDefs = append(constraintDefs, def)
	}
	require.NoError(t, cRows.Close())
	require.NoError(t, cRows.Err())
	joined := strings.Join(constraintDefs, "\n")
	assert.Contains(t, joined, "speech_to_text")
	assert.Contains(t, joined, "text_to_speech")
	assert.Regexp(t, `cost_usd >= \(?0`, joined)

	require.NoError(t, runner.Steps(-1))
	assert.False(t, tableExists(t, ctx, db, "speech_usage"), "down migration must drop speech_usage")

	require.NoError(t, runner.Steps(1))
	assert.True(t, tableExists(t, ctx, db, "speech_usage"), "re-up migration must recreate speech_usage")
}

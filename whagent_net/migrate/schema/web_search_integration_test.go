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

// Migration 022 is the subject: rows written before it read as web search off.
func TestMigrationWebSearch_ExistingRowsReadOffAndBoundIsChecked(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	const webSearchVersion = 22
	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(webSearchVersion-1))
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO agent_definition (agent_id, model, tool_set, max_turns, max_cost_usd)
		VALUES ('pre-web-search', 'm', '[]', 10, 1.0)
	`)
	require.NoError(t, err)
	require.NoError(t, runner.Migrate(webSearchVersion))

	var search bool
	var max int
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		`SELECT web_search, web_search_max_searches FROM agent_definition WHERE agent_id = 'pre-web-search'`).Scan(&search, &max))
	assert.False(t, search)
	assert.Equal(t, 1, max)

	for _, bad := range []int{0, 6} {
		_, err = sqlDB.ExecContext(ctx,
			`UPDATE agent_definition SET web_search_max_searches = $1 WHERE agent_id = 'pre-web-search'`, bad)
		require.Error(t, err, "max_searches %d", bad)
		assert.Contains(t, err.Error(), "23514")
	}

	require.NoError(t, runner.Steps(-1))
	require.NoError(t, runner.Steps(1))
}

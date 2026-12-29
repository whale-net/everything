//go:build integration

package register_test

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/config"
	"github.com/whale-net/everything/whagent_net/migrate/register"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
)

func TestRun_WebSearchSeededFromConfig(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir).Up())

	_, agents, err := config.Parse([]byte(`agents:
  - {agent_id: searching-agent, model: m, tools: none, web_search: true, web_search_max_searches: 3}
  - {agent_id: default-bound-agent, model: m, tools: none, web_search: true}
  - {agent_id: offline-agent, model: m, tools: none}
`))
	require.NoError(t, err)
	created, err := register.Run(ctx, pg.Pool, nil, agents, slog.Default())
	require.NoError(t, err)
	require.Equal(t, 3, created)

	for agentID, want := range map[string]struct {
		search bool
		max    int
	}{
		"searching-agent":     {true, 3},
		"default-bound-agent": {true, 1},
		"offline-agent":       {false, 1},
	} {
		var search bool
		var max int
		require.NoError(t, pg.Pool.QueryRow(ctx,
			`SELECT web_search, web_search_max_searches FROM agent_definition WHERE agent_id = $1 AND valid_to IS NULL`,
			agentID).Scan(&search, &max))
		assert.Equal(t, want.search, search, agentID)
		assert.Equal(t, want.max, max, agentID)
	}
}

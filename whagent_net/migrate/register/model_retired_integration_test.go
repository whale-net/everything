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
	"github.com/whale-net/everything/whagent_net/session"
)

// Re-registration leaves a retired model retired and unmodified, and skips a
// new agent referencing it while still creating the others.
func TestRun_RetiredModelStaysRetired(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir).Up())
	store := session.New(pg.Pool, nil)

	models := []config.ModelDefinitionConfig{{Name: "gone", Model: "model-v1"}}
	agent := func(id, modelDef string) config.AgentDefinitionConfig {
		a := config.AgentDefinitionConfig{AgentID: id, ModelDefinition: modelDef, MaxTurns: 1, MaxCostUSD: 1, MaxToolIterations: 1}
		if modelDef == "" {
			a.Model = "plain-model"
		}
		return a
	}
	_, err = register.Run(ctx, pg.Pool, models, nil, slog.Default())
	require.NoError(t, err)
	md, err := store.ModelDefinitions().GetByName(ctx, "gone")
	require.NoError(t, err)
	_, err = store.ModelDefinitions().Retire(ctx, md.ID)
	require.NoError(t, err)

	models[0].Model = "model-v2"
	created, err := register.Run(ctx, pg.Pool, models,
		[]config.AgentDefinitionConfig{agent("uses-gone", "gone"), agent("after", "")}, slog.Default())
	require.NoError(t, err)
	assert.Equal(t, 1, created)

	got, err := store.ModelDefinitions().GetByName(ctx, "gone")
	require.NoError(t, err)
	assert.Equal(t, md.ID, got.ID)
	assert.Equal(t, "model-v1", got.Model)
	assert.NotNil(t, got.RetiredAt)
	skipped, err := store.AgentDefinitions().History(ctx, "uses-gone")
	require.NoError(t, err)
	assert.Empty(t, skipped)
}

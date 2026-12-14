//go:build integration

// Shared seeding for the scope-save integration tests (patch, volume and
// action editors). Included in the srcs of every target that uses it, next
// to migrations_harness_integration_test.go.
package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	manman "github.com/whale-net/everything/manmanv2/models"
)

// scopeFixture is one game with one config and one file strategy on a fully
// migrated database.
type scopeFixture struct {
	pool       *pgxpool.Pool
	gameID     int64
	configID   int64
	strategyID int64
}

func newScopeFixture(t *testing.T) scopeFixture {
	t.Helper()
	pool := newMigratedPool(t)
	ctx := context.Background()

	game, err := NewGameRepository(pool).Create(ctx, &manman.Game{Name: "scope-game", Metadata: manman.JSONB{}})
	if err != nil {
		t.Fatalf("seed game: %v", err)
	}
	cfg, err := NewGameConfigRepository(pool).Create(ctx, &manman.GameConfig{
		GameID: game.GameID, Name: "scope-config", Image: "example:latest",
	})
	if err != nil {
		t.Fatalf("seed config: %v", err)
	}
	strategy, err := NewConfigurationStrategyRepository(pool).Create(ctx, &manman.ConfigurationStrategy{
		GameID: game.GameID, Name: "scope-strategy", StrategyType: "file_properties",
	})
	if err != nil {
		t.Fatalf("seed strategy: %v", err)
	}
	return scopeFixture{pool: pool, gameID: game.GameID, configID: cfg.ConfigID, strategyID: strategy.StrategyID}
}

// seedSession creates a server, a deployment of the fixture's config on it,
// and a session of that deployment. Returns the sgc and session ids.
func (f scopeFixture) seedSession(t *testing.T) (sgcID, sessionID int64) {
	t.Helper()
	var serverID int64
	mustScan(t, f.pool, `INSERT INTO servers (name) VALUES ('scope-server') RETURNING server_id`, []any{&serverID})
	mustScan(t, f.pool, `INSERT INTO server_game_configs (server_id, game_config_id) VALUES ($1, $2) RETURNING sgc_id`,
		[]any{&sgcID}, serverID, f.configID)
	mustScan(t, f.pool, `INSERT INTO sessions (sgc_id, status) VALUES ($1, 'running') RETURNING session_id`,
		[]any{&sessionID}, sgcID)
	return sgcID, sessionID
}

// scopeAction is a minimal valid action definition.
func scopeAction(level string, entityID int64, name string, order int) *manman.ActionDefinition {
	return &manman.ActionDefinition{
		DefinitionLevel: level,
		EntityID:        entityID,
		Name:            name,
		Label:           name,
		CommandTemplate: "say " + name,
		DisplayOrder:    order,
		ButtonStyle:     "primary",
		Enabled:         true,
	}
}

// createAction creates an action through the per-row writer.
func createAction(t *testing.T, pool *pgxpool.Pool, level string, entityID int64, name string, order int) int64 {
	t.Helper()
	id, err := NewActionRepository(pool).Create(context.Background(), scopeAction(level, entityID, name, order), nil, nil)
	if err != nil {
		t.Fatalf("create action %q: %v", name, err)
	}
	return id
}

func mustScan(t *testing.T, pool *pgxpool.Pool, query string, dest []any, args ...any) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), query, args...).Scan(dest...); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	mustScan(t, pool, query, []any{&n}, args...)
	return n
}

// deletedAtOf reads a row's deleted_at directly, bypassing repository filters.
// The row must exist.
func deletedAtOf(t *testing.T, pool *pgxpool.Pool, table, idCol string, id int64) *time.Time {
	t.Helper()
	var at *time.Time
	mustScan(t, pool, `SELECT deleted_at FROM `+table+` WHERE `+idCol+` = $1`, []any{&at}, id)
	return at
}

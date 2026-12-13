//go:build integration

// Round-trip and constraint coverage for migration 050 (save safety: scope
// versions, soft delete of patches/volumes, config action overlay).
//
//	bazel test //manmanv2/migrate:migration_050_integration_test --test_output=all
package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/manmanv2/migrate/schema"
)

var tables050 = []string{
	"configuration_patch_scope_versions",
	"game_config_volume_scope_versions",
	"action_scope_versions",
	"game_config_action_overlays",
}

func tableExists050(ctx context.Context, t *testing.T, db *dbtest.Postgres, name string) bool {
	t.Helper()
	var ok bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = $1)`, name).Scan(&ok); err != nil {
		t.Fatalf("check table %s: %v", name, err)
	}
	return ok
}

func columnExists050(ctx context.Context, t *testing.T, db *dbtest.Postgres, table, column string) bool {
	t.Helper()
	var ok bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = $1 AND column_name = $2)`,
		table, column).Scan(&ok); err != nil {
		t.Fatalf("check column %s.%s: %v", table, column, err)
	}
	return ok
}

// fkDeleteAction050 returns pg_constraint.confdeltype: 'a' no action,
// 'c' cascade, 'n' set null, 'r' restrict.
func fkDeleteAction050(ctx context.Context, t *testing.T, db *dbtest.Postgres, name string) string {
	t.Helper()
	var action string
	if err := db.Pool.QueryRow(ctx,
		`SELECT confdeltype::text FROM pg_constraint WHERE conname = $1`, name).Scan(&action); err != nil {
		t.Fatalf("read FK %s: %v", name, err)
	}
	return action
}

func count050(ctx context.Context, t *testing.T, db *dbtest.Postgres, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

func TestMigration050_RoundTripAndConstraints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)

	// 1. Seed pre-050 rows: a strategy with two patches, one pointing at a volume.
	if err := runner.Migrate(49); err != nil {
		t.Fatalf("Migrate(49): %v", err)
	}
	var gameID, configID, strategyID, volumeID, volume2ID, patchID, patch2ID, actionID int64
	seed := func(q string, dest any, args ...any) {
		t.Helper()
		if err := db.Pool.QueryRow(ctx, q, args...).Scan(dest); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	seed(`INSERT INTO games (name) VALUES ('m050-game') RETURNING game_id`, &gameID)
	seed(`INSERT INTO game_configs (game_id, name, image) VALUES ($1, 'm050-config', 'image') RETURNING config_id`, &configID, gameID)
	seed(`INSERT INTO configuration_strategies (game_id, name, strategy_type, target_path)
		VALUES ($1, 'settings', 'file_json', '/data/settings.json') RETURNING strategy_id`, &strategyID, gameID)
	seed(`INSERT INTO game_config_volumes (config_id, name, container_path, volume_type)
		VALUES ($1, 'data', '/data', 'named') RETURNING volume_id`, &volumeID, configID)
	seed(`INSERT INTO game_config_volumes (config_id, name, container_path)
		VALUES ($1, 'saves', '/saves') RETURNING volume_id`, &volume2ID, configID)
	seed(`INSERT INTO configuration_patches (strategy_id, patch_level, entity_id, patch_content, patch_format, patch_order, volume_id)
		VALUES ($1, 'game_config', $2, '{"a":1}', 'json_merge_patch', 0, $3) RETURNING patch_id`, &patchID, strategyID, configID, volumeID)
	seed(`INSERT INTO configuration_patches (strategy_id, patch_level, entity_id, patch_content, patch_format, patch_order)
		VALUES ($1, 'game_config', $2, '{"b":2}', 'json_merge_patch', 1) RETURNING patch_id`, &patch2ID, strategyID, configID)
	seed(`INSERT INTO action_definitions (definition_level, entity_id, name, label, command_template)
		VALUES ('game', $1, 'save_game', 'Save Game', 'save') RETURNING action_id`, &actionID, gameID)

	// 2. Up to 050: rows survive, new shape is present.
	if err := runner.Migrate(50); err != nil {
		t.Fatalf("Migrate(50): %v", err)
	}
	for _, tb := range tables050 {
		if !tableExists050(ctx, t, db, tb) {
			t.Fatalf("table %s missing after Migrate(50)", tb)
		}
	}
	for _, tb := range []string{"configuration_patches", "game_config_volumes"} {
		if !columnExists050(ctx, t, db, tb, "deleted_at") {
			t.Fatalf("%s.deleted_at missing after Migrate(50)", tb)
		}
	}
	if n := count050(ctx, t, db, `SELECT COUNT(*) FROM configuration_patches WHERE strategy_id = $1 AND deleted_at IS NULL`, strategyID); n != 2 {
		t.Fatalf("live patches after up = %d, want 2", n)
	}
	if n := count050(ctx, t, db, `SELECT COUNT(*) FROM game_config_volumes WHERE config_id = $1 AND deleted_at IS NULL`, configID); n != 2 {
		t.Fatalf("live volumes after up = %d, want 2", n)
	}
	var volType string
	var patchVolume sql.NullInt64
	if err := db.Pool.QueryRow(ctx, `SELECT volume_type FROM game_config_volumes WHERE volume_id = $1`, volumeID).Scan(&volType); err != nil || volType != "named" {
		t.Fatalf("volume_type after up = %q (err %v), want named", volType, err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT volume_id FROM configuration_patches WHERE patch_id = $1`, patchID).Scan(&patchVolume); err != nil || !patchVolume.Valid || patchVolume.Int64 != volumeID {
		t.Fatalf("patch volume_id after up = %v (err %v), want %d", patchVolume, err, volumeID)
	}

	// FKs no longer cascade or null out.
	if a := fkDeleteAction050(ctx, t, db, "configuration_patches_strategy_id_fkey"); a != "a" {
		t.Fatalf("strategy FK delete action = %q, want a (no action)", a)
	}
	if a := fkDeleteAction050(ctx, t, db, "configuration_patches_volume_id_fkey"); a != "a" {
		t.Fatalf("volume FK delete action = %q, want a (no action)", a)
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM configuration_strategies WHERE strategy_id = $1`, strategyID); err == nil {
		t.Fatal("hard-deleting a strategy with patches must fail after 050")
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM game_config_volumes WHERE volume_id = $1`, volumeID); err == nil {
		t.Fatal("hard-deleting a volume referenced by a patch must fail after 050")
	}

	// Scope versions: (scope, version) is unique, so a stale save collides.
	insertVersion := func(t *testing.T, q string, args ...any) error {
		t.Helper()
		_, err := db.Pool.Exec(ctx, q, args...)
		return err
	}
	patchVer := `INSERT INTO configuration_patch_scope_versions (strategy_id, patch_level, entity_id, version, saved_by, snapshot)
		VALUES ($1, 'game_config', $2, $3, 'u', '[]')`
	volVer := `INSERT INTO game_config_volume_scope_versions (game_config_id, version, saved_by, snapshot) VALUES ($1, $2, 'u', '[]')`
	actVer := `INSERT INTO action_scope_versions (definition_level, entity_id, version, saved_by, snapshot) VALUES ('game_config', $1, $2, 'u', '[]')`
	for _, c := range []struct {
		name string
		q    string
		args func(v int) []any
	}{
		{"patch", patchVer, func(v int) []any { return []any{strategyID, configID, v} }},
		{"volume", volVer, func(v int) []any { return []any{configID, v} }},
		{"action", actVer, func(v int) []any { return []any{configID, v} }},
	} {
		if err := insertVersion(t, c.q, c.args(1)...); err != nil {
			t.Fatalf("%s scope version 1: %v", c.name, err)
		}
		if err := insertVersion(t, c.q, c.args(1)...); err == nil {
			t.Fatalf("%s scope: duplicate version 1 must conflict", c.name)
		}
		if err := insertVersion(t, c.q, c.args(0)...); err == nil {
			t.Fatalf("%s scope: version 0 must be rejected", c.name)
		}
		if err := insertVersion(t, c.q, c.args(2)...); err != nil {
			t.Fatalf("%s scope version 2: %v", c.name, err)
		}
	}

	// Config action overlay: one row per (config, game action).
	overlay := `INSERT INTO game_config_action_overlays (config_id, action_id, hidden, display_order) VALUES ($1, $2, TRUE, 3)`
	if _, err := db.Pool.Exec(ctx, overlay, configID, actionID); err != nil {
		t.Fatalf("insert overlay: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, overlay, configID, actionID); err == nil {
		t.Fatal("duplicate overlay for (config, action) must fail")
	}

	// Soft-delete one patch and one volume; they must survive the down.
	if _, err := db.Pool.Exec(ctx, `UPDATE configuration_patches SET deleted_at = NOW() WHERE patch_id = $1`, patch2ID); err != nil {
		t.Fatalf("soft-delete patch: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE game_config_volumes SET deleted_at = NOW() WHERE volume_id = $1`, volume2ID); err != nil {
		t.Fatalf("soft-delete volume: %v", err)
	}

	// 3. Down to 049: no rows lost, prior FK behavior restored.
	if err := runner.Migrate(49); err != nil {
		t.Fatalf("Migrate(49) (rolling back 050): %v", err)
	}
	for _, tb := range tables050 {
		if tableExists050(ctx, t, db, tb) {
			t.Fatalf("table %s still present after rolling back 050", tb)
		}
	}
	for _, tb := range []string{"configuration_patches", "game_config_volumes"} {
		if columnExists050(ctx, t, db, tb, "deleted_at") {
			t.Fatalf("%s.deleted_at still present after rolling back 050", tb)
		}
	}
	if n := count050(ctx, t, db, `SELECT COUNT(*) FROM configuration_patches WHERE strategy_id = $1`, strategyID); n != 2 {
		t.Fatalf("patches after down = %d, want 2 (soft-deleted kept)", n)
	}
	if n := count050(ctx, t, db, `SELECT COUNT(*) FROM game_config_volumes WHERE config_id = $1`, configID); n != 2 {
		t.Fatalf("volumes after down = %d, want 2 (soft-deleted kept)", n)
	}
	if a := fkDeleteAction050(ctx, t, db, "configuration_patches_strategy_id_fkey"); a != "c" {
		t.Fatalf("strategy FK delete action after down = %q, want c (cascade)", a)
	}
	if a := fkDeleteAction050(ctx, t, db, "configuration_patches_volume_id_fkey"); a != "n" {
		t.Fatalf("volume FK delete action after down = %q, want n (set null)", a)
	}

	// 4. Back up to head.
	if err := runner.Up(); err != nil {
		t.Fatalf("Up after rollback: %v", err)
	}
	latest, err := runner.LatestVersion()
	if err != nil {
		t.Fatalf("LatestVersion: %v", err)
	}
	version, dirty, err := runner.Version()
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if dirty || version != latest {
		t.Fatalf("after Up: version=%d dirty=%v, want %d clean", version, dirty, latest)
	}
	if n := count050(ctx, t, db, `SELECT COUNT(*) FROM configuration_patches WHERE strategy_id = $1 AND deleted_at IS NULL`, strategyID); n != 2 {
		t.Fatalf("live patches after re-up = %d, want 2", n)
	}
}

//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/tools/app_registry/migrate/schema"
)

// TestMigration_ReleaseRunTargetFirmwareKind checks a firmware target row is
// rejected one step before the head's firmware-kind migration and accepted at it.
func TestMigration_ReleaseRunTargetFirmwareKind(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)

	latest, err := runner.LatestVersion()
	if err != nil || latest == 0 {
		t.Fatalf("LatestVersion = %d, %v", latest, err)
	}
	if err := runner.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}

	// Migration 033 is the subject; anchor absolutely on either side of it.
	const subject = 33
	insert := func() error {
		var runID string
		if err := sqlDB.QueryRowContext(ctx, `
			INSERT INTO release_run (triggered_by, requested_scope, temporal_workflow_id)
			VALUES ('t', 's', gen_random_uuid()::text) RETURNING release_run_id`).Scan(&runID); err != nil {
			t.Fatalf("insert run: %v", err)
		}
		_, err := sqlDB.ExecContext(ctx,
			`INSERT INTO release_run_target (release_run_id, owner_full_name, kind) VALUES ($1, 'fw', 'firmware')`, runID)
		return err
	}

	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("Migrate(%d): %v", subject-1, err)
	}
	if err := insert(); err == nil {
		t.Fatalf("firmware insert succeeded before migration %d", subject)
	}
	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d): %v", subject, err)
	}
	if err := insert(); err != nil {
		t.Fatalf("firmware insert failed at migration %d: %v", subject, err)
	}
	// Down must tolerate existing firmware rows.
	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("down with firmware rows: %v", err)
	}
}

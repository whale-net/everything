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

// TestMigration_ReleaseRunDev checks release_run.dev is absent one step before
// the dev-flag migration and defaults false on existing rows at it.
func TestMigration_ReleaseRunDev(t *testing.T) {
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
	const subject = 34
	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("Migrate(%d): %v", subject-1, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO release_run (triggered_by, requested_scope, temporal_workflow_id) VALUES ('t','s','wf-old')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT dev FROM release_run`); err == nil {
		t.Fatalf("dev column exists before migration %d", subject)
	}
	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d): %v", subject, err)
	}
	var dev bool
	if err := sqlDB.QueryRowContext(ctx, `SELECT dev FROM release_run WHERE temporal_workflow_id='wf-old'`).Scan(&dev); err != nil || dev {
		t.Fatalf("dev = %v, err %v; want false", dev, err)
	}
	if err := runner.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}
}

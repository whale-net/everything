//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/tools/app_registry/migrate/schema"
)

// TestMigration_AwaitingApprovalState derives the head via LatestVersion,
// checks the head is clean, and that the awaiting_approval state is accepted
// at head and rejected after rolling back one step.
func TestMigration_AwaitingApprovalState(t *testing.T) {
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
	if v, dirty, err := runner.Version(); err != nil || dirty || v != latest {
		t.Fatalf("version = %d dirty=%v err=%v, want %d clean", v, dirty, err, latest)
	}

	// Assert on the CHECK constraint definition.
	var def string
	q := `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'release_run_target_state_check'`
	if err := sqlDB.QueryRowContext(ctx, q).Scan(&def); err != nil {
		t.Fatalf("read constraint: %v", err)
	}
	if !strings.Contains(def, "awaiting_approval") {
		t.Fatalf("up: constraint lacks awaiting_approval: %s", def)
	}

	// Migration 032 is the subject; anchor absolutely on either side of it.
	if err := runner.Migrate(31); err != nil {
		t.Fatalf("Migrate(31): %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, q).Scan(&def); err != nil {
		t.Fatalf("read constraint: %v", err)
	}
	if strings.Contains(def, "awaiting_approval") {
		t.Fatalf("down: constraint still has awaiting_approval: %s", def)
	}
	if err := runner.Migrate(32); err != nil {
		t.Fatalf("Migrate(32): %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, q).Scan(&def); err != nil || !strings.Contains(def, "awaiting_approval") {
		t.Fatalf("re-up: constraint = %q err=%v", def, err)
	}
}

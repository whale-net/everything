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

// TestMigration_ArtifactArchiveLifecycle derives the head via LatestVersion,
// checks migration 037's schema at the subject version, and verifies it
// rolls back cleanly while preserving existing artifact rows.
func TestMigration_ArtifactArchiveLifecycle(t *testing.T) {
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
	if latest < 37 {
		t.Fatalf("LatestVersion = %d, want at least 37", latest)
	}
	if err := runner.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if v, dirty, err := runner.Version(); err != nil || dirty || v != latest {
		t.Fatalf("version = %d dirty=%v err=%v, want %d clean", v, dirty, err, latest)
	}

	const subject = 37
	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d): %v", subject, err)
	}

	constraintDef := func(name string) string {
		t.Helper()
		var def string
		q := `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = $1`
		if err := sqlDB.QueryRowContext(ctx, q, name).Scan(&def); err != nil {
			t.Fatalf("read constraint %s: %v", name, err)
		}
		return def
	}
	if def := constraintDef("artifact_state_check"); !strings.Contains(def, "archived") {
		t.Fatalf("up: artifact_state_check lacks archived: %s", def)
	}
	if def := constraintDef("artifact_state_shape"); !strings.Contains(def, "archived") || !strings.Contains(def, "archived_at") {
		t.Fatalf("up: artifact_state_shape lacks archived/archived_at: %s", def)
	}
	for _, table := range []string{
		"artifact_preservation", "artifact_preservation_event",
		"archive_plan", "archive_candidate", "archive_run", "archive_run_item",
	} {
		var regclass sql.NullString
		if err := sqlDB.QueryRowContext(ctx, `SELECT to_regclass($1)::text`, table).Scan(&regclass); err != nil {
			t.Fatalf("to_regclass(%s): %v", table, err)
		}
		if !regclass.Valid {
			t.Fatalf("up: table %s missing", table)
		}
	}

	var appID, buildID, artifactID string
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO app (domain, name) VALUES ('acme', 'archive-migration')
		RETURNING app_id`).Scan(&appID); err != nil {
		t.Fatalf("seed app: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO build (git_sha, workflow_run_id) VALUES ('deadbeef', 'archive-migration-run')
		RETURNING build_id`).Scan(&buildID); err != nil {
		t.Fatalf("seed build: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO artifact (kind, app_id, repository, version, digest, build_id, published_at,
		                      state, provenance, version_source, state_changed_at)
		VALUES ('image', $1, 'ghcr.io/acme/archive-migration', 'v1.0.0', 'sha256:mig-1', $2, NOW(),
		        'published', 'observed', 'tag', NOW())
		RETURNING artifact_id`, appID, buildID).Scan(&artifactID); err != nil {
		t.Fatalf("seed artifact: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		UPDATE artifact
		   SET state = 'archived', archived_at = NOW(), archive_fail_reason = 'last failure', state_changed_at = NOW()
		 WHERE artifact_id = $1`, artifactID); err != nil {
		t.Fatalf("archive artifact at head: %v", err)
	}

	// Archived versions stay in artifact_version_idx and cannot be reused.
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO artifact (kind, app_id, repository, version, digest, build_id, published_at,
		                      state, provenance, version_source, state_changed_at)
		VALUES ('image', $1, 'ghcr.io/acme/archive-migration', 'v1.0.0', 'sha256:mig-2', $2, NOW(),
		        'published', 'observed', 'tag', NOW())`, appID, buildID); err == nil {
		t.Fatalf("reused archived version succeeded, want unique violation")
	}

	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("Migrate(%d) down: %v", subject-1, err)
	}
	var state string
	if err := sqlDB.QueryRowContext(ctx, `SELECT state FROM artifact WHERE artifact_id = $1`, artifactID).Scan(&state); err != nil {
		t.Fatalf("read restored artifact: %v", err)
	}
	if state != "published" {
		t.Fatalf("down: archived row restored to state %q, want published", state)
	}
	if def := constraintDef("artifact_state_check"); strings.Contains(def, "archived") {
		t.Fatalf("down: artifact_state_check still has archived: %s", def)
	}
	if def := constraintDef("artifact_state_shape"); strings.Contains(def, "archived") {
		t.Fatalf("down: artifact_state_shape still has archived: %s", def)
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT archived_at FROM artifact WHERE artifact_id = $1`, artifactID); err == nil {
		t.Fatalf("down: archived_at column still exists")
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT archive_fail_reason FROM artifact WHERE artifact_id = $1`, artifactID); err == nil {
		t.Fatalf("down: archive_fail_reason column still exists")
	}
	for _, table := range []string{
		"artifact_preservation", "artifact_preservation_event",
		"archive_plan", "archive_candidate", "archive_run", "archive_run_item",
	} {
		var regclass sql.NullString
		if err := sqlDB.QueryRowContext(ctx, `SELECT to_regclass($1)::text`, table).Scan(&regclass); err != nil {
			t.Fatalf("to_regclass(%s) down: %v", table, err)
		}
		if regclass.Valid {
			t.Fatalf("down: table %s still exists", table)
		}
	}

	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d) re-up: %v", subject, err)
	}
	if def := constraintDef("artifact_state_check"); !strings.Contains(def, "archived") {
		t.Fatalf("re-up: artifact_state_check lacks archived: %s", def)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		UPDATE artifact SET state = 'archived', archived_at = NOW() WHERE artifact_id = $1`, artifactID); err != nil {
		t.Fatalf("re-up: archive restored row: %v", err)
	}
}

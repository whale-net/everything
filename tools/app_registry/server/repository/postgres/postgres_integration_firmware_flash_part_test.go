//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/tools/app_registry/migrate/schema"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// TestMigration_FirmwareFlashPart derives the head via LatestVersion, checks
// migration 038's schema at the subject version, and verifies it rolls back
// while leaving existing firmware records in place.
func TestMigration_FirmwareFlashPart(t *testing.T) {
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
	const subject = 38
	if latest < subject {
		t.Fatalf("LatestVersion = %d, want at least %d", latest, subject)
	}
	if err := runner.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if v, dirty, err := runner.Version(); err != nil || dirty || v != latest {
		t.Fatalf("version = %d dirty=%v err=%v, want %d clean", v, dirty, err, latest)
	}

	tableExists := func(name string) bool {
		t.Helper()
		var reg sql.NullString
		if err := sqlDB.QueryRowContext(ctx, `SELECT to_regclass($1)::text`, name).Scan(&reg); err != nil {
			t.Fatalf("to_regclass(%s): %v", name, err)
		}
		return reg.Valid
	}
	columnExists := func(table, column string) bool {
		t.Helper()
		var n int
		if err := sqlDB.QueryRowContext(ctx, `
			SELECT count(*) FROM information_schema.columns
			 WHERE table_name = $1 AND column_name = $2`, table, column).Scan(&n); err != nil {
			t.Fatalf("columns(%s.%s): %v", table, column, err)
		}
		return n > 0
	}

	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("Migrate(%d): %v", subject-1, err)
	}
	if tableExists("firmware_flash_part") {
		t.Fatalf("up: firmware_flash_part exists before migration %d", subject)
	}
	if columnExists("firmware_provenance", "chip") || columnExists("firmware_provenance", "flash_size") {
		t.Fatalf("up: chip/flash_size columns exist before migration %d", subject)
	}

	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d): %v", subject, err)
	}
	if !tableExists("firmware_flash_part") {
		t.Fatalf("up: firmware_flash_part missing at migration %d", subject)
	}
	if !columnExists("firmware_provenance", "chip") || !columnExists("firmware_provenance", "flash_size") {
		t.Fatalf("up: chip/flash_size columns missing at migration %d", subject)
	}

	var appID, buildID, artifactID string
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO app (domain, name) VALUES ('acme', 'fw-flash-migration')
		RETURNING app_id`).Scan(&appID); err != nil {
		t.Fatalf("seed app: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO build (git_sha, workflow_run_id) VALUES ('deadbeef', 'fw-flash-migration-run')
		RETURNING build_id`).Scan(&buildID); err != nil {
		t.Fatalf("seed build: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO artifact (kind, app_id, repository, version, digest, build_id, published_at,
		                      state, provenance, version_source, state_changed_at)
		VALUES ('firmware', $1, 's3://blobs/fw', 'b7', 'sha256:mig-fw', $2, NOW(),
		        'published', 'observed', 'tag', NOW())
		RETURNING artifact_id`, appID, buildID).Scan(&artifactID); err != nil {
		t.Fatalf("seed firmware artifact: %v", err)
	}
	var provID string
	if err := sqlDB.QueryRowContext(ctx, `
		INSERT INTO firmware_provenance (artifact_id, app_id, build_number, git_commit,
			signature_digest, key_slot_id, channel, hardware_target, image_size,
			image_sha256, storage_bucket, storage_key)
		VALUES ($1, $2, 7, 'abc', 'sig', 'slot0', 'prod', 'esp32', 100,
		        'a7', 'blobs', 'blobs/sha256/a7')
		RETURNING firmware_provenance_id`, artifactID, appID).Scan(&provID); err != nil {
		t.Fatalf("seed firmware provenance: %v", err)
	}
	var chip, flashSize string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT chip, flash_size FROM firmware_provenance WHERE firmware_provenance_id = $1`, provID).
		Scan(&chip, &flashSize); err != nil {
		t.Fatalf("read chip/flash_size defaults: %v", err)
	}
	if chip != "" || flashSize != "" {
		t.Fatalf("default chip/flash_size = %q/%q, want empty", chip, flashSize)
	}

	insertPart := func(name string, offset, size int64) error {
		_, err := sqlDB.ExecContext(ctx, `
			INSERT INTO firmware_flash_part (firmware_provenance_id, name, part_offset, size, sha256, storage_key)
			VALUES ($1, $2, $3, $4, $5, $6)`, provID, name, offset, size, "sha-"+name, "blobs/sha256/"+name)
		return err
	}
	if err := insertPart("app", 0x10000, 100); err != nil {
		t.Fatalf("insert app part: %v", err)
	}
	if err := insertPart("app", 0x10000, 100); err == nil {
		t.Fatal("duplicate part name succeeded, want unique violation")
	}
	if err := insertPart("bootloader", -1, 10); err == nil {
		t.Fatal("negative offset succeeded, want check violation")
	}
	if err := insertPart("partitions", 0x8000, 0); err == nil {
		t.Fatal("zero size succeeded, want check violation")
	}

	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("Migrate(%d) down: %v", subject-1, err)
	}
	if tableExists("firmware_flash_part") {
		t.Fatal("down: firmware_flash_part still exists")
	}
	if columnExists("firmware_provenance", "chip") || columnExists("firmware_provenance", "flash_size") {
		t.Fatal("down: chip/flash_size columns still exist")
	}
	var count int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*) FROM firmware_provenance WHERE firmware_provenance_id = $1`, provID).Scan(&count); err != nil {
		t.Fatalf("read preserved provenance: %v", err)
	}
	if count != 1 {
		t.Fatalf("down: firmware_provenance rows = %d, want 1", count)
	}

	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d) re-up: %v", subject, err)
	}
	if err := insertPart("app", 0x10000, 100); err != nil {
		t.Fatalf("re-up: insert app part: %v", err)
	}
}

func TestFirmwareFlashParts_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "leaflab", "fw-flash", "none")
	art, _, err := recordArtifactTx(t, reg, repository.Artifact{
		Kind: repository.ArtifactKindFirmware, AppID: appID,
		Repository: "s3://fw/leaflab", Version: "b7",
		Digest: "opaque-flash-7", BuildID: seedBuild(t, pool, "flash-"+uuid.NewString()),
	}, nil)
	if err != nil {
		t.Fatalf("record firmware artifact: %v", err)
	}
	repo := reg.Artifacts()

	appSHA := strings.Repeat("f", 64)
	bootSHA := strings.Repeat("b", 64)
	err = reg.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		if err := r.Artifacts().InsertFirmwareProvenance(ctx, repository.FirmwareProvenance{
			ArtifactID: art.ArtifactID, AppID: appID, BuildNumber: 7,
			GitCommit: "abc", SignatureDigest: "sig", KeySlotID: "slot0", Channel: "prod",
			HardwareTarget: "esp32", ImageSize: 100, ImageSHA256: fmt.Sprintf("%064x", 7),
			StorageBucket: "blobs", StorageKey: "blobs/sha256/" + appSHA,
			Chip: "esp32", FlashSize: "4MB",
		}); err != nil {
			return err
		}
		return r.Artifacts().InsertFirmwareFlashParts(ctx, art.ArtifactID, []repository.FirmwareFlashPart{
			{Name: "app", Offset: 0x10000, Size: 100, SHA256: appSHA, StorageKey: "blobs/sha256/" + appSHA},
			{Name: "bootloader", Offset: 0x1000, Size: 20, SHA256: bootSHA, StorageKey: "blobs/sha256/" + bootSHA},
		})
	})
	if err != nil {
		t.Fatalf("insert provenance and flash parts: %v", err)
	}

	prov, err := repo.GetFirmwareProvenanceByArtifactID(ctx, art.ArtifactID)
	if err != nil || prov.Chip != "esp32" || prov.FlashSize != "4MB" {
		t.Fatalf("provenance chip/flash_size = %q/%q, %v", prov.Chip, prov.FlashSize, err)
	}
	parts, err := repo.ListFirmwareFlashParts(ctx, art.ArtifactID)
	if err != nil || len(parts) != 2 {
		t.Fatalf("ListFirmwareFlashParts = %d, %v; want 2", len(parts), err)
	}
	if parts[0].Name != "bootloader" || parts[1].Name != "app" {
		t.Fatalf("parts order = %q,%q, want bootloader,app", parts[0].Name, parts[1].Name)
	}
	got, err := repo.GetFirmwareFlashPart(ctx, art.ArtifactID, "app")
	if err != nil || got.Offset != 0x10000 || got.Size != 100 || got.SHA256 != appSHA || got.StorageKey != "blobs/sha256/"+appSHA {
		t.Fatalf("GetFirmwareFlashPart = %+v, %v", got, err)
	}
	if _, err := repo.GetFirmwareFlashPart(ctx, art.ArtifactID, "otadata"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("missing part err = %v, want ErrNotFound", err)
	}
	if err := repo.InsertFirmwareFlashParts(ctx, art.ArtifactID, []repository.FirmwareFlashPart{
		{Name: "app", Offset: 0x10000, Size: 100, SHA256: appSHA, StorageKey: "blobs/sha256/" + appSHA},
	}); !errors.Is(err, repository.ErrAlreadyExists) {
		t.Fatalf("duplicate flash part insert err = %v, want ErrAlreadyExists", err)
	}
	if err := repo.InsertFirmwareFlashParts(ctx, uuid.NewString(), []repository.FirmwareFlashPart{
		{Name: "app", Offset: 0x10000, Size: 100, SHA256: appSHA, StorageKey: "blobs/sha256/" + appSHA},
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("unknown artifact insert err = %v, want ErrNotFound", err)
	}
}

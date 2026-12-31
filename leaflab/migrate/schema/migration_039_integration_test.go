//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

const migration039Sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestFirmwareReleaseFlashSetSchema covers migration 039 up and down: old
// releases keep no set (never backfilled), a release records its chip,
// flash_size and immutable part rows, and the checks hold.
func TestFirmwareReleaseFlashSetSchema(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(38))

	insertRelease := `INSERT INTO firmware_release (build_number, hardware_target,
		trust_anchor_marker, signing_key_slot, image_sha256, payload_size_bytes, payload_sha256,
		git_commit, object_key, registry_artifact_id, chip, flash_size)
		VALUES ($1, 'esp32', 'marker', 0, $2, 10, $2, 'abc', $3, $4, $5, $6)
		RETURNING firmware_release_id`
	var oldID int64
	require.NoError(t, db.QueryRow(`INSERT INTO firmware_release (build_number, hardware_target,
		trust_anchor_marker, signing_key_slot, image_sha256, payload_size_bytes, payload_sha256,
		git_commit, object_key, registry_artifact_id)
		VALUES (1, 'esp32', 'marker', 0, $1, 10, $1, 'abc', 'fw/1', 'a1')
		RETURNING firmware_release_id`, migration039Sha).Scan(&oldID))

	require.NoError(t, runner.Migrate(39))
	var chip, flashSize string
	require.NoError(t, db.QueryRow(`SELECT chip, flash_size FROM firmware_release
		WHERE firmware_release_id = $1`, oldID).Scan(&chip, &flashSize))
	assert.Empty(t, chip)
	assert.Empty(t, flashSize, "an old release is not backfilled")
	var parts int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM firmware_release_flash_part
		WHERE firmware_release_id = $1`, oldID).Scan(&parts))
	assert.Zero(t, parts)

	var releaseID int64
	require.NoError(t, db.QueryRow(insertRelease, 2, migration039Sha, "fw/2", "a2", "esp32", "4MB").Scan(&releaseID))
	_, err = db.Exec(insertRelease, 3, migration039Sha, "fw/3", "a3", "esp32", "")
	assert.ErrorContains(t, err, "firmware_release_flash_set_identity")
	_, err = db.Exec(insertRelease, 3, migration039Sha, "fw/3", "a3", "", "4MB")
	assert.ErrorContains(t, err, "firmware_release_flash_set_identity")

	insertPart := `INSERT INTO firmware_release_flash_part
		(firmware_release_id, name, part_offset, size, sha256, object_key)
		VALUES ($1, $2, $3, $4, $5, $6)`
	_, err = db.Exec(insertPart, releaseID, "app", 0x10000, 4096, migration039Sha, "leaflab/app.bin")
	require.NoError(t, err)
	for _, bad := range []struct {
		name string
		args []any
		want string
	}{
		{"unknown name", []any{releaseID, "ota", 0, 1, migration039Sha, "leaflab/x.bin"}, "name"},
		{"duplicate name", []any{releaseID, "app", 0, 1, migration039Sha, "leaflab/x.bin"}, "unique"},
		{"negative offset", []any{releaseID, "bootloader", -1, 1, migration039Sha, "leaflab/x.bin"}, "part_offset"},
		{"zero size", []any{releaseID, "bootloader", 0, 0, migration039Sha, "leaflab/x.bin"}, "size"},
		{"bad digest", []any{releaseID, "bootloader", 0, 1, "nope", "leaflab/x.bin"}, "sha256"},
		{"url key", []any{releaseID, "bootloader", 0, 1, migration039Sha, "https://bucket/x"}, "object_key"},
	} {
		_, err := db.Exec(insertPart, bad.args...)
		assert.ErrorContains(t, err, bad.want, bad.name)
	}

	// Part rows are immutable, including through the release's withdrawal.
	_, err = db.Exec(`UPDATE firmware_release_flash_part SET size = 99
		WHERE firmware_release_id = $1 AND name = 'app'`, releaseID)
	assert.ErrorContains(t, err, "immutable")
	_, err = db.Exec(`DELETE FROM firmware_release_flash_part
		WHERE firmware_release_id = $1 AND name = 'app'`, releaseID)
	assert.ErrorContains(t, err, "immutable")
	_, err = db.Exec(`UPDATE firmware_release SET chip = 'other' WHERE firmware_release_id = $1`, releaseID)
	assert.ErrorContains(t, err, "immutable")

	// Down drops the table and columns, keeping the old release; up restores them.
	require.NoError(t, runner.Migrate(38))
	var tables int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.tables
		WHERE table_name = 'firmware_release_flash_part'`).Scan(&tables))
	assert.Zero(t, tables)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'firmware_release' AND column_name IN ('chip', 'flash_size')`).Scan(&tables))
	assert.Zero(t, tables)
	var kept int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM firmware_release
		WHERE firmware_release_id = $1`, oldID).Scan(&kept))
	assert.Equal(t, 1, kept)
	require.NoError(t, runner.Migrate(39))
}

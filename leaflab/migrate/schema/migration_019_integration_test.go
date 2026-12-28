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

func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.QueryRow(`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok))
	return ok
}

// timescaleImage provides the timescaledb extension migration 001 needs.
const timescaleImage = "timescale/timescaledb:latest-pg16"

// TestDeviceEnrolmentTables proves the enrolment/credential/offer/report
// tables apply, enforce their constraints, and reverse cleanly.
func TestDeviceEnrolmentTables(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	// Absolute target so the Steps(±1) hop below stays anchored to 019 as later migrations land.
	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(19))

	var userID, boardA, boardB int64
	require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ('u1') RETURNING leaflab_user_id`).Scan(&userID))
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ('dev-a') RETURNING board_id`).Scan(&boardA))
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ('dev-b') RETURNING board_id`).Scan(&boardB))

	// enrolment_code: kind/board_id coupling, expiry ordering, unique hash.
	ins := `INSERT INTO enrolment_code (code_hash, kind, issuer_leaflab_user_id, board_id, expires_at)
	        VALUES ($1, $2, $3, $4, NOW() + interval '15 minutes')`
	_, err = db.Exec(ins, "h1", "enrol", userID, nil)
	require.NoError(t, err)
	_, err = db.Exec(ins, "h2", "enrol", userID, boardA)
	require.Error(t, err, "enrol code must not carry a board")
	_, err = db.Exec(ins, "h3", "repair", userID, nil)
	require.Error(t, err, "repair code needs a board")
	_, err = db.Exec(ins, "h4", "repair", userID, boardA)
	require.NoError(t, err)
	_, err = db.Exec(ins, "h1", "enrol", userID, nil)
	require.Error(t, err, "code_hash is unique")
	_, err = db.Exec(`INSERT INTO enrolment_code (code_hash, kind, issuer_leaflab_user_id, issued_at, expires_at)
	        VALUES ('h5','enrol',$1,NOW(),NOW() - interval '1 minute')`, userID)
	require.Error(t, err, "expiry must follow issue")

	// device_credential: one current per board, history allowed, other boards independent.
	cred := `INSERT INTO device_credential (board_id, credential_hash, valid_to) VALUES ($1, $2, $3)`
	_, err = db.Exec(cred, boardA, "c1", nil)
	require.NoError(t, err)
	_, err = db.Exec(cred, boardA, "c2", nil)
	require.Error(t, err, "second current credential for a board must be refused")
	_, err = db.Exec(`UPDATE device_credential SET valid_to = NOW() WHERE board_id = $1`, boardA)
	require.NoError(t, err)
	_, err = db.Exec(cred, boardA, "c2", nil)
	require.NoError(t, err, "replacement after closing the old one")
	_, err = db.Exec(cred, boardB, "c3", nil)
	require.NoError(t, err)

	// firmware_offer: one live offer per board+channel; superseding frees the slot.
	offer := `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id)
	          VALUES ($1, $2, 1, 'sha', $3, 'loc', $4)`
	_, err = db.Exec(offer, boardA, "dev", 10, userID)
	require.NoError(t, err)
	_, err = db.Exec(offer, boardA, "dev", 10, userID)
	require.Error(t, err, "second live dev offer refused")
	_, err = db.Exec(offer, boardA, "prod", 10, userID)
	require.NoError(t, err, "other channel independent")
	_, err = db.Exec(offer, boardA, "beta", 10, userID)
	require.Error(t, err, "bad channel")
	_, err = db.Exec(offer, boardB, "dev", 0, userID)
	require.Error(t, err, "size must be positive")
	_, err = db.Exec(`UPDATE firmware_offer SET superseded_at = NOW() WHERE board_id=$1 AND channel='dev'`, boardA)
	require.NoError(t, err)
	_, err = db.Exec(offer, boardA, "dev", 10, userID)
	require.NoError(t, err)

	// board_firmware_report: enums enforced.
	rep := `INSERT INTO board_firmware_report (board_id, last_update_result, login_kind) VALUES ($1, $2, $3)`
	_, err = db.Exec(rep, boardA, "applied", "own")
	require.NoError(t, err)
	_, err = db.Exec(rep, boardA, nil, "shared")
	require.NoError(t, err)
	_, err = db.Exec(rep, boardA, "exploded", "own")
	require.Error(t, err)
	_, err = db.Exec(rep, boardA, "applied", "other")
	require.Error(t, err)

	// Down removes the tables; up restores them.
	require.NoError(t, runner.Steps(-1))
	for _, tbl := range []string{"enrolment_code", "device_credential", "firmware_offer", "board_firmware_report"} {
		assert.False(t, tableExists(t, db, tbl), tbl)
	}
	require.NoError(t, runner.Steps(1))
	for _, tbl := range []string{"enrolment_code", "device_credential", "firmware_offer", "board_firmware_report"} {
		assert.True(t, tableExists(t, db, tbl), tbl)
	}
}

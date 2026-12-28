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

// TestAPITokenTable proves migration 021 creates leaflab_api_token with its
// uniqueness rules (hash globally, name per live identity), keeps revoked
// names reusable, and reverses cleanly.
func TestAPITokenTable(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	// Absolute target: 021 is the subject, so the Steps(±1) hop stays anchored as later migrations land.
	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(21))
	version, dirty, err := runner.Version()
	require.NoError(t, err)
	require.False(t, dirty)
	require.Equal(t, uint(21), version)

	ins := `INSERT INTO leaflab_api_token (identity, token_hash, name) VALUES ($1, $2, $3)`
	_, err = db.Exec(ins, "sub-a", "hash-1", "workstation")
	require.NoError(t, err, "first token inserts")
	_, err = db.Exec(ins, "sub-a", "hash-1", "other")
	require.Error(t, err, "token_hash is unique")
	_, err = db.Exec(ins, "sub-a", "hash-2", "workstation")
	require.Error(t, err, "name is unique among one identity's live tokens")
	_, err = db.Exec(ins, "sub-b", "hash-3", "workstation")
	require.NoError(t, err, "another identity may reuse a name")
	_, err = db.Exec(ins, "sub-a", "hash-4", nil)
	require.NoError(t, err, "unnamed token allowed")
	_, err = db.Exec(ins, "sub-a", "hash-5", nil)
	require.NoError(t, err, "several unnamed tokens allowed")

	_, err = db.Exec(`UPDATE leaflab_api_token SET revoked_at = NOW() WHERE token_hash = 'hash-1'`)
	require.NoError(t, err)
	_, err = db.Exec(ins, "sub-a", "hash-6", "workstation")
	require.NoError(t, err, "revoking frees the name for reuse")

	var live, total int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM leaflab_api_token WHERE revoked_at IS NULL`).Scan(&live))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM leaflab_api_token`).Scan(&total))
	assert.Equal(t, 4, live, "live tokens exclude the revoked row")
	assert.Equal(t, 5, total, "revoked rows stay as history")

	// Down removes the table; up restores it empty.
	require.NoError(t, runner.Steps(-1))
	version, _, err = runner.Version()
	require.NoError(t, err)
	assert.Equal(t, uint(20), version)
	assert.False(t, tableExists(t, db, "leaflab_api_token"), "table dropped by down migration")

	require.NoError(t, runner.Steps(1))
	assert.True(t, tableExists(t, db, "leaflab_api_token"), "table restored by re-applying up")
	var rows int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM leaflab_api_token`).Scan(&rows))
	assert.Equal(t, 0, rows, "re-applied table starts empty")
}

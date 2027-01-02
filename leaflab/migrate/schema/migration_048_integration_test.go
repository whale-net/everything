//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// TestBoardChangeLogMigrationUpgradeAndConstraints upgrades a populated
// database through migration 048: nothing is backfilled, a row holds the
// actor, an optional credential with no foreign key and the previous and new
// values, rows are append-only, and the down migration removes the table
// again. The head is derived via runner.LatestVersion(), never hard-coded.
func TestBoardChangeLogMigrationUpgradeAndConstraints(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, latest, uint(48))

	require.NoError(t, runner.Migrate(47))
	assert.False(t, tableExists(t, db, "board_change_log"), "board_change_log exists before migration")

	// Seed a user and a board before the migration, so the upgrade runs over
	// populated data.
	var userID, boardID int64
	require.NoError(t, db.QueryRow(`
		INSERT INTO leaflab_user (oidc_sub, display_name)
		VALUES ('change-log-mig-user', 'Change Log Mig')
		RETURNING leaflab_user_id`).Scan(&userID))
	require.NoError(t, db.QueryRow(`
		INSERT INTO board (device_id) VALUES ('change-log-mig-board')
		RETURNING board_id`).Scan(&boardID))

	require.NoError(t, runner.Migrate(latest))
	require.True(t, tableExists(t, db, "board_change_log"), "board_change_log exists after migration")
	var count int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM board_change_log`).Scan(&count))
	assert.Zero(t, count, "no board change rows are backfilled")

	// A row records the actor, the credential that made the change (no
	// foreign key, so any uuid is accepted), the kind and both values.
	var changeID int64
	changedAt := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, db.QueryRow(`
		INSERT INTO board_change_log
			(board_id, changed_at, actor_user_id, actor_credential_id, change_kind, summary,
			 previous_value, new_value)
		VALUES ($1, $2, $3, '0f8fad5b-d9cb-469f-a165-70867728950e', 'board_rename',
		        'renamed board from "old" to "new"', '{"name":"old"}'::jsonb, '{"name":"new"}'::jsonb)
		RETURNING board_change_log_id`, boardID, changedAt, userID).Scan(&changeID))
	require.NotZero(t, changeID)

	var previousName, newName string
	require.NoError(t, db.QueryRow(`
		SELECT previous_value->>'name', new_value->>'name'
		FROM board_change_log WHERE board_change_log_id = $1`, changeID).Scan(&previousName, &newName))
	assert.Equal(t, "old", previousName)
	assert.Equal(t, "new", newName)

	// The previous and new values are optional (a change may have only one
	// side), while the actor and the board are required and kept.
	_, err = db.Exec(`
		INSERT INTO board_change_log (board_id, actor_user_id, change_kind, summary)
		VALUES ($1, $2, 'config_push', 'pushed config version 1')`, boardID, userID)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO board_change_log (board_id, actor_user_id, change_kind, summary)
		VALUES ($1, 999999, 'board_rename', 'unknown actor')`, boardID)
	assert.Error(t, err, "the actor must be a leaflab user")
	_, err = db.Exec(`
		INSERT INTO board_change_log (board_id, actor_user_id, change_kind, summary)
		VALUES (999999, $1, 'board_rename', 'unknown board')`, userID)
	assert.Error(t, err, "the board must exist")

	// Append-only: both UPDATE and DELETE are refused.
	_, err = db.Exec(`UPDATE board_change_log SET summary = 'edited' WHERE board_change_log_id = $1`, changeID)
	assert.Error(t, err, "a board change row cannot be updated")
	_, err = db.Exec(`DELETE FROM board_change_log WHERE board_change_log_id = $1`, changeID)
	assert.Error(t, err, "a board change row cannot be deleted")

	// Down removes the table; up brings it back.
	require.NoError(t, runner.Migrate(47))
	assert.False(t, tableExists(t, db, "board_change_log"), "board_change_log dropped by down migration")
	require.NoError(t, runner.Migrate(latest))
	assert.True(t, tableExists(t, db, "board_change_log"), "board_change_log restored by up migration")
}

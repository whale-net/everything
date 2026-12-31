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

// TestOwnershipVisibilityUpgrade upgrades a populated database through 040
// and back. Only a board whose sole ownership was open at upgrade, with no
// other ownership record at all, keeps full history; ownerless locations go
// to the lowest-id current admin.
func TestOwnershipVisibilityUpgrade(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(39))

	userID := func(sub string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ($1)
			RETURNING leaflab_user_id`, sub).Scan(&id))
		return id
	}
	boardID := func(device string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ($1)
			RETURNING board_id`, device).Scan(&id))
		return id
	}
	owner := func(board, user int64, closed bool) int64 {
		var id int64
		q := `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)
			RETURNING board_owner_history_id`
		if closed {
			q = `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_to)
				VALUES ($1, $2, NOW()) RETURNING board_owner_history_id`
		}
		require.NoError(t, db.QueryRow(q, board, user).Scan(&id))
		return id
	}
	region := func(name string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO region (name) VALUES ($1)
			RETURNING region_id`, name).Scan(&id))
		return id
	}

	u1 := userID("sub-1")
	admin2 := userID("sub-2")
	admin3 := userID("sub-3")

	grant := func(user int64, closed bool) {
		q := `INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`
		if closed {
			q = `INSERT INTO leaflab_user_role (leaflab_user_id, role, valid_to)
				VALUES ($1, 'admin', NOW())`
		}
		_, err := db.Exec(q, user)
		require.NoError(t, err)
	}
	grant(u1, true)      // a revoked grant does not count as an admin
	grant(admin2, false) // lowest-id current admin
	grant(admin3, false)

	bOpenOnly := boardID("leaflab-open-only")
	owner(bOpenOnly, u1, false)
	bOtherClosed := boardID("leaflab-other-closed")
	owner(bOtherClosed, admin2, true)
	owner(bOtherClosed, u1, false)
	bSameClosed := boardID("leaflab-same-closed")
	owner(bSameClosed, u1, true)
	owner(bSameClosed, u1, false)
	bClosedOnly := boardID("leaflab-closed-only")
	owner(bClosedOnly, u1, true)

	rOwnerless := region("ownerless")
	rOwned := region("owned")
	_, err = db.Exec(`UPDATE region SET owner_leaflab_user_id = $1 WHERE region_id = $2`, u1, rOwned)
	require.NoError(t, err)

	require.NoError(t, runner.Migrate(40))

	fullHistory := func(board int64) bool {
		var full bool
		require.NoError(t, db.QueryRow(`SELECT full_history FROM board_owner_history
			WHERE board_id = $1 AND valid_to IS NULL`, board).Scan(&full))
		return full
	}
	assert.True(t, fullHistory(bOpenOnly), "open row with no other row keeps full history")
	assert.False(t, fullHistory(bOtherClosed), "a closed row of another user voids the exception")
	assert.False(t, fullHistory(bSameClosed), "a closed row of the same user voids the exception")

	var closedFull bool
	require.NoError(t, db.QueryRow(`SELECT full_history FROM board_owner_history
		WHERE board_id = $1 AND valid_to IS NOT NULL`, bClosedOnly).Scan(&closedFull))
	assert.False(t, closedFull, "a closed row is never full history")

	bAfter := boardID("leaflab-after-upgrade")
	owner(bAfter, u1, false)
	assert.False(t, fullHistory(bAfter), "an ownership inserted after the upgrade takes the default")

	var regionOwner sql.NullInt64
	require.NoError(t, db.QueryRow(`SELECT owner_leaflab_user_id FROM region WHERE region_id = $1`,
		rOwnerless).Scan(&regionOwner))
	assert.Equal(t, admin2, regionOwner.Int64, "ownerless region goes to the lowest-id admin")
	require.NoError(t, db.QueryRow(`SELECT owner_leaflab_user_id FROM region WHERE region_id = $1`,
		rOwned).Scan(&regionOwner))
	assert.Equal(t, u1, regionOwner.Int64, "a region with an owner is untouched")

	// Down drops only the marker; region owners stay.
	require.NoError(t, runner.Migrate(39))
	var cols int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'board_owner_history' AND column_name = 'full_history'`).Scan(&cols))
	assert.Zero(t, cols)
	require.NoError(t, db.QueryRow(`SELECT owner_leaflab_user_id FROM region WHERE region_id = $1`,
		rOwnerless).Scan(&regionOwner))
	assert.Equal(t, admin2, regionOwner.Int64, "down keeps region owners")
	require.NoError(t, runner.Migrate(40))
}

// TestOwnershipVisibilityUpgradeWithoutAdmin checks that an upgrade with no
// admin succeeds and leaves ownerless locations unowned.
func TestOwnershipVisibilityUpgradeWithoutAdmin(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(39))

	var rID int64
	require.NoError(t, db.QueryRow(`INSERT INTO region (name) VALUES ('orphan') RETURNING region_id`).Scan(&rID))
	require.NoError(t, runner.Migrate(40))

	var owner sql.NullInt64
	require.NoError(t, db.QueryRow(`SELECT owner_leaflab_user_id FROM region WHERE region_id = $1`,
		rID).Scan(&owner))
	assert.False(t, owner.Valid, "no admin leaves the location unowned")
}

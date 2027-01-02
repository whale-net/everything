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

// TestHouseholdMigrationUpgradeAndConstraints upgrades a populated database
// through the household migration: no household rows are backfilled, and the
// constraints allow one open membership per user and one open manager per
// household while keeping ended SCD2 rows.
func TestHouseholdMigrationUpgradeAndConstraints(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, latest, uint(46))

	tables := []string{"household", "household_membership", "household_invitation"}
	require.NoError(t, runner.Migrate(45))
	for _, tbl := range tables {
		assert.False(t, tableExists(t, db, tbl), "%s exists before migration", tbl)
	}

	seed := func(sub string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(
			`INSERT INTO leaflab_user (oidc_sub) VALUES ($1) RETURNING leaflab_user_id`, sub).Scan(&id))
		return id
	}
	alice := seed("household-mig-alice")
	bob := seed("household-mig-bob")

	require.NoError(t, runner.Migrate(latest))
	for _, tbl := range tables {
		assert.True(t, tableExists(t, db, tbl), "%s exists after migration", tbl)
	}
	var count int
	for _, tbl := range tables {
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM `+tbl).Scan(&count))
		assert.Zero(t, count, "%s has no backfilled rows", tbl)
	}

	var householdID, membershipID int64
	require.NoError(t, db.QueryRow(`
		INSERT INTO household (created_by_leaflab_user_id) VALUES ($1)
		RETURNING household_id`, alice).Scan(&householdID))
	require.NoError(t, db.QueryRow(`
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $2)
		RETURNING household_membership_id`, householdID, alice).Scan(&membershipID))

	// One open membership per user, and a second manager is refused.
	_, err = db.Exec(`
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $2)`, householdID, alice)
	assert.Error(t, err, "a user can hold only one open membership")
	_, err = db.Exec(`
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $3)`, householdID, bob, alice)
	assert.Error(t, err, "a household has one open manager")

	// An ended membership row is kept and frees the user for a new one.
	_, err = db.Exec(`
		UPDATE household_membership
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE household_membership_id = $1`, membershipID, alice)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $3)`, householdID, bob, bob)
	require.NoError(t, err, "a new manager row after the old one ended")
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM household_membership`).Scan(&count))
	assert.Equal(t, 2, count, "the ended membership row is kept")

	// SCD2 checks: valid_to and ended_by are set together.
	_, err = db.Exec(`
		UPDATE household SET valid_to = NOW() WHERE household_id = $1`, householdID)
	assert.Error(t, err, "ending a household records who ended it")
	_, err = db.Exec(`
		UPDATE household SET ended_by_leaflab_user_id = $2 WHERE household_id = $1`, householdID, alice)
	assert.Error(t, err, "an open household has no ended_by")
	_, err = db.Exec(`
		UPDATE household_membership SET ended_by_leaflab_user_id = $2
		WHERE household_membership_id = $1`, membershipID, alice)
	require.NoError(t, err, "the ended row already has valid_to, so ended_by stays valid")

	// Invitations: one open per household and invitee, outcome paired with valid_to.
	t0 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	var invitationID int64
	require.NoError(t, db.QueryRow(`
		INSERT INTO household_invitation
			(household_id, invitee_leaflab_user_id, created_by_leaflab_user_id, valid_from)
		VALUES ($1, $2, $3, $4)
		RETURNING household_invitation_id`, householdID, bob, alice, t0).Scan(&invitationID))
	_, err = db.Exec(`
		INSERT INTO household_invitation
			(household_id, invitee_leaflab_user_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3)`, householdID, bob, alice)
	assert.Error(t, err, "one open invitation per household and invitee")
	_, err = db.Exec(`
		UPDATE household_invitation SET outcome = 'accepted' WHERE household_invitation_id = $1`, invitationID)
	assert.Error(t, err, "an outcome is only recorded when the invitation ends")
	_, err = db.Exec(`
		UPDATE household_invitation
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2, outcome = 'maybe'
		WHERE household_invitation_id = $1`, invitationID, bob)
	assert.Error(t, err, "outcome is limited to accepted, declined, cancelled and dissolved")
	_, err = db.Exec(`
		UPDATE household_invitation
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2, outcome = 'accepted'
		WHERE household_invitation_id = $1`, invitationID, bob)
	require.NoError(t, err)
	var laterInvitationID int64
	require.NoError(t, db.QueryRow(`
		INSERT INTO household_invitation
			(household_id, invitee_leaflab_user_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3)
		RETURNING household_invitation_id`, householdID, bob, alice).Scan(&laterInvitationID), "a later invitation is a new row")
	assert.NotEqual(t, invitationID, laterInvitationID)

	// Down removes the household schema again.
	require.NoError(t, runner.Migrate(45))
	for _, tbl := range tables {
		assert.False(t, tableExists(t, db, tbl), "%s dropped by down migration", tbl)
	}
	require.NoError(t, runner.Migrate(latest))
	for _, tbl := range tables {
		assert.True(t, tableExists(t, db, tbl), "%s restored by up migration", tbl)
	}
}

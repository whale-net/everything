//go:build integration

// Real-Postgres coverage for the latest sensor configuration returning to a
// board after a browser flash, erased or routine, and across an ownership
// handover.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// flashReturnUser inserts a leaflab_user for an ownership handover test.
func flashReturnUser(t *testing.T, b *autoSendBoard, sub string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, b.pool.QueryRow(context.Background(),
		`INSERT INTO leaflab_user (oidc_sub) VALUES ($1) RETURNING leaflab_user_id`, sub).Scan(&id))
	return id
}

// flashReturnOwn opens an ownership period for user on b's board.
func flashReturnOwn(t *testing.T, b *autoSendBoard, userID int64) {
	t.Helper()
	_, err := b.pool.Exec(context.Background(),
		`INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, b.boardID, userID)
	require.NoError(t, err)
}

// flashReturnHandover moves ownership to newOwner and drops the outgoing
// owner's pending sensor changes, as leaflab-api's handover does.
func flashReturnHandover(t *testing.T, b *autoSendBoard, newOwner int64) {
	t.Helper()
	ctx := context.Background()
	tx, err := b.pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds
	_, err = tx.Exec(ctx, `SELECT 1 FROM board WHERE board_id = $1 FOR UPDATE`, b.boardID)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE board_owner_history SET valid_to = NOW()
		WHERE board_id = $1 AND valid_to IS NULL`, b.boardID)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`,
		b.boardID, newOwner)
	require.NoError(t, err)
	require.NoError(t, desiredstate.ClearPendingChanges(ctx, tx, b.boardID))
	require.NoError(t, tx.Commit(ctx))
}

// assertAcceptedChange checks the board's answer accepted every open change;
// accepted name changes stay open until superseded.
func assertAcceptedChange(t *testing.T, changes []configcompose.DesiredChange) {
	t.Helper()
	for _, c := range changes {
		assert.True(t, c.Accepted, "change %d was not accepted", c.ChangeID)
	}
}

func TestFlashConfigReturn_ErasedBoardGetsPendingChange(t *testing.T) {
	for _, tc := range []struct {
		name       string
		storeFirst bool // false = unsent change only
	}{
		{"unsent change", false},
		{"unaccepted config", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newAutoSendBoard(t)
			applied := b.appliedConfig()
			owner := flashReturnUser(t, b, "flash-erased-"+tc.name)
			flashReturnOwn(t, b, owner)

			if tc.storeFirst {
				b.renameWhileOffline("lux", true)
			} else {
				b.ownerRenames(0x23, "lux")
			}
			versions, sends := b.versions(), len(b.pub.sent)

			// A board erased and re-enrolled by the same owner reports no
			// config hash on reconnect.
			b.connect(nil)

			require.Len(t, b.pub.sent, sends+1)
			assert.Equal(t, []string{"lux", "b"}, sentNames(b.lastSent()))
			if tc.storeFirst {
				assert.Equal(t, versions, b.versions(), "the standing version is re-sent")
			} else {
				assert.Greater(t, b.lastSent().GetVersion(), applied.GetVersion())
			}
			b.apply(b.lastSent(), "lux", "b")
			open, err := desiredstate.OpenChanges(context.Background(), b.pool, b.boardID)
			require.NoError(t, err)
			assertAcceptedChange(t, open)
		})
	}
}

func TestFlashConfigReturn_RoutineFlashGetsPendingChange(t *testing.T) {
	for _, tc := range []struct {
		name       string
		storeFirst bool
	}{
		{"unsent change", false},
		{"unaccepted config", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newAutoSendBoard(t)
			applied := b.appliedConfig()

			if tc.storeFirst {
				b.renameWhileOffline("lux", true)
			} else {
				b.ownerRenames(0x23, "lux")
			}
			versions, sends := b.versions(), len(b.pub.sent)

			// A routine flash preserves NVS, so the board reconnects
			// reporting the older config it still holds.
			b.connect(applied)

			require.Len(t, b.pub.sent, sends+1)
			assert.Equal(t, []string{"lux", "b"}, sentNames(b.lastSent()))
			if tc.storeFirst {
				assert.Equal(t, versions, b.versions(), "the standing version is re-sent")
			} else {
				assert.Greater(t, b.lastSent().GetVersion(), applied.GetVersion())
			}
			b.apply(b.lastSent(), "lux", "b")
			open, err := desiredstate.OpenChanges(context.Background(), b.pool, b.boardID)
			require.NoError(t, err)
			assertAcceptedChange(t, open)

			// Once the board holds the acknowledged configuration, a further
			// reconnect sends nothing.
			settled := len(b.pub.sent)
			b.connect(b.lastSent())
			assert.Len(t, b.pub.sent, settled)
		})
	}
}

func TestFlashConfigReturn_RoutineFlashWithNothingPendingSendsNothing(t *testing.T) {
	b := newAutoSendBoard(t)
	applied := b.appliedConfig()
	sends := len(b.pub.sent)

	b.connect(applied)

	assert.Len(t, b.pub.sent, sends, "a board already holding the latest config is left alone")
}

func TestFlashConfigReturn_ReleasedOrReassignedDropsOldPendingState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		storeFirst bool
	}{
		{"unsent change", false},
		{"unaccepted config", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newAutoSendBoard(t)
			applied := b.appliedConfig()
			alice := flashReturnUser(t, b, "flash-old-"+tc.name)
			bob := flashReturnUser(t, b, "flash-new-"+tc.name)
			flashReturnOwn(t, b, alice)

			if tc.storeFirst {
				b.renameWhileOffline("lux", true)
			} else {
				b.ownerRenames(0x23, "lux")
			}
			flashReturnHandover(t, b, bob)
			sends := len(b.pub.sent)

			// The new owner's board reconnects reporting the preserved config.
			b.connect(applied)

			if tc.storeFirst {
				// The unaccepted standing config still carries the old change;
				// a corrective config restores what LeafLab now wants.
				require.Len(t, b.pub.sent, sends+1)
				assert.Equal(t, []string{"canopy", "b"}, sentNames(b.lastSent()),
					"the previous owner's pending change is not carried over")
				b.ack(b.lastSent().GetVersion(), true, "")
			} else {
				assert.Len(t, b.pub.sent, sends, "nothing pending goes out")
			}
			sends = len(b.pub.sent)
			b.h.ResendPendingChanges(context.Background())
			assert.Len(t, b.pub.sent, sends, "nothing stale is retried")

			// An erased reconnect still gets the latest configuration.
			b.connect(nil)
			require.Len(t, b.pub.sent, sends+1)
			assert.Equal(t, []string{"canopy", "b"}, sentNames(b.lastSent()))
		})
	}
}

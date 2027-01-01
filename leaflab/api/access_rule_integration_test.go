//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func accessRuleSeedHistory(t *testing.T, pool *pgxpool.Pool, boardID, userID int64, from time.Time, full bool) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
		VALUES ($1, $2, $3, $4) RETURNING board_owner_history_id`,
		boardID, userID, from, full).Scan(&id))
	return id
}

func accessRuleSeedShare(t *testing.T, pool *pgxpool.Pool, boardID, recipientID, historyID, creatorID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO board_share
			(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3, $4) RETURNING board_share_id`,
		boardID, recipientID, historyID, creatorID).Scan(&id))
	return id
}

func accessRuleSeedSensor(t *testing.T, pool *pgxpool.Pool, boardID int64, name string) int64 {
	t.Helper()
	typeID := membershipUpsertType(t, pool, "access-rule-sensor-type", "C")
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit) VALUES ($1, $2, $3, 'C')
		RETURNING sensor_id`, boardID, typeID, name).Scan(&id))
	return id
}

func accessRuleRetire(t *testing.T, pool *pgxpool.Pool, sensorID int64, from time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO sensor_retirement_history (sensor_id, valid_from) VALUES ($1, $2)`,
		sensorID, from)
	require.NoError(t, err)
}

func accessRuleShareValidTo(t *testing.T, pool *pgxpool.Pool, shareID int64) *time.Time {
	t.Helper()
	var validTo *time.Time
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT valid_to FROM board_share WHERE board_share_id = $1`, shareID).Scan(&validTo))
	return validTo
}

// TestAccessRule_OwnerAnswerBoardSensorRegion checks the one access rule's
// answer fields for board, sensor and region across full-history, windowed,
// non-owner and unknown callers.
func TestAccessRule_OwnerAnswerBoardSensorRegion(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "access-rule-alice")
	bob := seedLeafLabUser(t, pool, "access-rule-bob")
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	windowedBoard := seedBoard(t, pool, "access-rule-windowed")
	historyID := accessRuleSeedHistory(t, pool, windowedBoard, alice, t0, false)

	ans, err := repo.Access(ctx, alice, Thing{Kind: ThingBoard, ID: windowedBoard})
	require.NoError(t, err)
	assert.Equal(t, int64(alice), ans.UserID)
	assert.Equal(t, Thing{Kind: ThingBoard, ID: windowedBoard}, ans.Thing)
	assert.True(t, ans.MaySee)
	assert.True(t, ans.MayChange)
	assert.Equal(t, AccessChange, ans.Level)
	assert.True(t, ans.Earliest.Equal(t0))
	require.NotNil(t, ans.ReadingLimit)
	assert.True(t, ans.ReadingLimit.From.Equal(t0))
	assert.Empty(t, ans.ReadingLimit.RegionIDs)
	assert.Nil(t, ans.ReadingLimit.To)
	require.NotNil(t, ans.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: historyID}, *ans.Grant)
	for class := range allFieldClasses() {
		assert.True(t, ans.Discloses(class), class)
	}

	fullBoard := seedBoard(t, pool, "access-rule-full")
	fullHistoryID := accessRuleSeedHistory(t, pool, fullBoard, alice, t0, true)
	fullAns, err := repo.Access(ctx, alice, Thing{Kind: ThingBoard, ID: fullBoard})
	require.NoError(t, err)
	assert.True(t, fullAns.MaySee)
	assert.True(t, fullAns.MayChange)
	assert.Equal(t, AccessChange, fullAns.Level)
	assert.True(t, fullAns.Earliest.IsZero())
	assert.Nil(t, fullAns.ReadingLimit)
	require.NotNil(t, fullAns.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: fullHistoryID}, *fullAns.Grant)

	for _, caller := range []int64{bob, 0} {
		none, err := repo.Access(ctx, caller, Thing{Kind: ThingBoard, ID: windowedBoard})
		require.NoError(t, err)
		assert.False(t, none.MaySee, "caller %d", caller)
		assert.False(t, none.MayChange, "caller %d", caller)
		assert.Equal(t, AccessNone, none.Level)
		assert.Nil(t, none.Grant)
		for class := range allFieldClasses() {
			assert.False(t, none.Discloses(class), "caller %d class %s", caller, class)
		}
	}
	unknown, err := repo.Access(ctx, alice, Thing{Kind: ThingBoard, ID: 999999})
	require.NoError(t, err)
	assert.False(t, unknown.MaySee)
	assert.Equal(t, AccessNone, unknown.Level)
	assert.Nil(t, unknown.Grant)

	regionID, err := repo.CreateRegion(ctx, "Access Rule Region", nil, alice)
	require.NoError(t, err)
	regionAns, err := repo.Access(ctx, alice, Thing{Kind: ThingRegion, ID: regionID})
	require.NoError(t, err)
	assert.True(t, regionAns.MaySee)
	assert.True(t, regionAns.MayChange)
	assert.Equal(t, AccessChange, regionAns.Level)
	assert.True(t, regionAns.Earliest.IsZero())
	assert.Nil(t, regionAns.ReadingLimit)
	require.NotNil(t, regionAns.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner}, *regionAns.Grant)
	for class := range allFieldClasses() {
		assert.True(t, regionAns.Discloses(class), class)
	}
	regionNone, err := repo.Access(ctx, bob, Thing{Kind: ThingRegion, ID: regionID})
	require.NoError(t, err)
	assert.False(t, regionNone.MaySee)
	assert.Equal(t, AccessNone, regionNone.Level)
	assert.Nil(t, regionNone.Grant)

	sensorID := accessRuleSeedSensor(t, pool, windowedBoard, "access-rule-sensor")
	sensorAns, err := repo.Access(ctx, alice, Thing{Kind: ThingSensor, ID: sensorID})
	require.NoError(t, err)
	assert.Equal(t, Thing{Kind: ThingSensor, ID: sensorID}, sensorAns.Thing)
	assert.True(t, sensorAns.MaySee)
	assert.True(t, sensorAns.MayChange)
	assert.Equal(t, AccessChange, sensorAns.Level)
	assert.True(t, sensorAns.Earliest.Equal(t0))
	require.NotNil(t, sensorAns.ReadingLimit)
	assert.True(t, sensorAns.ReadingLimit.From.Equal(t0))
	require.NotNil(t, sensorAns.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: historyID}, *sensorAns.Grant)
	for class := range allFieldClasses() {
		assert.True(t, sensorAns.Discloses(class), class)
	}

	oldRetired := accessRuleSeedSensor(t, pool, windowedBoard, "access-rule-retired-before")
	accessRuleRetire(t, pool, oldRetired, t0.Add(-time.Hour))
	hidden, err := repo.Access(ctx, alice, Thing{Kind: ThingSensor, ID: oldRetired})
	require.NoError(t, err)
	assert.False(t, hidden.MaySee, "retired before the ownership window is hidden")
	assert.Equal(t, AccessNone, hidden.Level)

	duringRetired := accessRuleSeedSensor(t, pool, windowedBoard, "access-rule-retired-during")
	accessRuleRetire(t, pool, duringRetired, t0.Add(time.Hour))
	shown, err := repo.Access(ctx, alice, Thing{Kind: ThingSensor, ID: duringRetired})
	require.NoError(t, err)
	assert.True(t, shown.MaySee, "retired inside the ownership window is shown")

	sensorNone, err := repo.Access(ctx, bob, Thing{Kind: ThingSensor, ID: sensorID})
	require.NoError(t, err)
	assert.False(t, sensorNone.MaySee)
	assert.Nil(t, sensorNone.Grant)
	unknownSensor, err := repo.Access(ctx, alice, Thing{Kind: ThingSensor, ID: 999999})
	require.NoError(t, err)
	assert.False(t, unknownSensor.MaySee)
	assert.Equal(t, AccessNone, unknownSensor.Level)
}

// TestAccessRule_FriendGrantHonoured checks that an open board_share row on the
// still-open ownership period grants view-only board and sensor access with the
// friend disclosure set, and no location access.
func TestAccessRule_FriendGrantHonoured(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "access-friend-alice")
	bob := seedLeafLabUser(t, pool, "access-friend-bob")
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	board := seedBoard(t, pool, "access-friend-board")
	historyID := accessRuleSeedHistory(t, pool, board, alice, t0, true)
	shareID := accessRuleSeedShare(t, pool, board, bob, historyID, alice)
	sensorID := accessRuleSeedSensor(t, pool, board, "access-friend-sensor")
	regionID, err := repo.CreateRegion(ctx, "Access Friend Region", nil, alice)
	require.NoError(t, err)

	assert.Equal(t, GrantKind("friend"), GrantFriend)

	bobBoard, err := repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	assert.True(t, bobBoard.MaySee)
	assert.False(t, bobBoard.MayChange)
	assert.Equal(t, AccessView, bobBoard.Level)
	require.NotNil(t, bobBoard.Grant)
	assert.Equal(t, GrantRef{Kind: GrantFriend, ID: shareID}, *bobBoard.Grant)
	for class := range friendFieldClasses() {
		assert.True(t, bobBoard.Discloses(class), class)
	}
	for class := range allFieldClasses() {
		if !friendFieldClasses()[class] {
			assert.False(t, bobBoard.Discloses(class), class)
		}
	}

	bobSensor, err := repo.Access(ctx, bob, Thing{Kind: ThingSensor, ID: sensorID})
	require.NoError(t, err)
	assert.True(t, bobSensor.MaySee)
	assert.False(t, bobSensor.MayChange)
	assert.Equal(t, AccessView, bobSensor.Level)

	bobRegion, err := repo.Access(ctx, bob, Thing{Kind: ThingRegion, ID: regionID})
	require.NoError(t, err)
	assert.False(t, bobRegion.MaySee)

	boards, err := repo.ListVisibleBoards(ctx, bob)
	require.NoError(t, err)
	require.Contains(t, boards, board)
	assert.True(t, boards[board].Shared)
	assert.Equal(t, AccessView, boards[board].AccessLevel)
	regions, err := repo.ListVisibleRegions(ctx, bob)
	require.NoError(t, err)
	assert.Empty(t, regions)

	aliceBoard, err := repo.Access(ctx, alice, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	require.NotNil(t, aliceBoard.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: historyID}, *aliceBoard.Grant,
		"the owner answer still names the ownership grant, not the share")
	assert.Nil(t, accessRuleShareValidTo(t, pool, shareID), "the share row stays open")
}

// TestAccessRule_OwnershipChangeEndsShares checks release, clear and reassign
// end the board's open shares, keep the ended rows and never revive them.
func TestAccessRule_OwnershipChangeEndsShares(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "access-shares-alice")
	bob := seedLeafLabUser(t, pool, "access-shares-bob")
	carol := seedLeafLabUser(t, pool, "access-shares-carol")
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	seedOwnedShared := func(device string) (boardID, historyID, shareID int64) {
		boardID = seedBoard(t, pool, device)
		historyID = accessRuleSeedHistory(t, pool, boardID, alice, t0, true)
		shareID = accessRuleSeedShare(t, pool, boardID, bob, historyID, alice)
		return boardID, historyID, shareID
	}
	assertShareEnded := func(shareID int64, msg string) *time.Time {
		validTo := accessRuleShareValidTo(t, pool, shareID)
		require.NotNil(t, validTo, msg)
		var count int
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT count(*) FROM board_share WHERE board_share_id = $1`, shareID).Scan(&count))
		assert.Equal(t, 1, count, "ended share row is kept")
		return validTo
	}

	// Release ends the open share. Re-owning later keeps it ended.
	releasedBoard, _, releasedShare := seedOwnedShared("access-shares-release")
	require.NoError(t, repo.ReleaseBoard(ctx, releasedBoard, alice))
	firstEndedAt := assertShareEnded(releasedShare, "release ends open shares")
	assert.False(t, func() bool {
		ans, err := repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: releasedBoard})
		require.NoError(t, err)
		return ans.MaySee
	}(), "recipient sees nothing after release")

	var newHistoryID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
		VALUES ($1, $2, $3, FALSE) RETURNING board_owner_history_id`,
		releasedBoard, alice, *firstEndedAt).Scan(&newHistoryID))
	reopened, err := repo.Access(ctx, alice, Thing{Kind: ThingBoard, ID: releasedBoard})
	require.NoError(t, err)
	assert.True(t, reopened.MaySee)
	assert.True(t, reopened.Earliest.Equal(*firstEndedAt))
	require.NotNil(t, reopened.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: newHistoryID}, *reopened.Grant)
	bobAfterRelease, err := repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: releasedBoard})
	require.NoError(t, err)
	assert.False(t, bobAfterRelease.MaySee)
	assert.Equal(t, *firstEndedAt, *assertShareEnded(releasedShare, "old share stays ended after re-owning"))

	closeAgain := firstEndedAt.Add(72 * time.Hour)
	_, err = pool.Exec(ctx, `UPDATE board_owner_history SET valid_to = $2
		WHERE board_owner_history_id = $1`, newHistoryID, closeAgain)
	require.NoError(t, err)
	assert.Equal(t, *firstEndedAt, *assertShareEnded(releasedShare,
		"closing a later ownership period leaves the ended share unchanged"))

	// Clear ends the open share and opens no ownership.
	clearedBoard, _, clearedShare := seedOwnedShared("access-shares-clear")
	require.NoError(t, repo.ClearBoardOwner(ctx, clearedBoard))
	assertShareEnded(clearedShare, "clear ends open shares")
	for _, caller := range []int64{alice, bob} {
		ans, err := repo.Access(ctx, caller, Thing{Kind: ThingBoard, ID: clearedBoard})
		require.NoError(t, err)
		assert.False(t, ans.MaySee, "caller %d", caller)
		assert.Equal(t, AccessNone, ans.Level)
		assert.Nil(t, ans.Grant)
	}

	// Reassign ends the old owner's open share; the new owner starts clean.
	reassignedBoard, oldHistoryID, reassignedShare := seedOwnedShared("access-shares-reassign")
	require.NoError(t, repo.ReassignBoardOwner(ctx, reassignedBoard, carol))
	assertShareEnded(reassignedShare, "reassign ends open shares")

	var carolHistoryID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT board_owner_history_id FROM board_owner_history
		WHERE board_id = $1 AND valid_to IS NULL`, reassignedBoard).Scan(&carolHistoryID))
	carolAns, err := repo.Access(ctx, carol, Thing{Kind: ThingBoard, ID: reassignedBoard})
	require.NoError(t, err)
	assert.True(t, carolAns.MaySee)
	assert.True(t, carolAns.MayChange)
	assert.Equal(t, AccessChange, carolAns.Level)
	require.NotNil(t, carolAns.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: carolHistoryID}, *carolAns.Grant)
	assert.NotEqual(t, oldHistoryID, carolHistoryID)

	for _, caller := range []int64{alice, bob} {
		ans, err := repo.Access(ctx, caller, Thing{Kind: ThingBoard, ID: reassignedBoard})
		require.NoError(t, err)
		assert.False(t, ans.MaySee, "caller %d", caller)
	}
}

// TestAccessRule_FriendShareEndsAndOwnershipChangeRevokesAccess checks that an
// ended share and an ended ownership period both stop granting friend access.
func TestAccessRule_FriendShareEndsAndOwnershipChangeRevokesAccess(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "friend-end-alice")
	bob := seedLeafLabUser(t, pool, "friend-end-bob")
	carol := seedLeafLabUser(t, pool, "friend-end-carol")
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	board := seedBoard(t, pool, "friend-end-board")
	historyID := accessRuleSeedHistory(t, pool, board, alice, t0, true)
	shareID := accessRuleSeedShare(t, pool, board, bob, historyID, alice)

	ans, err := repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	assert.True(t, ans.MaySee)

	_, err = pool.Exec(ctx, `UPDATE board_share SET valid_to = NOW() WHERE board_share_id = $1`, shareID)
	require.NoError(t, err)
	ans, err = repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	assert.False(t, ans.MaySee, "an ended share grants nothing")
	visible, err := repo.ListVisibleBoards(ctx, bob)
	require.NoError(t, err)
	assert.Empty(t, visible)

	// A second open share under an ownership period that then closes must also
	// stop granting access, even though the share row itself is still open.
	second := seedBoard(t, pool, "friend-end-ownership")
	secondHistory := accessRuleSeedHistory(t, pool, second, alice, t0, true)
	accessRuleSeedShare(t, pool, second, bob, secondHistory, alice)
	ans, err = repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: second})
	require.NoError(t, err)
	assert.True(t, ans.MaySee)

	_, err = pool.Exec(ctx, `UPDATE board_owner_history SET valid_to = NOW() WHERE board_owner_history_id = $1`, secondHistory)
	require.NoError(t, err)
	accessRuleSeedHistory(t, pool, second, carol, time.Now(), true)
	ans, err = repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: second})
	require.NoError(t, err)
	assert.False(t, ans.MaySee, "a share under a closed ownership period is not honoured")
	ans, err = repo.Access(ctx, carol, Thing{Kind: ThingBoard, ID: second})
	require.NoError(t, err)
	assert.True(t, ans.MaySee)
	assert.Equal(t, AccessChange, ans.Level)
}

// TestAccessRule_FriendShareHistoryWindowAndRetiredSensors checks the friend
// answer uses the owner's history window (full_history respected) and hides
// only sensors retired before that window.
func TestAccessRule_FriendShareHistoryWindowAndRetiredSensors(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "friend-window-alice")
	bob := seedLeafLabUser(t, pool, "friend-window-bob")
	_, err := pool.Exec(ctx, `UPDATE leaflab_user SET display_name = 'Alice Display' WHERE leaflab_user_id = $1`, alice)
	require.NoError(t, err)
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	board := seedBoard(t, pool, "friend-window-board")
	historyID := accessRuleSeedHistory(t, pool, board, alice, t0, false)
	accessRuleSeedShare(t, pool, board, bob, historyID, alice)

	oldSensor := accessRuleSeedSensor(t, pool, board, "friend-window-old")
	accessRuleRetire(t, pool, oldSensor, t0.Add(-time.Hour))
	duringSensor := accessRuleSeedSensor(t, pool, board, "friend-window-during")
	accessRuleRetire(t, pool, duringSensor, t0.Add(time.Hour))

	boardAns, err := repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	assert.True(t, boardAns.MaySee)
	assert.False(t, boardAns.MayChange)
	assert.Equal(t, AccessView, boardAns.Level)
	assert.Equal(t, "Alice Display", boardAns.OwnerDisplayName)
	assert.True(t, boardAns.Earliest.Equal(t0))
	require.NotNil(t, boardAns.ReadingLimit)
	assert.True(t, boardAns.ReadingLimit.From.Equal(t0))

	oldAns, err := repo.Access(ctx, bob, Thing{Kind: ThingSensor, ID: oldSensor})
	require.NoError(t, err)
	assert.False(t, oldAns.MaySee, "a sensor retired before the window is hidden")
	duringAns, err := repo.Access(ctx, bob, Thing{Kind: ThingSensor, ID: duringSensor})
	require.NoError(t, err)
	assert.True(t, duringAns.MaySee, "a sensor retired inside the window is visible")
	assert.Equal(t, AccessView, duringAns.Level)

	visible, err := repo.ListVisibleBoards(ctx, bob)
	require.NoError(t, err)
	require.Contains(t, visible, board)
	assert.True(t, visible[board].Shared)
	assert.Equal(t, "Alice Display", visible[board].OwnerDisplayName)
	assert.True(t, visible[board].HistoryFrom.Equal(t0))

	hidden, err := repo.HiddenSensorIDs(ctx, bob)
	require.NoError(t, err)
	assert.True(t, hidden[oldSensor])
	assert.False(t, hidden[duringSensor])

	// full_history keeps the owner's whole history visible to the friend too.
	fullBoard := seedBoard(t, pool, "friend-window-full")
	fullHistory := accessRuleSeedHistory(t, pool, fullBoard, alice, t0, true)
	accessRuleSeedShare(t, pool, fullBoard, bob, fullHistory, alice)
	fullAns, err := repo.Access(ctx, bob, Thing{Kind: ThingBoard, ID: fullBoard})
	require.NoError(t, err)
	assert.True(t, fullAns.MaySee)
	assert.True(t, fullAns.Earliest.IsZero())
	assert.Nil(t, fullAns.ReadingLimit)
	fullVisible, err := repo.ListVisibleBoards(ctx, bob)
	require.NoError(t, err)
	assert.True(t, fullVisible[fullBoard].HistoryFrom.IsZero())
}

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

// visIntegrationT0 is the base instant for the ownership and retirement
// fixtures below; each phase is a fixed offset from it.
var visIntegrationT0 = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

// visIntegrationOwn inserts a board_owner_history row with an explicit
// valid_from. to is nil for an open row, or a time.Time for a closed one.
func visIntegrationOwn(t *testing.T, pool *pgxpool.Pool, boardID, userID int64, from time.Time, to any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, valid_to)
		VALUES ($1, $2, $3, $4)`, boardID, userID, from, to)
	require.NoError(t, err)
}

// visIntegrationFullHistory marks the board's open ownership as full-history,
// as migration 040 does for a board already owned at upgrade.
func visIntegrationFullHistory(t *testing.T, pool *pgxpool.Pool, boardID int64) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`UPDATE board_owner_history SET full_history = TRUE WHERE board_id = $1 AND valid_to IS NULL`, boardID)
	require.NoError(t, err)
}

// visIntegrationSensor inserts a sensor on boardID and returns its id.
func visIntegrationSensor(t *testing.T, pool *pgxpool.Pool, boardID int64, name string) int64 {
	t.Helper()
	typeID := membershipUpsertType(t, pool, "vis-integration-type", "C")
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit) VALUES ($1, $2, $3, 'C')
		RETURNING sensor_id`, boardID, typeID, name).Scan(&id)
	require.NoError(t, err)
	return id
}

// visIntegrationRetire inserts a sensor_retirement_history row.
func visIntegrationRetire(t *testing.T, pool *pgxpool.Pool, sensorID int64, from time.Time, to any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO sensor_retirement_history (sensor_id, valid_from, valid_to) VALUES ($1, $2, $3)`,
		sensorID, from, to)
	require.NoError(t, err)
}

func TestListVisibleBoards_HistoryWindowPerOwnership(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "vis-alice")
	bob := seedLeafLabUser(t, pool, "vis-bob")

	// Full history: already owned by alice at upgrade, no earlier record.
	fullBoard := seedBoard(t, pool, "vis-full")
	visIntegrationOwn(t, pool, fullBoard, alice, visIntegrationT0, nil)
	visIntegrationFullHistory(t, pool, fullBoard)

	// Alice takes over from bob: window starts at her valid_from.
	handoverBoard := seedBoard(t, pool, "vis-handover")
	visIntegrationOwn(t, pool, handoverBoard, bob, visIntegrationT0, visIntegrationT0.Add(24*time.Hour))
	aliceStart := visIntegrationT0.Add(48 * time.Hour)
	visIntegrationOwn(t, pool, handoverBoard, alice, aliceStart, nil)

	// Same user before and after: an earlier record of her own still voids full history.
	sameUserBoard := seedBoard(t, pool, "vis-same-user")
	visIntegrationOwn(t, pool, sameUserBoard, alice, visIntegrationT0, visIntegrationT0.Add(24*time.Hour))
	reopened := visIntegrationT0.Add(72 * time.Hour)
	visIntegrationOwn(t, pool, sameUserBoard, alice, reopened, nil)

	got, err := repo.ListVisibleBoards(ctx, alice)
	require.NoError(t, err)
	require.Len(t, got, 3)

	assert.True(t, got[fullBoard].HistoryFrom.IsZero(), "full_history owner keeps the full history")
	assert.True(t, got[handoverBoard].HistoryFrom.Equal(aliceStart))
	assert.True(t, got[sameUserBoard].HistoryFrom.Equal(reopened))
	assert.Equal(t, "vis-handover", got[handoverBoard].DeviceID)

	bobsView, err := repo.ListVisibleBoards(ctx, bob)
	require.NoError(t, err)
	assert.Empty(t, bobsView, "bob's ownership of the handover board closed")

	none, err := repo.ListVisibleBoards(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, none, "userID 0 sees nothing")
}

func TestListVisibleRegions_ForeignAncestorsTrimmed(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "vis-region-alice")
	bob := seedLeafLabUser(t, pool, "vis-region-bob")

	mine, err := repo.CreateRegion(ctx, "Vis Mine", nil, alice)
	require.NoError(t, err)
	theirs, err := repo.CreateRegion(ctx, "Vis Theirs", &mine, bob)
	require.NoError(t, err)
	lower, err := repo.CreateRegion(ctx, "Vis Mine Low", &theirs, alice)
	require.NoError(t, err)
	child, err := repo.CreateRegion(ctx, "Vis Child", &mine, alice)
	require.NoError(t, err)

	got, err := repo.ListVisibleRegions(ctx, alice)
	require.NoError(t, err)
	require.Len(t, got, 3, "bob's region is not visible to alice")
	assert.NotContains(t, got, theirs)

	assert.Nil(t, got[mine].ParentID)
	assert.Equal(t, "Vis Mine", got[mine].Path)

	assert.Nil(t, got[lower].ParentID, "a parent owned by bob reads as top level")
	assert.Equal(t, []int64{lower}, got[lower].PathIDs)
	assert.Equal(t, "Vis Mine Low", got[lower].Path)

	require.NotNil(t, got[child].ParentID)
	assert.Equal(t, mine, *got[child].ParentID)
	assert.Equal(t, "Vis Mine / Vis Child", got[child].Path)

	bobsView, err := repo.ListVisibleRegions(ctx, bob)
	require.NoError(t, err)
	require.Contains(t, bobsView, theirs)
	assert.Nil(t, bobsView[theirs].ParentID, "alice's parent is invisible to bob")
	assert.Equal(t, "Vis Theirs", bobsView[theirs].Path)
}

func TestHiddenSensorIDs_RetiredBeforeOwnershipOnly(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "vis-hidden-alice")
	bob := seedLeafLabUser(t, pool, "vis-hidden-bob")

	board := seedBoard(t, pool, "vis-hidden-board")
	aliceFrom := visIntegrationT0.Add(10 * 24 * time.Hour)
	visIntegrationOwn(t, pool, board, alice, aliceFrom, nil)

	// Retired before alice's ownership and still retired: hidden.
	oldRetired := visIntegrationSensor(t, pool, board, "old-retired")
	visIntegrationRetire(t, pool, oldRetired, visIntegrationT0, nil)

	// Retired during alice's ownership: shown.
	duringRetired := visIntegrationSensor(t, pool, board, "during-retired")
	visIntegrationRetire(t, pool, duringRetired, aliceFrom.Add(time.Hour), nil)

	// Retired before, then added back and closed: shown.
	readded := visIntegrationSensor(t, pool, board, "readded")
	visIntegrationRetire(t, pool, readded, visIntegrationT0, visIntegrationT0.Add(24*time.Hour))

	// A full-history owner keeps every retirement visible.
	fullBoard := seedBoard(t, pool, "vis-hidden-full")
	visIntegrationOwn(t, pool, fullBoard, alice, visIntegrationT0, nil)
	visIntegrationFullHistory(t, pool, fullBoard)
	fullOld := visIntegrationSensor(t, pool, fullBoard, "full-old-retired")
	visIntegrationRetire(t, pool, fullOld, visIntegrationT0, nil)

	hidden, err := repo.HiddenSensorIDs(ctx, alice)
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{oldRetired: true}, hidden)

	bobsHidden, err := repo.HiddenSensorIDs(ctx, bob)
	require.NoError(t, err)
	assert.Empty(t, bobsHidden)

	zero, err := repo.HiddenSensorIDs(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, zero)
}

func TestReassignBoardOwner_ClearsBoardName(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	alice := seedLeafLabUser(t, pool, "vis-rename-alice")
	bob := seedLeafLabUser(t, pool, "vis-rename-bob")

	board := seedBoard(t, pool, "vis-rename-board")
	visIntegrationOwn(t, pool, board, alice, visIntegrationT0, nil)
	_, err := pool.Exec(ctx, `UPDATE board SET name = 'alice label' WHERE board_id = $1`, board)
	require.NoError(t, err)

	require.NoError(t, repo.ReassignBoardOwner(ctx, board, bob))

	var name *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id = $1`, board).Scan(&name))
	assert.Nil(t, name, "the new owner must not see the previous owner's label")

	bobsView, err := repo.ListVisibleBoards(ctx, bob)
	require.NoError(t, err)
	assert.Contains(t, bobsView, board)
}

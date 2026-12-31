package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// visibilityTestOwnedSince is the start of the history window used below.
var visibilityTestOwnedSince = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func TestVisibleBoard_SeesAndClampRespectHistoryWindow(t *testing.T) {
	v := VisibleBoard{BoardID: 1, HistoryFrom: visibilityTestOwnedSince}
	before := visibilityTestOwnedSince.Add(-time.Hour)
	after := visibilityTestOwnedSince.Add(time.Hour)

	assert.False(t, v.Sees(before))
	assert.True(t, v.Sees(visibilityTestOwnedSince), "a read at the window start is inside it")
	assert.True(t, v.Sees(after))

	assert.Equal(t, visibilityTestOwnedSince, v.Clamp(before))
	assert.Equal(t, after, v.Clamp(after))
}

func TestVisibleBoard_ClampPeriodDropsPeriodsEndedBeforeWindow(t *testing.T) {
	v := VisibleBoard{BoardID: 1, HistoryFrom: visibilityTestOwnedSince}
	from := visibilityTestOwnedSince.Add(-3 * time.Hour)
	endedBefore := visibilityTestOwnedSince.Add(-time.Hour)
	endedAtStart := visibilityTestOwnedSince

	_, ok := v.ClampPeriod(from, &endedBefore)
	assert.False(t, ok, "a period that ended before the window is dropped")

	_, ok = v.ClampPeriod(from, &endedAtStart)
	assert.False(t, ok, "a period that ended exactly at the window start is dropped")

	got, ok := v.ClampPeriod(from, nil)
	require.True(t, ok, "an open period is kept")
	assert.Equal(t, visibilityTestOwnedSince, got, "an open period starts at the window start")
}

func TestVisibleBoard_ZeroHistoryFromIsFullHistory(t *testing.T) {
	v := VisibleBoard{BoardID: 1}
	ancient := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.True(t, v.Sees(ancient))
	assert.Equal(t, ancient, v.Clamp(ancient))

	got, ok := v.ClampPeriod(ancient, &ancient)
	require.True(t, ok)
	assert.Equal(t, ancient, got)
}

// A owned, B (someone else's) under A, C owned under B: C's parent is not
// the caller's, so C is top level and its path does not name A or B.
func TestBuildVisibleRegions_ForeignParentTrimsPath(t *testing.T) {
	idA, idC := int64(10), int64(30)
	idB := int64(20)
	rows := []ownedRegionRow{
		{RegionID: idA, Name: "Shed"},
		{RegionID: idC, Name: "Bench", ParentID: &idB},
	}
	got := buildVisibleRegions(rows)

	require.Contains(t, got, idC)
	assert.Nil(t, got[idC].ParentID, "a foreign parent reads as top level")
	assert.Equal(t, []int64{idC}, got[idC].PathIDs)
	assert.Equal(t, "Bench", got[idC].Path)
	assert.NotContains(t, got[idC].Path, "Shed")
}

func TestBuildVisibleRegions_OwnedAncestorsFormPath(t *testing.T) {
	root, mid, leaf := int64(1), int64(2), int64(3)
	rows := []ownedRegionRow{
		{RegionID: root, Name: "Garden", OwnerDisplayName: "Alex"},
		{RegionID: mid, Name: "Bed", ParentID: &root},
		{RegionID: leaf, Name: "Row 1", ParentID: &mid},
	}
	got := buildVisibleRegions(rows)

	assert.Equal(t, []int64{root, mid, leaf}, got[leaf].PathIDs)
	assert.Equal(t, "Garden / Bed / Row 1", got[leaf].Path)
	require.NotNil(t, got[leaf].ParentID)
	assert.Equal(t, mid, *got[leaf].ParentID)
	assert.Equal(t, "Alex", got[root].OwnerDisplayName)
	assert.Nil(t, got[root].ParentID)
}

// The server helpers answer invisible, unknown and hidden sensors with one
// NotFound message, and never reveal which of the three it was.
func TestVisibleSensor_InvisibleAndHiddenLookLikeUnknown(t *testing.T) {
	repo := newFakeRepository()
	repo.users["alice-sub"] = 1
	repo.owners[100] = 1 // alice's board
	repo.owners[200] = 2 // bob's board
	repo.devices["dev-alice"] = 100
	repo.sensorBoards[500] = 100 // visible
	repo.sensorBoards[501] = 100 // hidden: retired before alice's ownership
	repo.hiddenSensors[501] = true
	repo.sensorBoards[502] = 200 // another owner's sensor
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	ctx := claimsCtx("alice-sub")

	v, err := srv.visibleSensor(ctx, 500)
	require.NoError(t, err)
	assert.Equal(t, int64(100), v.BoardID)
	assert.Equal(t, "dev-alice", v.DeviceID)

	// The message names only the id the caller asked for, so the three
	// refusals differ solely in that id.
	for _, id := range []int64{501, 502, 999} {
		_, err := srv.visibleSensor(ctx, id)
		assert.Equal(t, codes.NotFound, status.Code(err), "sensor %d", id)
		assert.Equal(t, fmt.Sprintf("sensor %d not found", id), status.Convert(err).Message())
	}
}

func TestVisibleBoardAndRegion_NotOwnedIsNotFound(t *testing.T) {
	repo := newFakeRepository()
	repo.users["alice-sub"] = 1
	repo.owners[200] = 2
	repo.regions[7] = RegionIdentity{RegionID: 7, Name: "Bob's", OwnerLeaflabUserID: ptrInt64ForVisibility(2)}
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	ctx := claimsCtx("alice-sub")

	_, err := srv.visibleBoard(ctx, 200)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "board 200 not found", status.Convert(err).Message())

	_, err = srv.visibleRegion(ctx, 7)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "region 7 not found", status.Convert(err).Message())
}

func TestVisibleBoard_NoLeafLabUserSeesNothing(t *testing.T) {
	repo := newFakeRepository()
	repo.owners[100] = 1
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.visibleBoard(claimsCtx("stranger-sub"), 100)
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func ptrInt64ForVisibility(v int64) *int64 { return &v }

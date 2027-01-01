package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAccessResolver_BoardAnswerFields(t *testing.T) {
	from := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	res := &accessResolver{
		userID: 7,
		boards: map[int64]boardGrant{
			10: {historyID: 101, from: from, full: false, deviceID: "dev-10"},
			11: {historyID: 111, from: from, full: true, deviceID: "dev-11"},
		},
	}

	windowed := res.boardAnswer(Thing{Kind: ThingBoard, ID: 10})
	assert.Equal(t, int64(7), windowed.UserID)
	assert.Equal(t, Thing{Kind: ThingBoard, ID: 10}, windowed.Thing)
	assert.True(t, windowed.MaySee)
	assert.True(t, windowed.MayChange)
	assert.Equal(t, AccessChange, windowed.Level)
	assert.True(t, windowed.Earliest.Equal(from))
	require.NotNil(t, windowed.ReadingLimit)
	assert.True(t, windowed.ReadingLimit.From.Equal(from))
	assert.Empty(t, windowed.ReadingLimit.RegionIDs)
	assert.Nil(t, windowed.ReadingLimit.To)
	require.NotNil(t, windowed.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: 101}, *windowed.Grant)
	for class := range allFieldClasses() {
		assert.True(t, windowed.Discloses(class), class)
	}

	full := res.boardAnswer(Thing{Kind: ThingBoard, ID: 11})
	assert.True(t, full.MaySee)
	assert.True(t, full.MayChange)
	assert.Equal(t, AccessChange, full.Level)
	assert.True(t, full.Earliest.IsZero(), "a full-history owner has no earliest date")
	assert.Nil(t, full.ReadingLimit, "a full-history owner has no reading limit")
	require.NotNil(t, full.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner, ID: 111}, *full.Grant)

	none := res.boardAnswer(Thing{Kind: ThingBoard, ID: 99})
	assert.False(t, none.MaySee)
	assert.False(t, none.MayChange)
	assert.Equal(t, AccessNone, none.Level)
	assert.Nil(t, none.Grant)
	assert.Nil(t, none.ReadingLimit)
	assert.True(t, none.Earliest.IsZero())
	for class := range allFieldClasses() {
		assert.False(t, none.Discloses(class), class)
	}
}

func TestAccessResolver_RegionAnswerUsesOwnerGrantWithoutRowID(t *testing.T) {
	res := &accessResolver{
		userID:  7,
		regions: map[int64]regionGrant{20: {name: "garden"}},
	}

	ans := res.regionAnswer(Thing{Kind: ThingRegion, ID: 20})
	assert.Equal(t, int64(7), ans.UserID)
	assert.True(t, ans.MaySee)
	assert.True(t, ans.MayChange)
	assert.Equal(t, AccessChange, ans.Level)
	assert.True(t, ans.Earliest.IsZero())
	assert.Nil(t, ans.ReadingLimit)
	require.NotNil(t, ans.Grant)
	assert.Equal(t, GrantRef{Kind: GrantOwner}, *ans.Grant, "a region ownership has no grant row id")
	for class := range allFieldClasses() {
		assert.True(t, ans.Discloses(class), class)
	}

	none := res.regionAnswer(Thing{Kind: ThingRegion, ID: 21})
	assert.False(t, none.MaySee)
	assert.Equal(t, AccessNone, none.Level)
	assert.Nil(t, none.Grant)
}

func TestAccessAnswer_DisclosesRequiresMaySeeAndClass(t *testing.T) {
	all := allFieldClasses()
	assert.False(t, AccessAnswer{Disclose: all}.Discloses(FieldBoardName),
		"a hidden answer discloses nothing even if classes are present")

	ans := AccessAnswer{MaySee: true, Disclose: map[FieldClass]bool{FieldBoardName: true}}
	assert.True(t, ans.Discloses(FieldBoardName))
	assert.False(t, ans.Discloses(FieldOwnerContact))
}

func TestSensorHiddenBy_EarliestWindow(t *testing.T) {
	from := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	assert.False(t, sensorHiddenBy(AccessAnswer{}, from), "zero earliest is full history")
	assert.True(t, sensorHiddenBy(AccessAnswer{Earliest: from}, from.Add(-time.Nanosecond)))
	assert.False(t, sensorHiddenBy(AccessAnswer{Earliest: from}, from))
	assert.False(t, sensorHiddenBy(AccessAnswer{Earliest: from}, from.Add(time.Hour)))
}

func TestGrantKind_FriendIsADistinctKind(t *testing.T) {
	assert.Equal(t, GrantKind("friend"), GrantFriend)
	assert.NotEqual(t, GrantOwner, GrantFriend)
}

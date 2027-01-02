package main

// M17-06 Testing: the board change log reads -- ListBoardChanges, the board's
// last_change and recent_changes -- are shown to the owner and household
// members only, newest first, keyed by the caller's history window and hidden
// sensors, by display name only.

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

const (
	boardLogOwnerSub     = "log-owner"
	boardLogFriendSub    = "log-friend"
	boardLogHouseholdSub = "log-household"
	boardLogStrangerSub  = "log-stranger"
)

// boardLogShareRepo adds shared-board visibility on top of fakeRepository:
// the friend sees board 100 as a friend grant, the household member as a
// household grant.
type boardLogShareRepo struct {
	*fakeRepository
	shared map[int64]map[int64]VisibleBoard
}

func (r *boardLogShareRepo) ListVisibleBoards(ctx context.Context, userID int64) (map[int64]VisibleBoard, error) {
	out, err := r.fakeRepository.ListVisibleBoards(ctx, userID)
	if err != nil {
		return nil, err
	}
	for id, v := range r.shared[userID] {
		out[id] = v
	}
	return out, nil
}

// boardLogSeedChanges appends three changes to board 100, oldest first (a
// rename, a sensor poll interval, and a board placement made with an API key)
// plus one change on board 200 that belongs to another board.
func boardLogSeedChanges(repo *fakeRepository) {
	credentialID := uuid.New()
	at := boardLogNow.Add(-time.Hour)
	repo.boardChanges = append(repo.boardChanges,
		boardChangeRecord{
			BoardChangeLogID: 1, BoardID: 100, ChangedAt: at,
			ActorUserID: 1, ActorDisplayName: "Alice",
			ChangeKind: boardChangeKindRename, Summary: `named board "log-board"`,
			NewValue: json.RawMessage(`{"name":"log-board"}`),
		},
		boardChangeRecord{
			BoardChangeLogID: 2, BoardID: 100, ChangedAt: at.Add(time.Minute),
			ActorUserID: 1, ActorDisplayName: "Alice",
			ChangeKind: boardChangeKindSensorPoll, SensorID: boardLogInt64Ptr(10), SensorName: "old-name",
			Summary:       `set sensor "old-name" poll interval to 5000 ms`,
			PreviousValue: json.RawMessage(`{"poll_interval_ms":0}`),
			NewValue:      json.RawMessage(`{"poll_interval_ms":5000}`),
		},
		boardChangeRecord{
			BoardChangeLogID: 3, BoardID: 100, ChangedAt: at.Add(2 * time.Minute),
			ActorUserID: 1, ActorDisplayName: "Alice", CredentialID: &credentialID,
			ChangeKind: boardChangeKindBoardPlacement, Summary: "placed the board in location 10",
			PreviousValue: json.RawMessage(`{"region_id":null}`),
			NewValue:      json.RawMessage(`{"region_id":10}`),
		},
		boardChangeRecord{
			BoardChangeLogID: 4, BoardID: 200, ChangedAt: at.Add(3 * time.Minute),
			ActorUserID: 1, ActorDisplayName: "Alice",
			ChangeKind: boardChangeKindRename, Summary: `named board "other-board"`,
			NewValue: json.RawMessage(`{"name":"other-board"}`),
		},
	)
}

// boardLogReadsRepo: user 1 owns board 100 ("log-dev"), user 2 is a friend
// grant on it, user 3 a household grant, user 4 unrelated.
func boardLogReadsRepo() *boardLogShareRepo {
	repo := &boardLogShareRepo{
		fakeRepository: newFakeRepository(),
		shared: map[int64]map[int64]VisibleBoard{
			2: {100: {BoardID: 100, DeviceID: "log-dev", Shared: true, AccessLevel: AccessView}},
			3: {100: {BoardID: 100, DeviceID: "log-dev", Shared: true, Household: true, AccessLevel: AccessView}},
		},
	}
	repo.users[boardLogOwnerSub] = 1
	repo.users[boardLogFriendSub] = 2
	repo.users[boardLogHouseholdSub] = 3
	repo.users[boardLogStrangerSub] = 4
	repo.owners[100] = 1
	repo.devices["log-dev"] = 100
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "log-dev", BoardName: strPtr("log-board")}
	repo.inventory[100] = []configcompose.InventorySensor{
		boardLogSensor(10, "old-name", 0x23, firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE),
	}
	repo.sensorDetails[100] = []SensorDetailRow{{SensorID: 10, SensorName: "old-name"}}
	repo.boardsWithState = []BoardWithReadingRow{
		{BoardID: 100, DeviceID: "log-dev", BoardName: strPtr("log-board"), Owner: &OwnerRow{LeafLabUserID: 1}},
	}
	boardLogSeedChanges(repo.fakeRepository)
	return repo
}

func newBoardLogReadsServer(repo *boardLogShareRepo) *LeafLabAPIServer {
	return NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
}

// TestBoardChangeLog_ListBoardChangesOwnerSeesNewestFirst: the owner reads
// their board's changes newest first, with the actor by display name, whether
// an API key made it, and the recorded values; limit and unknown board are
// answered as documented.
func TestBoardChangeLog_ListBoardChangesOwnerSeesNewestFirst(t *testing.T) {
	srv := newBoardLogReadsServer(boardLogReadsRepo())
	ctx := claimsCtx(boardLogOwnerSub)

	resp, err := srv.ListBoardChanges(ctx, &pb.ListBoardChangesRequest{BoardId: 100})
	require.NoError(t, err)
	require.Len(t, resp.Changes, 3, "only board 100's changes")

	newest := resp.Changes[0]
	assert.Equal(t, int64(3), newest.GetBoardChangeLogId())
	assert.Equal(t, boardChangeKindBoardPlacement, newest.GetChangeKind())
	assert.Equal(t, "Alice", newest.GetActorDisplayName())
	assert.True(t, newest.GetByApiKey())
	assert.Equal(t, boardLogNow.Add(-58*time.Minute), newest.GetChangedAt().AsTime())
	assert.Equal(t, "placed the board in location 10", newest.GetSummary())
	assert.Equal(t, `{"region_id":null}`, newest.GetPreviousValue())
	assert.Equal(t, `{"region_id":10}`, newest.GetNewValue())

	middle := resp.Changes[1]
	assert.Equal(t, int64(2), middle.GetBoardChangeLogId())
	assert.Equal(t, boardChangeKindSensorPoll, middle.GetChangeKind())
	assert.Equal(t, int64(10), middle.GetSensorId())
	assert.Equal(t, "old-name", middle.GetSensorName())
	assert.False(t, middle.GetByApiKey())

	assert.Equal(t, int64(1), resp.Changes[2].GetBoardChangeLogId())
	assert.Equal(t, boardChangeKindRename, resp.Changes[2].GetChangeKind())
	assert.Empty(t, resp.Changes[2].GetPreviousValue())
	assert.Equal(t, `{"name":"log-board"}`, resp.Changes[2].GetNewValue())

	limited, err := srv.ListBoardChanges(ctx, &pb.ListBoardChangesRequest{BoardId: 100, Limit: 1})
	require.NoError(t, err)
	require.Len(t, limited.Changes, 1)
	assert.Equal(t, int64(3), limited.Changes[0].GetBoardChangeLogId())

	_, err = srv.ListBoardChanges(ctx, &pb.ListBoardChangesRequest{BoardId: 100, Limit: -1})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = srv.ListBoardChanges(ctx, &pb.ListBoardChangesRequest{BoardId: 999})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestBoardChangeLog_ListBoardChangesVisibleToOwnerAndHouseholdOnly: the
// change log is visible to the owner and a household member, and a friend
// grant gets the same NotFound as an unknown board.
func TestBoardChangeLog_ListBoardChangesVisibleToOwnerAndHouseholdOnly(t *testing.T) {
	srv := newBoardLogReadsServer(boardLogReadsRepo())

	for _, subject := range []string{boardLogOwnerSub, boardLogHouseholdSub} {
		resp, err := srv.ListBoardChanges(claimsCtx(subject), &pb.ListBoardChangesRequest{BoardId: 100})
		require.NoError(t, err, subject)
		assert.Len(t, resp.Changes, 3, subject)
	}

	for _, subject := range []string{boardLogFriendSub, boardLogStrangerSub} {
		_, err := srv.ListBoardChanges(claimsCtx(subject), &pb.ListBoardChangesRequest{BoardId: 100})
		require.Error(t, err, subject)
		assert.Equal(t, codes.NotFound, status.Code(err), subject)
	}
}

// TestBoardChangeLog_ListBoardChangesHidesOutOfWindowAndHiddenSensorChanges:
// a change before the caller's history window, or about a sensor hidden from
// them, is left out.
func TestBoardChangeLog_ListBoardChangesHidesOutOfWindowAndHiddenSensorChanges(t *testing.T) {
	repo := boardLogReadsRepo()
	windowStart := boardLogNow.Add(-59 * time.Minute)
	repo.historyFrom[100] = windowStart
	repo.hiddenSensors[10] = true

	resp, err := newBoardLogReadsServer(repo).ListBoardChanges(
		claimsCtx(boardLogOwnerSub), &pb.ListBoardChangesRequest{BoardId: 100})
	require.NoError(t, err)
	require.Len(t, resp.Changes, 1, "the pre-window rename and the hidden sensor's poll change are left out")
	assert.Equal(t, boardChangeKindBoardPlacement, resp.Changes[0].GetChangeKind())
}

// TestBoardChangeLog_GetBoardDetailShowsChangesToOwnerAndHouseholdOnly: the
// board detail's last_change and recent_changes follow the same rule.
func TestBoardChangeLog_GetBoardDetailShowsChangesToOwnerAndHouseholdOnly(t *testing.T) {
	srv := newBoardLogReadsServer(boardLogReadsRepo())

	owned, err := srv.GetBoardDetail(claimsCtx(boardLogOwnerSub), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	require.NotNil(t, owned.GetLastChange())
	assert.Equal(t, boardChangeKindBoardPlacement, owned.GetLastChange().GetChangeKind())
	assert.Equal(t, "Alice", owned.GetLastChange().GetActorDisplayName())
	assert.True(t, owned.GetLastChange().GetByApiKey())
	require.Len(t, owned.GetRecentChanges(), 3)
	assert.Equal(t, int64(3), owned.GetRecentChanges()[0].GetBoardChangeLogId())
	assert.Equal(t, int64(1), owned.GetRecentChanges()[2].GetBoardChangeLogId())

	household, err := srv.GetBoardDetail(claimsCtx(boardLogHouseholdSub), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	require.NotNil(t, household.GetLastChange(), "a household member sees the change log")
	assert.Len(t, household.GetRecentChanges(), 3)

	friend, err := srv.GetBoardDetail(claimsCtx(boardLogFriendSub), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	assert.Nil(t, friend.GetLastChange(), "a friend grant sees no change log")
	assert.Empty(t, friend.GetRecentChanges())
}

// TestBoardChangeLog_ListBoardsWithStateLastChangeFollowsTheSameRule: the
// board listing's last_change is shown to the owner and household members,
// and is unset for a friend grant.
func TestBoardChangeLog_ListBoardsWithStateLastChangeFollowsTheSameRule(t *testing.T) {
	srv := newBoardLogReadsServer(boardLogReadsRepo())

	owned, err := srv.ListBoardsWithState(claimsCtx(boardLogOwnerSub), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, owned.Boards, 1)
	require.NotNil(t, owned.Boards[0].GetLastChange())
	assert.Equal(t, boardChangeKindBoardPlacement, owned.Boards[0].GetLastChange().GetChangeKind())
	assert.Equal(t, "Alice", owned.Boards[0].GetLastChange().GetActorDisplayName())

	household, err := srv.ListBoardsWithState(claimsCtx(boardLogHouseholdSub),
		&pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, household.Boards, 1)
	require.NotNil(t, household.Boards[0].GetLastChange(), "a household member sees the last change")

	friend, err := srv.ListBoardsWithState(claimsCtx(boardLogFriendSub),
		&pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, friend.Boards, 1)
	assert.Nil(t, friend.Boards[0].GetLastChange(), "a friend grant sees no change log")
}

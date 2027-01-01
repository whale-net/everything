//go:build integration

package main

// Sharing edge cases across the caller matrix: nothing is visible to a
// non-owner after upgrade or when a new board is added, ended access stops on
// the next request through every existing credential and stream, and an
// ownership change ends shares.

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// TestTwoOwner_NothingSharedByDefaultAfterUpgradeOrNewBoard: an upgraded
// install has no share rows, so only the owner sees any board; adding a new
// board never shares it automatically.
func TestTwoOwner_NothingSharedByDefaultAfterUpgradeOrNewBoard(t *testing.T) {
	f := newTwoOwnerFixture(t)
	// Model an upgraded database: boards and owners exist, no board_share row.
	var shares int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT count(*) FROM board_share`).Scan(&shares))
	require.Zero(t, shares, "upgrade leaves no shares")

	for _, c := range []struct {
		name   string
		caller twoOwnerCaller
	}{
		{"friend", f.friend}, {"former", f.former}, {"unrelated", f.ownerB},
	} {
		list, err := f.client.ListBoardsWithState(f.as(c.caller), &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoErrorf(t, err, "%s list", c.name)
		for _, b := range list.GetBoards() {
			assert.NotEqualf(t, f.boardA, b.GetBoardId(), "%s sees ownerA's board after upgrade", c.name)
		}
		_, err = f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		assert.Equalf(t, codes.NotFound, status.Code(err), "%s board detail", c.name)
	}
	own, err := f.client.ListBoardsWithState(f.as(f.ownerA), &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	found := false
	for _, b := range own.GetBoards() {
		if b.GetBoardId() == f.boardA {
			found = true
		}
	}
	assert.True(t, found, "owner still sees its own board")

	// A share on boardA does not cover a new board ownerA adds afterwards.
	shareID := twoOwnerOpenFriendShare(t, f, f.boardA)
	newBoard := seedBoard(t, f.pool, "two-owner-new-board")
	openBoardOwnerHistory(t, f.pool, newBoard, f.ownerAID)
	friendList, err := f.client.ListBoardsWithState(f.as(f.friend), &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	var ids []int64
	for _, b := range friendList.GetBoards() {
		ids = append(ids, b.GetBoardId())
	}
	assert.ElementsMatch(t, []int64{f.boardA}, ids, "friend sees only the shared board, not the new board")
	_, err = f.client.GetBoardDetail(f.as(f.friend), &pb.GetBoardDetailRequest{BoardId: newBoard})
	assert.Equal(t, codes.NotFound, status.Code(err), "new board is not shared")
	_ = shareID
}

// TestTwoOwner_EndedAccessStopsExistingCredentialsAndStreams: withdrawing a
// share stops the very next request from every live credential and any named
// or shared read looks nonexistent; an export stream opened after withdrawal
// returns nothing.
func TestTwoOwner_EndedAccessStopsExistingCredentialsAndStreams(t *testing.T) {
	f := newTwoOwnerFixture(t)
	shareID := matrixSeedFixture(t, f)

	friendCredentials := []struct {
		name   string
		caller twoOwnerCaller
	}{
		{"sign-in", f.friend}, {"token-page", f.friendTokenRead}, {"token-page change", f.friendTokenChange},
		{"notebook", f.friendNotebook}, {"agent", f.friendAgent}, {"grant sign-in", f.friendGrant},
	}
	// While shared, every credential sees the board and the owner's name.
	for _, c := range friendCredentials {
		resp, err := f.client.ListBoardsWithState(f.as(c.caller), &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoErrorf(t, err, "%s before end", c.name)
		require.Len(t, resp.GetBoards(), 1, c.name)
		assert.Equal(t, "Two Owner A", resp.GetBoards()[0].GetOwnerDisplayName(), c.name)
		detail, err := f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		require.NoErrorf(t, err, "%s detail before end", c.name)
		assert.Equal(t, "Two Owner A", detail.GetOwnerDisplayName(), c.name)
		assert.Equal(t, "view", detail.GetAccessLevel(), c.name)
	}

	twoOwnerEndShare(t, f, shareID)
	for _, c := range friendCredentials {
		resp, err := f.client.ListBoardsWithState(f.as(c.caller), &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoErrorf(t, err, "%s after end", c.name)
		assert.Emptyf(t, resp.GetBoards(), "%s sees a board after the share ended", c.name)
		assert.Falsef(t, resp.GetSharedLeftOut(), "%s has no share left to leave out", c.name)
		_, err = f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		assert.Equalf(t, codes.NotFound, status.Code(err), "%s detail after end", c.name)
		_, err = f.client.GetSensorReadingHistory(f.as(c.caller), &pb.GetSensorReadingHistoryRequest{
			SensorId: f.sensorA, From: timestamppb.New(time.Now().Add(-24 * time.Hour)), To: timestamppb.New(time.Now().Add(time.Hour)),
		})
		assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, status.Code(err),
			"%s history after end", c.name)
	}
	// Share list is empty for the recipient after withdrawal.
	shares, err := f.client.ListShares(f.as(f.friend), &pb.ListSharesRequest{})
	require.NoError(t, err)
	assert.Empty(t, shares.GetSharedWithMe())
	assert.Empty(t, shares.GetSharedByMe())

	// An ExportReadings stream started after the end returns no data.
	now := time.Now()
	stream, err := f.client.ExportReadings(f.as(f.friend), &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{f.boardA}},
		From:   timestamppb.New(now.Add(-24 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	if err == nil {
		for {
			chunk, recvErr := stream.Recv()
			require.Nilf(t, chunk, "ended share returned export chunk")
			if recvErr == io.EOF {
				t.Fatal("ended share returned a clean empty export instead of NotFound")
			}
			require.Errorf(t, recvErr, "export recv after share ended")
			assert.Equal(t, codes.NotFound, status.Code(recvErr))
			break
		}
	} else {
		assert.Equal(t, codes.NotFound, status.Code(err))
	}
}

// TestTwoOwner_OwnershipChangeEndsShares: reassigning a board makes every
// existing recipient credential see it as nonexistent, and the new owner sees
// the board and its sensor.
func TestTwoOwner_OwnershipChangeEndsShares(t *testing.T) {
	f := newTwoOwnerFixture(t)
	shareID := matrixSeedFixture(t, f)
	_ = shareID

	_, err := f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: f.boardA, NewOwnerLeaflabUserId: f.ownerBID,
	})
	require.NoError(t, err)

	for _, c := range []struct {
		name   string
		caller twoOwnerCaller
	}{
		{"friend sign-in", f.friend}, {"friend token-page", f.friendTokenRead},
		{"friend notebook", f.friendNotebook}, {"former", f.former}, {"old owner", f.ownerA},
	} {
		resp, err := f.client.ListBoardsWithState(f.as(c.caller), &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoErrorf(t, err, "%s list", c.name)
		for _, b := range resp.GetBoards() {
			assert.NotEqualf(t, f.boardA, b.GetBoardId(), "%s still sees the board after ownership change", c.name)
		}
		_, err = f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		assert.Equalf(t, codes.NotFound, status.Code(err), "%s detail", c.name)
	}
	newOwnerList, err := f.client.ListBoardsWithState(f.as(f.ownerB), &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	seen := false
	for _, b := range newOwnerList.GetBoards() {
		if b.GetBoardId() == f.boardA {
			seen = true
			assert.True(t, strings.Contains(b.GetOwnerDisplayName(), "Two Owner B"))
		}
	}
	assert.True(t, seen, "new owner sees the reassigned board")
	shares, err := f.client.ListShares(f.as(f.friend), &pb.ListSharesRequest{})
	require.NoError(t, err)
	assert.Empty(t, shares.GetSharedWithMe(), "ownership change ended the share")
}

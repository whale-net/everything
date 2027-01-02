//go:build integration

package main

// Two-owner cases for household shares (M17-04): sharing one owned board or
// location with the caller's own household and withdrawing that share.
// Expectations follow the access inventory (NFR 7b8eb3b6).

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["ShareWithHousehold"] = twoOwnerHouseholdShareWithHousehold
	twoOwnerCases["EndHouseholdShare"] = twoOwnerHouseholdEndShare
}

// twoOwnerHouseholdShareSeedBoardShare records one open household share of
// boardID on householdID, created by the board's current owner.
func twoOwnerHouseholdShareSeedBoardShare(t *testing.T, f *twoOwnerFixture, householdID, boardID, ownerUserID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `
		INSERT INTO household_share
			(household_id, board_id, board_owner_history_id, created_by_leaflab_user_id)
		SELECT $1, boh.board_id, boh.board_owner_history_id, $3
		FROM board_owner_history boh
		WHERE boh.board_id = $2 AND boh.valid_to IS NULL AND boh.leaflab_user_id = $3
		RETURNING household_share_id
	`, householdID, boardID, ownerUserID).Scan(&id))
	return id
}

func twoOwnerHouseholdShareWithHousehold(t *testing.T, f *twoOwnerFixture) {
	twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	twoOwnerHouseholdSeedHousehold(t, f, f.ownerBID)

	shareBoard := func(boardID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: boardID},
			})
			return err
		}
	}
	shareRegion := func(regionID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_RegionId{RegionId: regionID},
			})
			return err
		}
	}

	// Web sign-in only: no token, agent, notebook or grant credential reaches it.
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, shareBoard(f.boardA))
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, shareBoard(f.boardA))

	// Only the item's owner may share it: another owner and an admin gain
	// nothing, and nothing is written.
	twoOwnerBoardWriteRefused(t, f, "ownerB", f.ownerB, codes.PermissionDenied, shareBoard(f.boardA))
	twoOwnerBoardWriteRefused(t, f, "admin", f.admin, codes.PermissionDenied, shareBoard(f.boardA))
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, shareBoard(f.boardA))
	twoOwnerBoardWriteRefused(t, f, "ownerB location", f.ownerB, codes.PermissionDenied, shareRegion(f.regionA))
	twoOwnerBoardWriteRefused(t, f, "admin location", f.admin, codes.PermissionDenied, shareRegion(f.regionA))

	// One board or one location, never neither.
	_, err := f.client.ShareWithHousehold(f.as(f.ownerA), &pb.ShareWithHouseholdRequest{})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	// A user in no household cannot share with one.
	_, err = f.pool.Exec(f.ctx, `
		UPDATE household_membership SET valid_to = NOW(), ended_by_leaflab_user_id = leaflab_user_id
		WHERE leaflab_user_id = $1 AND valid_to IS NULL
	`, f.ownerBID)
	require.NoError(t, err)
	twoOwnerBoardWriteRefused(t, f, "ownerB no household", f.ownerB, codes.FailedPrecondition, shareBoard(f.boardB))

	// The owner shares one board and one location with their own household.
	resp, err := f.client.ShareWithHousehold(f.as(f.ownerA), &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: f.boardA},
	})
	require.NoError(t, err)
	require.NotZero(t, resp.GetHouseholdShareId())
	require.NotNil(t, resp.GetSince())

	// A second open share of the same board with the household is refused.
	_, err = f.client.ShareWithHousehold(f.as(f.ownerA), &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: f.boardA},
	})
	require.Equal(t, codes.AlreadyExists, status.Code(err))

	regionResp, err := f.client.ShareWithHousehold(f.as(f.ownerA), &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_RegionId{RegionId: f.regionA},
	})
	require.NoError(t, err)
	require.NotZero(t, regionResp.GetHouseholdShareId())
	require.NotNil(t, regionResp.GetSince())
}

func twoOwnerHouseholdEndShare(t *testing.T, f *twoOwnerFixture) {
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	shareID := twoOwnerHouseholdShareSeedBoardShare(t, f, householdID, f.boardA, f.ownerAID)

	end := func(id int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.EndHouseholdShare(ctx, &pb.EndHouseholdShareRequest{HouseholdShareId: id})
			return err
		}
	}

	// Web sign-in only: no token, agent, notebook or grant credential reaches it.
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, end(shareID))
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, end(shareID))

	// Only the item's owner may withdraw it; every other caller gets the same
	// NotFound as an unknown share id.
	twoOwnerBoardWriteRefused(t, f, "ownerB", f.ownerB, codes.NotFound, end(shareID))
	twoOwnerBoardWriteRefused(t, f, "admin", f.admin, codes.NotFound, end(shareID))
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, end(shareID))

	// The owner withdraws it; the ended row is kept and never reopens.
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, end(shareID))
	_, err := f.client.EndHouseholdShare(f.as(f.ownerA), &pb.EndHouseholdShareRequest{HouseholdShareId: shareID})
	require.Equal(t, codes.NotFound, status.Code(err))

	// An unknown share id is NotFound too.
	_, err = f.client.EndHouseholdShare(f.as(f.ownerA), &pb.EndHouseholdShareRequest{HouseholdShareId: 987654321})
	require.Equal(t, codes.NotFound, status.Code(err))
}

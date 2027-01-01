//go:build integration

package main

// Two-owner cases for board sharing (M15-04): share creation, share withdrawal
// and both directions of the share list. Expectations follow the access
// inventory (NFR 7b8eb3b6).

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["ShareBoard"] = twoOwnerSharingShareBoard
	twoOwnerCases["EndBoardShare"] = twoOwnerSharingEndBoardShare
	twoOwnerCases["ListShares"] = twoOwnerSharingListShares
}

func twoOwnerSharingSetEmail(t *testing.T, f *twoOwnerFixture, userID int64, email string, verified bool) {
	t.Helper()
	_, err := f.pool.Exec(f.ctx,
		`UPDATE leaflab_user SET email = $1, email_verified = $2 WHERE leaflab_user_id = $3`,
		email, verified, userID)
	require.NoError(t, err)
}

func twoOwnerSharingShare(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, boardID int64, email string) int64 {
	t.Helper()
	resp, err := f.client.ShareBoard(f.as(c), &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: email})
	require.NoError(t, err)
	return resp.GetBoardShareId()
}

func twoOwnerSharingList(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller) *pb.ListSharesResponse {
	t.Helper()
	resp, err := f.client.ListShares(f.as(c), &pb.ListSharesRequest{})
	require.NoError(t, err)
	return resp
}

func twoOwnerSharingShareBoard(t *testing.T, f *twoOwnerFixture) {
	twoOwnerSharingSetEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)

	share := func(c twoOwnerCaller, boardID int64, email string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ShareBoard(f.as(c), &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: email})
			return err
		}
	}

	// Only a web sign-in that owns the board may share it; tokens, agents,
	// grant sign-ins, other owners and callers with no row are refused.
	twoOwnerBoardWriteRefused(t, f, "ownerB", f.ownerB, codes.PermissionDenied, share(f.ownerB, f.boardA, "two-owner-b@example.com"))
	twoOwnerBoardWriteRefused(t, f, "admin", f.admin, codes.PermissionDenied, share(f.admin, f.boardA, "two-owner-b@example.com"))
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, share(f.noRow, f.boardA, "two-owner-b@example.com"))
	twoOwnerBoardWriteRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, share(f.grantA, f.boardA, "two-owner-b@example.com"))
	twoOwnerBoardWriteRefused(t, f, "tokenRead", f.tokenReadA, codes.PermissionDenied, share(f.tokenReadA, f.boardA, "two-owner-b@example.com"))
	twoOwnerBoardWriteRefused(t, f, "tokenChange", f.tokenChangeA, codes.PermissionDenied, share(f.tokenChangeA, f.boardA, "two-owner-b@example.com"))
	twoOwnerBoardWriteRefused(t, f, "agentA", f.agentA, codes.PermissionDenied, share(f.agentA, f.boardA, "two-owner-b@example.com"))

	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, share(f.ownerA, f.boardA, "two-owner-b@example.com"))

	// The grant binds the recipient account, so the recipient lists it.
	list := twoOwnerSharingList(t, f, f.ownerB)
	require.Len(t, list.GetSharedWithMe(), 1)
	assert.Equal(t, f.boardA, list.GetSharedWithMe()[0].GetBoardId())

	// A second open share for the same board and recipient is refused.
	_, err := f.client.ShareBoard(f.as(f.ownerA), &pb.ShareBoardRequest{
		BoardId: f.boardA, RecipientEmail: "two-owner-b@example.com"})
	require.Equal(t, codes.AlreadyExists, status.Code(err))

	// An unverified recipient email and an unknown email are refused alike.
	twoOwnerSharingSetEmail(t, f, f.adminID, "two-owner-admin@example.com", false)
	_, err = f.client.ShareBoard(f.as(f.ownerA), &pb.ShareBoardRequest{
		BoardId: f.boardA, RecipientEmail: "two-owner-admin@example.com"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = f.client.ShareBoard(f.as(f.ownerA), &pb.ShareBoardRequest{
		BoardId: f.boardA, RecipientEmail: "nobody@example.com"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func twoOwnerSharingEndBoardShare(t *testing.T, f *twoOwnerFixture) {
	twoOwnerSharingSetEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)
	twoOwnerSharingSetEmail(t, f, f.adminID, "two-owner-admin@example.com", true)

	end := func(c twoOwnerCaller, shareID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.EndBoardShare(f.as(c), &pb.EndBoardShareRequest{BoardShareId: shareID})
			return err
		}
	}

	// A share between ownerA and admin: another owner must not end it.
	otherShare := twoOwnerSharingShare(t, f, f.ownerA, f.boardA, "two-owner-admin@example.com")
	twoOwnerBoardWriteRefused(t, f, "ownerB", f.ownerB, codes.NotFound, end(f.ownerB, otherShare))

	shareID := twoOwnerSharingShare(t, f, f.ownerA, f.boardA, "two-owner-b@example.com")

	// Only the board's current owner or the share's recipient may end it, and
	// only by web sign-in.
	twoOwnerBoardWriteRefused(t, f, "admin", f.admin, codes.NotFound, end(f.admin, shareID))
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, end(f.noRow, shareID))
	twoOwnerBoardWriteRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, end(f.grantA, shareID))
	twoOwnerBoardWriteRefused(t, f, "tokenRead", f.tokenReadA, codes.PermissionDenied, end(f.tokenReadA, shareID))
	twoOwnerBoardWriteRefused(t, f, "tokenChange", f.tokenChangeA, codes.PermissionDenied, end(f.tokenChangeA, shareID))
	twoOwnerBoardWriteRefused(t, f, "agentA", f.agentA, codes.PermissionDenied, end(f.agentA, shareID))

	// The recipient ends the share; the ended row is kept and never reopens.
	twoOwnerBoardWriteAllowed(t, f, "ownerB recipient", f.ownerB, end(f.ownerB, shareID))
	_, err := f.client.EndBoardShare(f.as(f.ownerA), &pb.EndBoardShareRequest{BoardShareId: shareID})
	require.Equal(t, codes.NotFound, status.Code(err))

	// The owner ends a second share of the same board and recipient.
	second := twoOwnerSharingShare(t, f, f.ownerA, f.boardA, "two-owner-b@example.com")
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, end(f.ownerA, second))

	// Ending an unknown share is NotFound.
	_, err = f.client.EndBoardShare(f.as(f.ownerA), &pb.EndBoardShareRequest{BoardShareId: 987654321})
	require.Equal(t, codes.NotFound, status.Code(err))
}

func twoOwnerSharingListShares(t *testing.T, f *twoOwnerFixture) {
	twoOwnerSharingSetEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)
	twoOwnerSharingSetEmail(t, f, f.ownerAID, "two-owner-a@example.com", true)

	twoOwnerSharingShare(t, f, f.ownerA, f.boardA, "two-owner-b@example.com")
	twoOwnerSharingShare(t, f, f.ownerB, f.boardB, "two-owner-a@example.com")

	meIDs := func(rows []*pb.SharedWithMeShare) []int64 {
		out := make([]int64, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.GetBoardId())
		}
		return out
	}
	byIDs := func(rows []*pb.SharedByMeShare) []int64 {
		out := make([]int64, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.GetBoardId())
		}
		return out
	}

	// Each owner sees only their own shares, in both directions.
	ownerAList := twoOwnerSharingList(t, f, f.ownerA)
	assert.Equal(t, []int64{f.boardA}, byIDs(ownerAList.GetSharedByMe()))
	assert.Equal(t, []int64{f.boardB}, meIDs(ownerAList.GetSharedWithMe()))

	ownerBList := twoOwnerSharingList(t, f, f.ownerB)
	assert.Equal(t, []int64{f.boardB}, byIDs(ownerBList.GetSharedByMe()))
	assert.Equal(t, []int64{f.boardA}, meIDs(ownerBList.GetSharedWithMe()))

	// The grant sign-in, the read token, the change token and the agent
	// credential all read ownerA's own shares.
	for _, c := range append([]twoOwnerCurrentNamed{{"grantA", f.grantA}}, twoOwnerCurrentCredentials(f)...) {
		list := twoOwnerSharingList(t, f, c.caller)
		assert.Equalf(t, []int64{f.boardA}, byIDs(list.GetSharedByMe()), "%s", c.name)
		assert.Equalf(t, []int64{f.boardB}, meIDs(list.GetSharedWithMe()), "%s", c.name)
	}

	// Admin and a sign-in with no user row see no shares.
	adminList := twoOwnerSharingList(t, f, f.admin)
	assert.Empty(t, adminList.GetSharedWithMe())
	assert.Empty(t, adminList.GetSharedByMe())

	noRowList := twoOwnerSharingList(t, f, f.noRow)
	assert.Empty(t, noRowList.GetSharedWithMe())
	assert.Empty(t, noRowList.GetSharedByMe())
}

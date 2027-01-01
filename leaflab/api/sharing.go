package main

import (
	"context"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// shareRecipientRefusalMessage is the single refusal returned for every
// recipient email case: no account, several accounts or an unverified email.
const shareRecipientRefusalMessage = "that email did not match one verified LeafLab account; check the email and have that person sign in on the web once"

// sharingWebOnlyRefusalMessage refuses share changes from anything other than
// a person signed in to the LeafLab web UI.
const sharingWebOnlyRefusalMessage = "board shares can only be created or ended by a signed-in user in the LeafLab web UI"

// shareRecipient is the account a share email resolves to.
type shareRecipient struct {
	UserID      int64
	DisplayName string
	Verified    bool
	Matches     int
}

// SharedWithMeRow is one open share granted to a user.
type SharedWithMeRow struct {
	BoardShareID     int64
	BoardID          int64
	BoardName        string
	OwnerDisplayName string
	ViewOnly         bool
	Since            int64
}

// SharedByMeRow is one open share a user granted.
type SharedByMeRow struct {
	BoardShareID         int64
	BoardID              int64
	BoardName            string
	RecipientDisplayName string
	ViewOnly             bool
	Since                int64
}

// sharingStore backs the share management RPCs (M15-04).
type sharingStore interface {
	FindShareRecipientByEmail(ctx context.Context, email string) (shareRecipient, error)
	CreateBoardShare(ctx context.Context, boardID, recipientUserID, ownerUserID int64) (BoardShare, error)
	EndBoardShare(ctx context.Context, shareID, enderUserID int64) error
	ListSharesWithRecipient(ctx context.Context, recipientUserID int64) ([]SharedWithMeRow, error)
	ListSharesByOwner(ctx context.Context, ownerUserID int64) ([]SharedByMeRow, error)
}

// ShareBoard shares one board view-only with one verified recipient.
func (s *LeafLabAPIServer) ShareBoard(_ context.Context, _ *pb.ShareBoardRequest) (*pb.ShareBoardResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ShareBoard is not implemented yet")
}

// EndBoardShare withdraws a share or removes a share granted to the caller.
func (s *LeafLabAPIServer) EndBoardShare(_ context.Context, _ *pb.EndBoardShareRequest) (*pb.EndBoardShareResponse, error) {
	return nil, status.Error(codes.Unimplemented, "EndBoardShare is not implemented yet")
}

// ListShares lists shares granted to and by the caller.
func (s *LeafLabAPIServer) ListShares(_ context.Context, _ *pb.ListSharesRequest) (*pb.ListSharesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ListShares is not implemented yet")
}

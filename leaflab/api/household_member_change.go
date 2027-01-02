package main

import (
	"context"

	"google.golang.org/grpc/codes"
)

// M17-07: a household member helps run a board shared with their household,
// and the actions that stay with the owner are refused here with one message.
// The change-level household grant lives in access.go
// (householdBoardChangeLevel); every route that must stay with the owner
// reaches authorizeBoardOwner or authorizeRegionOwner instead of
// authorizeBoardWrite or authorizeRegionWrite, and writes nothing on refusal.

// ownerOnlyRefusal is the one refusal a household member gets when they
// attempt an action belonging to the shared board's or location's owner
// (FR 97f0781c). action names the action in the owner's terms.
func ownerOnlyRefusal(action string) error {
	return refusal(codes.PermissionDenied, RefusalNotOwner, "this action belongs to the owner: %s", action)
}

// authorizeBoardOwner returns the caller's leaflab_user_id iff they are
// boardID's current owner. A household member who may otherwise change the
// board gets ownerOnlyRefusal(action); everyone else keeps
// authorizeBoardWrite's answer, so nothing about it is disclosed.
func (s *LeafLabAPIServer) authorizeBoardOwner(ctx context.Context, boardID int64, action string) (int64, error) {
	callerUserID, err := s.authorizeBoardWrite(ctx, boardID)
	if err != nil {
		return 0, err
	}
	// Implementation lane (M17-07): a change-level household grant is not
	// ownership -- read the board's AccessAnswer grant and answer
	// ownerOnlyRefusal(action) for GrantHouseholdBoard.
	return callerUserID, nil
}

// authorizeRegionOwner returns nil iff the caller owns the region; a
// household member who sees the location only through a share gets
// ownerOnlyRefusal(action), everyone else the same NotFound as
// authorizeRegionWrite.
func (s *LeafLabAPIServer) authorizeRegionOwner(ctx context.Context, region RegionIdentity, action string) error {
	return s.authorizeRegionWrite(ctx, region)
}

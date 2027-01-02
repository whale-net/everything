package main

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

// callerHoldsHouseholdBoard reports whether callerUserID reaches boardID
// through a household board share rather than owning it.
func (s *LeafLabAPIServer) callerHoldsHouseholdBoard(ctx context.Context, callerUserID, boardID int64) (bool, error) {
	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingBoard, ID: boardID})
	if err != nil {
		return false, status.Errorf(codes.Internal, "check board access: %v", err)
	}
	return ans.Grant != nil && ans.Grant.Kind == GrantHouseholdBoard, nil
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
	household, err := s.callerHoldsHouseholdBoard(ctx, callerUserID, boardID)
	if err != nil {
		return 0, err
	}
	if household {
		return 0, ownerOnlyRefusal(action)
	}
	return callerUserID, nil
}

// authorizeRegionOwner returns nil iff the caller owns the region; a
// household member who sees the location only through a share gets
// ownerOnlyRefusal(action), everyone else the same NotFound as
// authorizeRegionWrite.
func (s *LeafLabAPIServer) authorizeRegionOwner(ctx context.Context, region RegionIdentity, action string) error {
	callerUserID, err := s.callerUserID(ctx)
	if err != nil {
		return err
	}
	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingRegion, ID: region.RegionID})
	if err != nil {
		return status.Errorf(codes.Internal, "check region access: %v", err)
	}
	if ans.MayChange {
		return nil
	}
	if ans.MaySee && ans.Grant != nil && ans.Grant.Kind == GrantHouseholdLocation {
		return ownerOnlyRefusal(action)
	}
	return status.Errorf(codes.NotFound, "region %d not found", region.RegionID)
}

// authorizeRegionParent checks the parent a new region is created under: the
// caller's own region, the belongs-to-the-owner refusal for a household-shared
// owner location, else the same NotFound as an unknown id.
func (s *LeafLabAPIServer) authorizeRegionParent(ctx context.Context, regionID int64) error {
	if _, err := s.visibleRegion(ctx, regionID); err == nil {
		return nil
	} else if status.Code(err) != codes.NotFound {
		return err
	}
	callerUserID, err := s.callerUserID(ctx)
	if err != nil {
		return err
	}
	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingRegion, ID: regionID})
	if err != nil {
		return status.Errorf(codes.Internal, "check region access: %v", err)
	}
	if ans.MaySee && ans.Grant != nil && ans.Grant.Kind == GrantHouseholdLocation {
		return ownerOnlyRefusal("create a location under the owner's location")
	}
	return status.Errorf(codes.NotFound, "region %d not found", regionID)
}

// authorizeBoardPlacementRegion checks the region a board or one of its
// sensors is placed in: the caller's own region for the board's owner, or one
// of the owner's locations shared with the caller's household for a member.
// Any other region is NotFound, the same as an unknown id.
func (s *LeafLabAPIServer) authorizeBoardPlacementRegion(ctx context.Context, callerUserID, boardID, regionID int64) error {
	household, err := s.callerHoldsHouseholdBoard(ctx, callerUserID, boardID)
	if err != nil {
		return err
	}
	if !household {
		_, err := s.visibleRegion(ctx, regionID)
		return err
	}
	ownerID, owned, err := s.repo.GetCurrentBoardOwner(ctx, boardID)
	if err != nil {
		return status.Errorf(codes.Internal, "get board owner: %v", err)
	}
	notFound := status.Errorf(codes.NotFound, "region %d not found", regionID)
	if !owned {
		return notFound
	}
	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingRegion, ID: regionID})
	if err != nil {
		return status.Errorf(codes.Internal, "check region access: %v", err)
	}
	if !ans.MaySee || ans.Grant == nil || ans.Grant.Kind != GrantHouseholdLocation {
		return notFound
	}
	identity, err := s.repo.GetRegionIdentity(ctx, regionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound
		}
		return status.Errorf(codes.Internal, "get region identity: %v", err)
	}
	if identity.OwnerLeaflabUserID == nil || *identity.OwnerLeaflabUserID != ownerID {
		return notFound
	}
	return nil
}

// householdMemberUnshareRefusal returns ownerOnlyRefusal when callerUserID
// reaches the item behind a share through a household grant: a member may not
// share or unshare the owner's board or location (FR 97f0781c). Nil leaves the
// caller's answer what it was, so nobody outside the household learns the
// share exists.
func (s *LeafLabAPIServer) householdMemberUnshareRefusal(ctx context.Context, callerUserID, boardID, regionID int64, action string) error {
	if boardID > 0 {
		household, err := s.callerHoldsHouseholdBoard(ctx, callerUserID, boardID)
		if err != nil {
			return err
		}
		if household {
			return ownerOnlyRefusal(action)
		}
		return nil
	}
	if regionID <= 0 {
		return nil
	}
	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingRegion, ID: regionID})
	if err != nil {
		return status.Errorf(codes.Internal, "check region access: %v", err)
	}
	if ans.Grant != nil && ans.Grant.Kind == GrantHouseholdLocation {
		return ownerOnlyRefusal(action)
	}
	return nil
}

// memberBoardShareEndRefusal is the owner-only refusal for a household member
// ending a friend share of the board they help run; nil keeps the NotFound
// answer, so nobody outside the household learns the share exists.
func (s *LeafLabAPIServer) memberBoardShareEndRefusal(ctx context.Context, callerUserID int64, store sharingStore, shareID int64) error {
	boardID, err := store.BoardShareBoardID(ctx, shareID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return status.Errorf(codes.Internal, "look up board share %d: %v", shareID, err)
	}
	return s.householdMemberUnshareRefusal(ctx, callerUserID, boardID, 0, "unshare the board")
}

// memberHouseholdShareEndRefusal is the owner-only refusal for a household
// member ending a household share of the owner's board or location; nil keeps
// the NotFound answer.
func (s *LeafLabAPIServer) memberHouseholdShareEndRefusal(ctx context.Context, callerUserID int64, store householdShareStore, shareID int64) error {
	target, err := store.HouseholdShareTargetOf(ctx, shareID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return status.Errorf(codes.Internal, "look up household share %d: %v", shareID, err)
	}
	action := "unshare the location"
	if target.BoardID > 0 {
		action = "unshare the board"
	}
	return s.householdMemberUnshareRefusal(ctx, callerUserID, target.BoardID, target.RegionID, action)
}

// refuseHiddenMemberPlacement refuses a household member changing a placement
// they cannot see: a board or sensor placed in one of the owner's locations not
// shared with the household. That placement stays with the owner (FR 385f7559).
func (s *LeafLabAPIServer) refuseHiddenMemberPlacement(ctx context.Context, callerUserID, boardID int64, currentRegionID *int64, action string) error {
	if currentRegionID == nil {
		return nil
	}
	household, err := s.callerHoldsHouseholdBoard(ctx, callerUserID, boardID)
	if err != nil || !household {
		return err
	}
	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingRegion, ID: *currentRegionID})
	if err != nil {
		return status.Errorf(codes.Internal, "check region access: %v", err)
	}
	if ans.MaySee {
		return nil
	}
	return ownerOnlyRefusal(action)
}

// lockBoardWrite serializes a board's read-compose-write section, so an owner's
// and a member's concurrent change never both compose from the state before the
// other's change. Callers hold the returned unlock until the write and its
// change log are committed.
func (s *LeafLabAPIServer) lockBoardWrite(boardID int64) func() {
	v, _ := s.boardWriteLocks.LoadOrStore(boardID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

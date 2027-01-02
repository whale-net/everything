package main

// M17-02 households: a household, its memberships and its invitations.
// Scoped to this task's subject; the Implementation lane fills in the
// repository and the RPC handlers behind these stubs.

import (
	"context"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// errHouseholdsNotImplemented marks the scaffold stubs until the
// Implementation lane fills them in.
var errHouseholdsNotImplemented = status.Error(codes.Unimplemented, "households are not implemented yet")

// householdRefusalMessage refuses a household change from a credential.
const householdWebOnlyRefusalMessage = "a household can only be created or changed by a signed-in user in the LeafLab web UI"

// Household is one open household row.
type Household struct {
	HouseholdID   int64
	ManagerUserID int64
	ValidFrom     time.Time
	ValidTo       *time.Time
	EndedByUserID *int64
}

// HouseholdMemberRow is one open membership in a household.
type HouseholdMemberRow struct {
	MembershipID int64
	HouseholdID  int64
	UserID       int64
	DisplayName  string
	IsManager    bool
	ValidFrom    time.Time
}

// HouseholdInvitationRow is one open invitation to a household.
type HouseholdInvitationRow struct {
	InvitationID       int64
	HouseholdID        int64
	InviteeUserID      int64
	InviteeDisplayName string
	InviterDisplayName string
	ValidFrom          time.Time
}

// HouseholdView is everything GetHousehold may show the caller.
type HouseholdView struct {
	Household       Household
	ManagerName     string
	CallerIsManager bool
	Members         []HouseholdMemberRow
	Invitations     []HouseholdInvitationRow
	OwnInvitation   *HouseholdInvitationRow
}

// householdStore backs the household membership RPCs. One code path
// (endMembership) ends a membership for remove, leave and dissolve so
// household shares can be ended in the same transaction.
type householdStore interface {
	CreateHousehold(ctx context.Context, managerUserID int64) (Household, error)
	InviteToHousehold(ctx context.Context, managerUserID, inviteeUserID int64) (HouseholdInvitationRow, error)
	RespondToInvitation(ctx context.Context, invitationID, inviteeUserID int64, accept bool) error
	RemoveMember(ctx context.Context, managerUserID, memberUserID int64) error
	CancelInvitation(ctx context.Context, managerUserID, invitationID int64) error
	LeaveHousehold(ctx context.Context, memberUserID int64) error
	GetHousehold(ctx context.Context, callerUserID int64) (HouseholdView, error)
}

func (s *LeafLabAPIServer) householdStore() (householdStore, error) {
	store, ok := s.repo.(householdStore)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "households are not available")
	}
	return store, nil
}

// CreateHousehold makes the caller the manager of a new household.
func (s *LeafLabAPIServer) CreateHousehold(ctx context.Context, _ *pb.CreateHouseholdRequest) (*pb.CreateHouseholdResponse, error) {
	return nil, errHouseholdsNotImplemented
}

// InviteToHousehold invites one user by exact verified sign-in email.
func (s *LeafLabAPIServer) InviteToHousehold(ctx context.Context, _ *pb.InviteToHouseholdRequest) (*pb.InviteToHouseholdResponse, error) {
	return nil, errHouseholdsNotImplemented
}

// RespondToInvitation accepts or declines the caller's own invitation.
func (s *LeafLabAPIServer) RespondToInvitation(ctx context.Context, _ *pb.RespondToInvitationRequest) (*pb.RespondToInvitationResponse, error) {
	return nil, errHouseholdsNotImplemented
}

// RemoveMember removes one member from the manager's household.
func (s *LeafLabAPIServer) RemoveMember(ctx context.Context, _ *pb.RemoveMemberRequest) (*pb.RemoveMemberResponse, error) {
	return nil, errHouseholdsNotImplemented
}

// CancelInvitation cancels one pending invitation to the manager's household.
func (s *LeafLabAPIServer) CancelInvitation(ctx context.Context, _ *pb.CancelInvitationRequest) (*pb.CancelInvitationResponse, error) {
	return nil, errHouseholdsNotImplemented
}

// LeaveHousehold leaves the caller's household, dissolving it if manager.
func (s *LeafLabAPIServer) LeaveHousehold(ctx context.Context, _ *pb.LeaveHouseholdRequest) (*pb.LeaveHouseholdResponse, error) {
	return nil, errHouseholdsNotImplemented
}

// GetHousehold returns the caller's household or their own invitation.
func (s *LeafLabAPIServer) GetHousehold(ctx context.Context, _ *pb.GetHouseholdRequest) (*pb.GetHouseholdResponse, error) {
	return nil, errHouseholdsNotImplemented
}

package main

// M17-02 households: a household, its memberships and its invitations.
// Every household call is web sign-in only: API tokens, agent, notebook and
// export credentials, setup-agent claims and agent/export grant sign-ins are
// refused whatever their owner's roles.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// householdWebOnlyRefusalMessage refuses every household call from anything
// other than a person signed in to the LeafLab web UI.
const householdWebOnlyRefusalMessage = "households can only be viewed or changed by a signed-in user in the LeafLab web UI"

var (
	// ErrHouseholdAlreadyJoined means the user already has an open membership.
	ErrHouseholdAlreadyJoined = errors.New("user is already in a household")
	// ErrHouseholdNotManager means the caller manages no open household.
	ErrHouseholdNotManager = errors.New("caller does not manage a household")
	// ErrHouseholdInvitationNotFound means no open invitation with that id
	// belongs to the caller or the caller's household.
	ErrHouseholdInvitationNotFound = errors.New("household invitation not found")
	// ErrHouseholdInvitationAlreadyOpen means the invitee already has a
	// pending invitation to this household.
	ErrHouseholdInvitationAlreadyOpen = errors.New("household invitation already open")
	// ErrHouseholdInviteeInHousehold means the invitee already has an open
	// membership, so they cannot be invited.
	ErrHouseholdInviteeInHousehold = errors.New("invitee is already in a household")
	// ErrHouseholdMemberNotFound means no open membership for that user in the
	// manager's household.
	ErrHouseholdMemberNotFound = errors.New("household member not found")
	// ErrHouseholdManagerNotRemovable means a manager cannot be removed as a
	// member; the manager leaving dissolves the household.
	ErrHouseholdManagerNotRemovable = errors.New("the household manager cannot be removed")
	// ErrNotInHousehold means the caller has no open membership.
	ErrNotInHousehold = errors.New("caller is not in a household")
)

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

// householdStore backs the household membership RPCs. Email resolution reuses
// M15-04's FindShareRecipientByEmail so invitations and shares refuse alike.
// One code path (endHouseholdMembership) ends a membership for remove, leave
// and dissolve so household shares can be ended in the same transaction.
type householdStore interface {
	FindShareRecipientByEmail(ctx context.Context, email string) (shareRecipient, error)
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

// refuseHouseholdCall keeps households exclusive to a web sign-in: API
// tokens, agent/notebook/export credentials, setup-agent claims and
// agent/export grant sign-ins are refused regardless of change access.
func (s *LeafLabAPIServer) refuseHouseholdCall(ctx context.Context) error {
	return s.refuseWebOnlyCall(ctx, householdWebOnlyRefusalMessage)
}

// logHouseholdInviteRefusal records the operator-visible reason while the
// caller only ever sees the one recipient refusal message.
func (s *LeafLabAPIServer) logHouseholdInviteRefusal(ctx context.Context, reason string, callerID int64) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "household invitation refused",
		"reason", reason, "caller_leaflab_user_id", callerID)
}

// CreateHousehold makes the caller the manager of a new household.
func (s *LeafLabAPIServer) CreateHousehold(ctx context.Context, _ *pb.CreateHouseholdRequest) (*pb.CreateHouseholdResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	household, err := store.CreateHousehold(ctx, callerID)
	if err != nil {
		if errors.Is(err, ErrHouseholdAlreadyJoined) {
			return nil, status.Error(codes.AlreadyExists, "you are already in a household")
		}
		return nil, status.Errorf(codes.Internal, "create household: %v", err)
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household created",
			"household_id", household.HouseholdID, "manager_leaflab_user_id", callerID)
	}
	return &pb.CreateHouseholdResponse{
		HouseholdId: household.HouseholdID,
		Since:       timestamppb.New(household.ValidFrom),
	}, nil
}

// InviteToHousehold invites one user by exact verified sign-in email.
func (s *LeafLabAPIServer) InviteToHousehold(ctx context.Context, req *pb.InviteToHouseholdRequest) (*pb.InviteToHouseholdResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	recipient, err := store.FindShareRecipientByEmail(ctx, strings.TrimSpace(req.GetRecipientEmail()))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "find invitation recipient: %v", err)
	}
	switch {
	case recipient.Matches == 0:
		s.logHouseholdInviteRefusal(ctx, "no_account", callerID)
		return nil, status.Error(codes.InvalidArgument, shareRecipientRefusalMessage)
	case recipient.Matches > 1:
		s.logHouseholdInviteRefusal(ctx, "several_accounts", callerID)
		return nil, status.Error(codes.InvalidArgument, shareRecipientRefusalMessage)
	case !recipient.Verified:
		s.logHouseholdInviteRefusal(ctx, "unverified_email", callerID)
		return nil, status.Error(codes.InvalidArgument, shareRecipientRefusalMessage)
	}

	invitation, err := store.InviteToHousehold(ctx, callerID, recipient.UserID)
	if err != nil {
		switch {
		case errors.Is(err, ErrHouseholdNotManager):
			return nil, status.Error(codes.PermissionDenied, "only the household manager can invite someone to the household")
		case errors.Is(err, ErrHouseholdInviteeInHousehold):
			return nil, status.Error(codes.AlreadyExists, "that person is already in a household")
		case errors.Is(err, ErrHouseholdInvitationAlreadyOpen):
			return nil, status.Error(codes.AlreadyExists, "that person already has a pending invitation to this household")
		default:
			return nil, status.Errorf(codes.Internal, "invite to household: %v", err)
		}
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household invitation created",
			"household_invitation_id", invitation.InvitationID,
			"invitee_leaflab_user_id", recipient.UserID, "caller_leaflab_user_id", callerID)
	}
	return &pb.InviteToHouseholdResponse{
		HouseholdInvitationId: invitation.InvitationID,
		Since:                 timestamppb.New(invitation.ValidFrom),
	}, nil
}

// RespondToInvitation accepts or declines the caller's own invitation.
func (s *LeafLabAPIServer) RespondToInvitation(ctx context.Context, req *pb.RespondToInvitationRequest) (*pb.RespondToInvitationResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if err := store.RespondToInvitation(ctx, req.GetHouseholdInvitationId(), callerID, req.GetAccept()); err != nil {
		switch {
		case errors.Is(err, ErrHouseholdInvitationNotFound):
			return nil, status.Error(codes.NotFound, "household invitation not found")
		case errors.Is(err, ErrHouseholdAlreadyJoined):
			return nil, status.Error(codes.AlreadyExists, "you are already in a household")
		default:
			return nil, status.Errorf(codes.Internal, "respond to household invitation: %v", err)
		}
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household invitation answered",
			"household_invitation_id", req.GetHouseholdInvitationId(),
			"accepted", req.GetAccept(), "caller_leaflab_user_id", callerID)
	}
	return &pb.RespondToInvitationResponse{}, nil
}

// RemoveMember removes one member from the manager's household.
func (s *LeafLabAPIServer) RemoveMember(ctx context.Context, req *pb.RemoveMemberRequest) (*pb.RemoveMemberResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if err := store.RemoveMember(ctx, callerID, req.GetLeaflabUserId()); err != nil {
		switch {
		case errors.Is(err, ErrHouseholdNotManager):
			return nil, status.Error(codes.PermissionDenied, "only the household manager can remove a member")
		case errors.Is(err, ErrHouseholdMemberNotFound):
			return nil, status.Error(codes.NotFound, "household member not found")
		case errors.Is(err, ErrHouseholdManagerNotRemovable):
			return nil, status.Error(codes.FailedPrecondition, "the household manager cannot be removed; the manager leaving dissolves the household")
		default:
			return nil, status.Errorf(codes.Internal, "remove household member: %v", err)
		}
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household member removed",
			"member_leaflab_user_id", req.GetLeaflabUserId(), "caller_leaflab_user_id", callerID)
	}
	return &pb.RemoveMemberResponse{}, nil
}

// CancelInvitation cancels one pending invitation to the manager's household.
func (s *LeafLabAPIServer) CancelInvitation(ctx context.Context, req *pb.CancelInvitationRequest) (*pb.CancelInvitationResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if err := store.CancelInvitation(ctx, callerID, req.GetHouseholdInvitationId()); err != nil {
		switch {
		case errors.Is(err, ErrHouseholdNotManager):
			return nil, status.Error(codes.PermissionDenied, "only the household manager can cancel an invitation")
		case errors.Is(err, ErrHouseholdInvitationNotFound):
			return nil, status.Error(codes.NotFound, "household invitation not found")
		default:
			return nil, status.Errorf(codes.Internal, "cancel household invitation: %v", err)
		}
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household invitation cancelled",
			"household_invitation_id", req.GetHouseholdInvitationId(), "caller_leaflab_user_id", callerID)
	}
	return &pb.CancelInvitationResponse{}, nil
}

// LeaveHousehold leaves the caller's household, dissolving it if manager.
func (s *LeafLabAPIServer) LeaveHousehold(ctx context.Context, _ *pb.LeaveHouseholdRequest) (*pb.LeaveHouseholdResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if err := store.LeaveHousehold(ctx, callerID); err != nil {
		switch {
		case errors.Is(err, ErrNotInHousehold):
			return nil, status.Error(codes.FailedPrecondition, "you are not in a household")
		default:
			return nil, status.Errorf(codes.Internal, "leave household: %v", err)
		}
	}
	if s.logger != nil {
		s.logger.InfoContext(ctx, "household left", "caller_leaflab_user_id", callerID)
	}
	return &pb.LeaveHouseholdResponse{}, nil
}

// GetHousehold returns the caller's household or their own invitation.
func (s *LeafLabAPIServer) GetHousehold(ctx context.Context, _ *pb.GetHouseholdRequest) (*pb.GetHouseholdResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.refuseHouseholdCall(ctx); err != nil {
		return nil, err
	}
	store, err := s.householdStore()
	if err != nil {
		return nil, err
	}
	callerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	if callerID == 0 {
		return &pb.GetHouseholdResponse{}, nil
	}
	view, err := store.GetHousehold(ctx, callerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get household: %v", err)
	}
	resp := &pb.GetHouseholdResponse{
		HasHousehold:       view.Household.HouseholdID != 0,
		HouseholdId:        view.Household.HouseholdID,
		ManagerDisplayName: view.ManagerName,
		CallerIsManager:    view.CallerIsManager,
	}
	for _, m := range view.Members {
		resp.Members = append(resp.Members, &pb.HouseholdMember{
			LeaflabUserId: m.UserID,
			DisplayName:   m.DisplayName,
			IsManager:     m.IsManager,
			Since:         timestamppb.New(m.ValidFrom),
		})
	}
	for _, inv := range view.Invitations {
		resp.Invitations = append(resp.Invitations, householdInvitationToProto(inv))
	}
	if view.OwnInvitation != nil {
		resp.OwnInvitation = householdInvitationToProto(*view.OwnInvitation)
	}
	return resp, nil
}

func householdInvitationToProto(inv HouseholdInvitationRow) *pb.HouseholdInvitation {
	return &pb.HouseholdInvitation{
		HouseholdInvitationId: inv.InvitationID,
		HouseholdId:           inv.HouseholdID,
		InviteeDisplayName:    inv.InviteeDisplayName,
		InviterDisplayName:    inv.InviterDisplayName,
		Since:                 timestamppb.New(inv.ValidFrom),
	}
}

// -- repository -------------------------------------------------------------

func isHouseholdUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// CreateHousehold opens a household managed by managerUserID and opens the
// manager's membership in the same transaction. A user already in a household
// is refused.
func (r *Repository) CreateHousehold(ctx context.Context, managerUserID int64) (Household, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return Household{}, fmt.Errorf("begin create household: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	joined, err := openMembershipExists(ctx, tx, managerUserID)
	if err != nil {
		return Household{}, err
	}
	if joined {
		return Household{}, ErrHouseholdAlreadyJoined
	}

	household := Household{ManagerUserID: managerUserID}
	if err := tx.QueryRow(ctx, `
		INSERT INTO household (created_by_leaflab_user_id)
		VALUES ($1)
		RETURNING household_id, valid_from
	`, managerUserID).Scan(&household.HouseholdID, &household.ValidFrom); err != nil {
		return Household{}, fmt.Errorf("insert household: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $2)
	`, household.HouseholdID, managerUserID); err != nil {
		if isHouseholdUniqueViolation(err) {
			return Household{}, ErrHouseholdAlreadyJoined
		}
		return Household{}, fmt.Errorf("insert household manager: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Household{}, fmt.Errorf("commit create household: %w", err)
	}
	return household, nil
}

// openMembershipExists reports whether userID has an open membership.
func openMembershipExists(ctx context.Context, tx pgx.Tx, userID int64) (bool, error) {
	var joined bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM household_membership
			WHERE leaflab_user_id = $1 AND valid_to IS NULL
		)
	`, userID).Scan(&joined); err != nil {
		return false, fmt.Errorf("check open membership of user %d: %w", userID, err)
	}
	return joined, nil
}

// InviteToHousehold opens an invitation to the manager's household for the
// resolved invitee account, refused while the invitee is in a household.
func (r *Repository) InviteToHousehold(ctx context.Context, managerUserID, inviteeUserID int64) (HouseholdInvitationRow, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return HouseholdInvitationRow{}, fmt.Errorf("begin invite to household: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var householdID int64
	err = tx.QueryRow(ctx, `
		SELECT household_id FROM household_membership
		WHERE leaflab_user_id = $1 AND is_manager AND valid_to IS NULL
	`, managerUserID).Scan(&householdID)
	if errors.Is(err, pgx.ErrNoRows) {
		return HouseholdInvitationRow{}, ErrHouseholdNotManager
	}
	if err != nil {
		return HouseholdInvitationRow{}, fmt.Errorf("find managed household of user %d: %w", managerUserID, err)
	}

	joined, err := openMembershipExists(ctx, tx, inviteeUserID)
	if err != nil {
		return HouseholdInvitationRow{}, err
	}
	if joined {
		return HouseholdInvitationRow{}, ErrHouseholdInviteeInHousehold
	}

	invitation := HouseholdInvitationRow{HouseholdID: householdID, InviteeUserID: inviteeUserID}
	err = tx.QueryRow(ctx, `
		INSERT INTO household_invitation
			(household_id, invitee_leaflab_user_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3)
		RETURNING household_invitation_id, valid_from
	`, householdID, inviteeUserID, managerUserID).Scan(&invitation.InvitationID, &invitation.ValidFrom)
	if err != nil {
		if isHouseholdUniqueViolation(err) {
			return HouseholdInvitationRow{}, ErrHouseholdInvitationAlreadyOpen
		}
		return HouseholdInvitationRow{}, fmt.Errorf("insert household invitation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return HouseholdInvitationRow{}, fmt.Errorf("commit invite to household: %w", err)
	}
	return invitation, nil
}

// RespondToInvitation accepts or declines the invitee's own open invitation.
// The household row is locked before the invitation row so dissolving and
// accepting serialize without a deadlock; the open-membership unique index
// settles concurrent accepts by one user.
func (r *Repository) RespondToInvitation(ctx context.Context, invitationID, inviteeUserID int64, accept bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin respond to household invitation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if !accept {
		tag, err := tx.Exec(ctx, `
			UPDATE household_invitation
			SET valid_to = NOW(), ended_by_leaflab_user_id = $2, outcome = 'declined'
			WHERE household_invitation_id = $1 AND invitee_leaflab_user_id = $2
			  AND valid_to IS NULL
		`, invitationID, inviteeUserID)
		if err != nil {
			return fmt.Errorf("decline household invitation %d: %w", invitationID, err)
		}
		if tag.RowsAffected() == 0 {
			return ErrHouseholdInvitationNotFound
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit decline household invitation %d: %w", invitationID, err)
		}
		return nil
	}

	// Read the invitation's household first, then lock the household so a
	// concurrent dissolve serializes before the invitation row is touched.
	var householdID int64
	err = tx.QueryRow(ctx, `
		SELECT household_id FROM household_invitation
		WHERE household_invitation_id = $1 AND invitee_leaflab_user_id = $2
		  AND valid_to IS NULL
	`, invitationID, inviteeUserID).Scan(&householdID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrHouseholdInvitationNotFound
	}
	if err != nil {
		return fmt.Errorf("read household invitation %d: %w", invitationID, err)
	}
	var householdOpen int64
	err = tx.QueryRow(ctx, `
		SELECT household_id FROM household
		WHERE household_id = $1 AND valid_to IS NULL
		FOR UPDATE
	`, householdID).Scan(&householdOpen)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrHouseholdInvitationNotFound
	}
	if err != nil {
		return fmt.Errorf("lock household %d: %w", householdID, err)
	}
	var inviterID int64
	err = tx.QueryRow(ctx, `
		SELECT created_by_leaflab_user_id FROM household_invitation
		WHERE household_invitation_id = $1 AND invitee_leaflab_user_id = $2
		  AND valid_to IS NULL
		FOR UPDATE
	`, invitationID, inviteeUserID).Scan(&inviterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrHouseholdInvitationNotFound
	}
	if err != nil {
		return fmt.Errorf("lock household invitation %d: %w", invitationID, err)
	}

	joined, err := openMembershipExists(ctx, tx, inviteeUserID)
	if err != nil {
		return err
	}
	if joined {
		return ErrHouseholdAlreadyJoined
	}

	if _, err := tx.Exec(ctx, `
		UPDATE household_invitation
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2, outcome = 'accepted'
		WHERE household_invitation_id = $1 AND valid_to IS NULL
	`, invitationID, inviteeUserID); err != nil {
		return fmt.Errorf("accept household invitation %d: %w", invitationID, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, FALSE, $3)
	`, householdID, inviteeUserID, inviterID); err != nil {
		if isHouseholdUniqueViolation(err) {
			return ErrHouseholdAlreadyJoined
		}
		return fmt.Errorf("insert household membership for user %d: %w", inviteeUserID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit accept household invitation %d: %w", invitationID, err)
	}
	return nil
}

// RemoveMember ends one non-manager member's membership in the manager's
// household through the one membership-ending path.
func (r *Repository) RemoveMember(ctx context.Context, managerUserID, memberUserID int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin remove household member: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	householdID, err := managedHouseholdID(ctx, tx, managerUserID)
	if err != nil {
		return err
	}

	var membershipID int64
	var isManager bool
	err = tx.QueryRow(ctx, `
		SELECT household_membership_id, is_manager FROM household_membership
		WHERE household_id = $1 AND leaflab_user_id = $2 AND valid_to IS NULL
		FOR UPDATE
	`, householdID, memberUserID).Scan(&membershipID, &isManager)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrHouseholdMemberNotFound
	}
	if err != nil {
		return fmt.Errorf("find household member %d: %w", memberUserID, err)
	}
	if isManager {
		return ErrHouseholdManagerNotRemovable
	}
	if err := r.endHouseholdMembership(ctx, tx, membershipID, managerUserID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit remove household member %d: %w", memberUserID, err)
	}
	return nil
}

// managedHouseholdID returns the open household householdID manages.
func managedHouseholdID(ctx context.Context, tx pgx.Tx, managerUserID int64) (int64, error) {
	var householdID int64
	err := tx.QueryRow(ctx, `
		SELECT household_id FROM household_membership
		WHERE leaflab_user_id = $1 AND is_manager AND valid_to IS NULL
	`, managerUserID).Scan(&householdID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrHouseholdNotManager
	}
	if err != nil {
		return 0, fmt.Errorf("find managed household of user %d: %w", managerUserID, err)
	}
	return householdID, nil
}

// CancelInvitation closes one open invitation to the manager's household.
func (r *Repository) CancelInvitation(ctx context.Context, managerUserID, invitationID int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin cancel household invitation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	householdID, err := managedHouseholdID(ctx, tx, managerUserID)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE household_invitation
		SET valid_to = NOW(), ended_by_leaflab_user_id = $3, outcome = 'cancelled'
		WHERE household_invitation_id = $1 AND household_id = $2 AND valid_to IS NULL
	`, invitationID, householdID, managerUserID)
	if err != nil {
		return fmt.Errorf("cancel household invitation %d: %w", invitationID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrHouseholdInvitationNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit cancel household invitation %d: %w", invitationID, err)
	}
	return nil
}

// LeaveHousehold ends the caller's membership; the manager leaving dissolves
// the household, ending every open membership and pending invitation.
func (r *Repository) LeaveHousehold(ctx context.Context, memberUserID int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin leave household: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		membershipID int64
		householdID  int64
		isManager    bool
	)
	err = tx.QueryRow(ctx, `
		SELECT household_membership_id, household_id, is_manager
		FROM household_membership
		WHERE leaflab_user_id = $1 AND valid_to IS NULL
		FOR UPDATE
	`, memberUserID).Scan(&membershipID, &householdID, &isManager)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotInHousehold
	}
	if err != nil {
		return fmt.Errorf("find open membership of user %d: %w", memberUserID, err)
	}

	if !isManager {
		if err := r.endHouseholdMembership(ctx, tx, membershipID, memberUserID); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit leave household: %w", err)
		}
		return nil
	}

	// Dissolve: lock and close the household row, then end every open
	// membership and pending invitation in the same transaction.
	if _, err := tx.Exec(ctx, `
		UPDATE household
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE household_id = $1 AND valid_to IS NULL
	`, householdID, memberUserID); err != nil {
		return fmt.Errorf("dissolve household %d: %w", householdID, err)
	}
	rows, err := tx.Query(ctx, `
		SELECT household_membership_id FROM household_membership
		WHERE household_id = $1 AND valid_to IS NULL
		ORDER BY household_membership_id
		FOR UPDATE
	`, householdID)
	if err != nil {
		return fmt.Errorf("list household memberships to dissolve %d: %w", householdID, err)
	}
	membershipIDs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("collect household memberships to dissolve %d: %w", householdID, err)
	}
	for _, id := range membershipIDs {
		if err := r.endHouseholdMembership(ctx, tx, id, memberUserID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE household_invitation
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2, outcome = 'dissolved'
		WHERE household_id = $1 AND valid_to IS NULL
	`, householdID, memberUserID); err != nil {
		return fmt.Errorf("dissolve household invitations %d: %w", householdID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit dissolve household %d: %w", householdID, err)
	}
	return nil
}

// endHouseholdMembership is the one code path that ends a membership: remove,
// leave and dissolve all close the row here, inside the caller's transaction,
// so household shares can be ended in the same transaction.
func (r *Repository) endHouseholdMembership(ctx context.Context, tx pgx.Tx, membershipID, endedByUserID int64) error {
	if _, err := tx.Exec(ctx, `
		UPDATE household_membership
		SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE household_membership_id = $1 AND valid_to IS NULL
	`, membershipID, endedByUserID); err != nil {
		return fmt.Errorf("end household membership %d: %w", membershipID, err)
	}
	return nil
}

// GetHousehold reads the caller's own household, members and manager, the
// manager's pending invitations, and the caller's own invitation if any.
// Outsiders and users with no account row get an empty view.
func (r *Repository) GetHousehold(ctx context.Context, callerUserID int64) (HouseholdView, error) {
	view := HouseholdView{
		Members:     []HouseholdMemberRow{},
		Invitations: []HouseholdInvitationRow{},
	}

	var (
		membershipID int64
		isManager    bool
	)
	err := r.db.QueryRow(ctx, `
		SELECT hm.household_membership_id, hm.household_id, hm.is_manager,
		       h.created_by_leaflab_user_id, h.valid_from,
		       COALESCE(NULLIF(m.display_name, ''), NULLIF(m.preferred_username, ''), '')
		FROM household_membership hm
		JOIN household h ON h.household_id = hm.household_id AND h.valid_to IS NULL
		JOIN leaflab_user m ON m.leaflab_user_id = h.created_by_leaflab_user_id
		WHERE hm.leaflab_user_id = $1 AND hm.valid_to IS NULL
	`, callerUserID).Scan(&membershipID, &view.Household.HouseholdID, &isManager,
		&view.Household.ManagerUserID, &view.Household.ValidFrom, &view.ManagerName)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// The caller is in no household.
	case err != nil:
		return HouseholdView{}, fmt.Errorf("get household of user %d: %w", callerUserID, err)
	default:
		view.CallerIsManager = isManager
		members, err := r.listHouseholdMembers(ctx, view.Household.HouseholdID)
		if err != nil {
			return HouseholdView{}, err
		}
		view.Members = members
		if isManager {
			invitations, err := r.listHouseholdInvitations(ctx, view.Household.HouseholdID)
			if err != nil {
				return HouseholdView{}, err
			}
			view.Invitations = invitations
		}
	}

	own, found, err := r.ownHouseholdInvitation(ctx, callerUserID)
	if err != nil {
		return HouseholdView{}, err
	}
	if found {
		view.OwnInvitation = &own
	}
	return view, nil
}

// listHouseholdMembers returns the open members of one household, manager
// first, each by display name.
func (r *Repository) listHouseholdMembers(ctx context.Context, householdID int64) ([]HouseholdMemberRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT hm.household_membership_id, hm.household_id, hm.leaflab_user_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), ''),
		       hm.is_manager, hm.valid_from
		FROM household_membership hm
		JOIN leaflab_user u ON u.leaflab_user_id = hm.leaflab_user_id
		WHERE hm.household_id = $1 AND hm.valid_to IS NULL
		ORDER BY hm.is_manager DESC, hm.household_membership_id
	`, householdID)
	if err != nil {
		return nil, fmt.Errorf("list household members %d: %w", householdID, err)
	}
	defer rows.Close()

	out := make([]HouseholdMemberRow, 0)
	for rows.Next() {
		var row HouseholdMemberRow
		if err := rows.Scan(&row.MembershipID, &row.HouseholdID, &row.UserID,
			&row.DisplayName, &row.IsManager, &row.ValidFrom); err != nil {
			return nil, fmt.Errorf("scan household member: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// listHouseholdInvitations returns the open invitations to one household,
// each naming the invitee and who invited them.
func (r *Repository) listHouseholdInvitations(ctx context.Context, householdID int64) ([]HouseholdInvitationRow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT i.household_invitation_id, i.household_id, i.invitee_leaflab_user_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), ''),
		       COALESCE(NULLIF(c.display_name, ''), NULLIF(c.preferred_username, ''), ''),
		       i.valid_from
		FROM household_invitation i
		JOIN leaflab_user u ON u.leaflab_user_id = i.invitee_leaflab_user_id
		JOIN leaflab_user c ON c.leaflab_user_id = i.created_by_leaflab_user_id
		WHERE i.household_id = $1 AND i.valid_to IS NULL
		ORDER BY i.household_invitation_id
	`, householdID)
	if err != nil {
		return nil, fmt.Errorf("list household invitations %d: %w", householdID, err)
	}
	defer rows.Close()

	out := make([]HouseholdInvitationRow, 0)
	for rows.Next() {
		var row HouseholdInvitationRow
		if err := rows.Scan(&row.InvitationID, &row.HouseholdID, &row.InviteeUserID,
			&row.InviteeDisplayName, &row.InviterDisplayName, &row.ValidFrom); err != nil {
			return nil, fmt.Errorf("scan household invitation: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ownHouseholdInvitation returns the caller's own open invitation, if one
// exists, naming who invited them.
func (r *Repository) ownHouseholdInvitation(ctx context.Context, callerUserID int64) (HouseholdInvitationRow, bool, error) {
	var row HouseholdInvitationRow
	err := r.db.QueryRow(ctx, `
		SELECT i.household_invitation_id, i.household_id, i.invitee_leaflab_user_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), ''),
		       COALESCE(NULLIF(c.display_name, ''), NULLIF(c.preferred_username, ''), ''),
		       i.valid_from
		FROM household_invitation i
		JOIN leaflab_user u ON u.leaflab_user_id = i.invitee_leaflab_user_id
		JOIN leaflab_user c ON c.leaflab_user_id = i.created_by_leaflab_user_id
		WHERE i.invitee_leaflab_user_id = $1 AND i.valid_to IS NULL
		ORDER BY i.valid_from, i.household_invitation_id
		LIMIT 1
	`, callerUserID).Scan(&row.InvitationID, &row.HouseholdID, &row.InviteeUserID,
		&row.InviteeDisplayName, &row.InviterDisplayName, &row.ValidFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return HouseholdInvitationRow{}, false, nil
	}
	if err != nil {
		return HouseholdInvitationRow{}, false, fmt.Errorf("own household invitation of user %d: %w", callerUserID, err)
	}
	return row, true, nil
}

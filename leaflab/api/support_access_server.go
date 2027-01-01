package main

// Admin support-access RPCs: starting, ending, reading the admin's active
// access, and finding one user to help without exposing their content.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// supportAccessAPIStore is the persistence surface these RPCs need.
type supportAccessAPIStore interface {
	SupportAccessStore
	FindSupportUsers(ctx context.Context, query string) ([]SupportUser, error)
}

func (s *LeafLabAPIServer) supportAccessStore() (supportAccessAPIStore, error) {
	store, ok := s.repo.(supportAccessAPIStore)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "support access is not available")
	}
	return store, nil
}

// requireSupportAdmin resolves the caller and refuses anyone who is not an
// admin signed in through the web UI's own login client. API tokens, agent
// credentials, grant-client sign-ins and the setup agent are all refused.
func (s *LeafLabAPIServer) requireSupportAdmin(ctx context.Context) (int64, error) {
	callerID, err := s.requireAdmin(ctx)
	if err != nil {
		return 0, err
	}
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok || !IsWebUISignIn(claims) {
		return 0, status.Error(codes.PermissionDenied, "support access requires a web UI sign-in")
	}
	return callerID, nil
}

func supportAccessToProto(a SupportAccess) *pb.SupportAccess {
	out := &pb.SupportAccess{
		SupportAccessId:   a.SupportAccessID,
		AdminUserId:       a.AdminUserID,
		AdminDisplayName:  a.AdminDisplayName,
		TargetUserId:      a.TargetUserID,
		TargetDisplayName: a.TargetDisplayName,
		Reason:            a.Reason,
		StartedAt:         timestamppb.New(a.StartedAt),
		ExpiresAt:         timestamppb.New(a.ExpiresAt),
	}
	if a.EndedAt != nil {
		out.EndedAt = timestamppb.New(*a.EndedAt)
	}
	return out
}

// StartSupportAccess starts a 60-minute view-only support access for an
// admin targeting one user. An admin can hold only one active access at a
// time, and each new access needs its own non-blank reason.
func (s *LeafLabAPIServer) StartSupportAccess(ctx context.Context, req *pb.StartSupportAccessRequest) (*pb.StartSupportAccessResponse, error) {
	callerID, err := s.requireSupportAdmin(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.supportAccessStore()
	if err != nil {
		return nil, err
	}

	reason := strings.TrimSpace(req.GetReason())
	if reason == "" {
		return nil, status.Error(codes.InvalidArgument, "a reason is required to start support access")
	}
	if req.GetTargetUserId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "target_user_id is required")
	}

	exists, err := s.repo.LeafLabUserExists(ctx, req.GetTargetUserId())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "check target user: %v", err)
	}
	if !exists {
		return nil, status.Errorf(codes.NotFound, "user %d not found", req.GetTargetUserId())
	}

	active, found, err := store.Active(ctx, callerID, s.now())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "check active support access: %v", err)
	}
	if found && active.Active(s.now()) {
		return nil, status.Error(codes.FailedPrecondition, "end the active support access before starting a new one")
	}

	access, err := store.Create(ctx, callerID, req.GetTargetUserId(), reason)
	if err != nil {
		if errors.Is(err, ErrSupportAccessReasonRequired) {
			return nil, status.Error(codes.InvalidArgument, "a reason is required to start support access")
		}
		return nil, status.Errorf(codes.Internal, "start support access: %v", err)
	}

	s.logger.Info("support access started",
		"support_access_id", access.SupportAccessID,
		"admin_user_id", callerID,
		"target_user_id", access.TargetUserID)
	return &pb.StartSupportAccessResponse{SupportAccess: supportAccessToProto(access)}, nil
}

// EndSupportAccess ends the admin's active support access early. An access
// that does not exist, belongs to another admin, has already ended or has
// expired answers NotFound.
func (s *LeafLabAPIServer) EndSupportAccess(ctx context.Context, req *pb.EndSupportAccessRequest) (*pb.EndSupportAccessResponse, error) {
	callerID, err := s.requireSupportAdmin(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.supportAccessStore()
	if err != nil {
		return nil, err
	}
	if req.GetSupportAccessId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "support_access_id is required")
	}

	if err := store.End(ctx, req.GetSupportAccessId(), callerID); err != nil {
		if errors.Is(err, ErrSupportAccessNotFound) {
			return nil, status.Errorf(codes.NotFound, "support access %d not found", req.GetSupportAccessId())
		}
		return nil, status.Errorf(codes.Internal, "end support access: %v", err)
	}

	s.logger.Info("support access ended",
		"support_access_id", req.GetSupportAccessId(),
		"admin_user_id", callerID)
	return &pb.EndSupportAccessResponse{}, nil
}

// GetActiveSupportAccess returns the admin's active support access, if any.
func (s *LeafLabAPIServer) GetActiveSupportAccess(ctx context.Context, _ *pb.GetActiveSupportAccessRequest) (*pb.GetActiveSupportAccessResponse, error) {
	callerID, err := s.requireSupportAdmin(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.supportAccessStore()
	if err != nil {
		return nil, err
	}

	active, found, err := store.Active(ctx, callerID, s.now())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get active support access: %v", err)
	}
	if !found || !active.Active(s.now()) {
		return &pb.GetActiveSupportAccessResponse{}, nil
	}
	return &pb.GetActiveSupportAccessResponse{SupportAccess: supportAccessToProto(active)}, nil
}

// FindSupportUsers offers matching users by exact, case-insensitive name,
// email, board name or device id. It never returns board names or user
// content, and offers no prefix or substring suggestions.
func (s *LeafLabAPIServer) FindSupportUsers(ctx context.Context, req *pb.FindSupportUsersRequest) (*pb.FindSupportUsersResponse, error) {
	if _, err := s.requireSupportAdmin(ctx); err != nil {
		return nil, err
	}
	store, err := s.supportAccessStore()
	if err != nil {
		return nil, err
	}

	query := strings.TrimSpace(req.GetQuery())
	if query == "" {
		return &pb.FindSupportUsersResponse{}, nil
	}
	matches, err := store.FindSupportUsers(ctx, query)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "find support users: %v", err)
	}

	users := make([]*pb.SupportUser, 0, len(matches))
	for _, u := range matches {
		users = append(users, &pb.SupportUser{
			LeaflabUserId: u.UserID,
			DisplayName:   u.DisplayName,
			Email:         u.Email,
		})
	}
	return &pb.FindSupportUsersResponse{Users: users}, nil
}

// FindSupportUsers matches users by exact, case-insensitive name, email or a
// board they currently own (board name or device id), returning user
// identity only.
func (r *Repository) FindSupportUsers(ctx context.Context, query string) ([]SupportUser, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT u.leaflab_user_id,
		       COALESCE(NULLIF(u.display_name, ''), NULLIF(u.preferred_username, ''), ''),
		       COALESCE(u.email, '')
		FROM leaflab_user u
		WHERE lower(COALESCE(u.display_name, '')) = lower($1)
		   OR lower(COALESCE(u.preferred_username, '')) = lower($1)
		   OR lower(COALESCE(u.email, '')) = lower($1)
		   OR EXISTS (
		       SELECT 1
		       FROM board_owner_history boh
		       JOIN board b ON b.board_id = boh.board_id
		       WHERE boh.leaflab_user_id = u.leaflab_user_id
		         AND boh.valid_to IS NULL
		         AND (lower(COALESCE(b.name, '')) = lower($1)
		              OR lower(b.device_id) = lower($1))
		   )
		ORDER BY u.leaflab_user_id
	`, query)
	if err != nil {
		return nil, fmt.Errorf("find support users: %w", err)
	}
	defer rows.Close()

	var users []SupportUser
	for rows.Next() {
		var u SupportUser
		if err := rows.Scan(&u.UserID, &u.DisplayName, &u.Email); err != nil {
			return nil, fmt.Errorf("scan support user: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate support users: %w", err)
	}
	return users, nil
}

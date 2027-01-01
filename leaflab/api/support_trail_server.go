package main

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// supportTrailStore is the subset of SupportAccessStore the owner's own
// support trail RPCs read and update.
type supportTrailStore interface {
	ListTrail(ctx context.Context, targetUserID int64) ([]SupportTrailEntry, error)
	LastOpened(ctx context.Context, targetUserID int64) (time.Time, bool, error)
	MarkOpened(ctx context.Context, targetUserID int64, at time.Time) error
}

// supportTrailStore returns the repository's support trail surface, or an
// internal error when the store is unavailable.
func (s *LeafLabAPIServer) supportTrailStore() (supportTrailStore, error) {
	store, ok := s.repo.(supportTrailStore)
	if !ok {
		return nil, status.Error(codes.Internal, "support trail store unavailable")
	}
	return store, nil
}

// requireOwnSupportTrailCaller resolves the signed-in web UI caller for the
// owner's own trail; no API token or other credential may read or mark it.
func (s *LeafLabAPIServer) requireOwnSupportTrailCaller(ctx context.Context) (int64, error) {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok || !IsWebUISignIn(claims) {
		return 0, status.Error(codes.PermissionDenied, "support trail requires web UI sign-in")
	}
	return s.callerUserID(ctx)
}

func supportViewKindToProto(kind SupportViewKind) pb.SupportViewKind {
	switch kind {
	case SupportViewBoard:
		return pb.SupportViewKind_SUPPORT_VIEW_KIND_BOARD
	case SupportViewSensor:
		return pb.SupportViewKind_SUPPORT_VIEW_KIND_SENSOR
	case SupportViewLocation:
		return pb.SupportViewKind_SUPPORT_VIEW_KIND_LOCATION
	default:
		return pb.SupportViewKind_SUPPORT_VIEW_KIND_UNSPECIFIED
	}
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

func supportTrailEntryToProto(entry SupportTrailEntry) *pb.SupportTrailEntry {
	out := &pb.SupportTrailEntry{
		SupportAccess: supportAccessToProto(entry.Access),
		Views:         make([]*pb.SupportAccessView, 0, len(entry.Views)),
	}
	for _, v := range entry.Views {
		out.Views = append(out.Views, &pb.SupportAccessView{
			ViewKind: supportViewKindToProto(v.Kind),
			ItemId:   v.ItemID,
			Name:     v.Name,
			ViewedAt: timestamppb.New(v.ViewedAt),
		})
	}
	return out
}

// ListSupportTrail returns the caller's own support trail, newest first.
func (s *LeafLabAPIServer) ListSupportTrail(ctx context.Context, _ *pb.ListSupportTrailRequest) (*pb.ListSupportTrailResponse, error) {
	userID, err := s.requireOwnSupportTrailCaller(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.supportTrailStore()
	if err != nil {
		return nil, err
	}
	entries, err := store.ListTrail(ctx, userID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list support trail: %v", err)
	}
	openedAt, hasOpened, err := store.LastOpened(ctx, userID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read support trail last opened: %v", err)
	}
	resp := &pb.ListSupportTrailResponse{
		Entries: make([]*pb.SupportTrailEntry, 0, len(entries)),
	}
	for _, entry := range entries {
		resp.Entries = append(resp.Entries, supportTrailEntryToProto(entry))
	}
	if hasOpened {
		resp.LastOpenedAt = timestamppb.New(openedAt)
	}
	return resp, nil
}

// GetSupportNotice reports whether the caller has a support access or view
// newer than their last opening of the trail list. Only the entries that
// carry something new are returned, so the notice can say whether an access
// is still ongoing.
func (s *LeafLabAPIServer) GetSupportNotice(ctx context.Context, _ *pb.GetSupportNoticeRequest) (*pb.GetSupportNoticeResponse, error) {
	userID, err := s.requireOwnSupportTrailCaller(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.supportTrailStore()
	if err != nil {
		return nil, err
	}
	entries, err := store.ListTrail(ctx, userID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list support trail: %v", err)
	}
	openedAt, hasOpened, err := store.LastOpened(ctx, userID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read support trail last opened: %v", err)
	}

	resp := &pb.GetSupportNoticeResponse{
		Entries: make([]*pb.SupportTrailEntry, 0),
	}
	if hasOpened {
		resp.LastOpenedAt = timestamppb.New(openedAt)
	}

	var cutoff time.Time
	if hasOpened {
		cutoff = openedAt
	}
	for _, entry := range entries {
		fresh := !hasOpened || entry.Access.StartedAt.After(cutoff)
		for _, v := range entry.Views {
			if !hasOpened || v.ViewedAt.After(cutoff) {
				fresh = true
				break
			}
		}
		if !fresh {
			continue
		}
		resp.HasNotice = true
		resp.Entries = append(resp.Entries, supportTrailEntryToProto(entry))
	}
	return resp, nil
}

// MarkSupportTrailOpened records that the caller opened their trail list.
func (s *LeafLabAPIServer) MarkSupportTrailOpened(ctx context.Context, _ *pb.MarkSupportTrailOpenedRequest) (*pb.MarkSupportTrailOpenedResponse, error) {
	userID, err := s.requireOwnSupportTrailCaller(ctx)
	if err != nil {
		return nil, err
	}
	store, err := s.supportTrailStore()
	if err != nil {
		return nil, err
	}
	openedAt := s.now().UTC()
	if err := store.MarkOpened(ctx, userID, openedAt); err != nil {
		return nil, status.Errorf(codes.Internal, "mark support trail opened: %v", err)
	}
	return &pb.MarkSupportTrailOpenedResponse{OpenedAt: timestamppb.New(openedAt)}, nil
}

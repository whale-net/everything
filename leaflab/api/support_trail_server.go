package main

import (
	"context"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

// ListSupportTrail returns the caller's own support trail, newest first.
func (s *LeafLabAPIServer) ListSupportTrail(ctx context.Context, _ *pb.ListSupportTrailRequest) (*pb.ListSupportTrailResponse, error) {
	return nil, status.Error(codes.Unimplemented, "support trail not implemented")
}

// GetSupportNotice reports whether the caller has a support access or view
// newer than their last opening of the trail list.
func (s *LeafLabAPIServer) GetSupportNotice(ctx context.Context, _ *pb.GetSupportNoticeRequest) (*pb.GetSupportNoticeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "support notice not implemented")
}

// MarkSupportTrailOpened records that the caller opened their trail list.
func (s *LeafLabAPIServer) MarkSupportTrailOpened(ctx context.Context, _ *pb.MarkSupportTrailOpenedRequest) (*pb.MarkSupportTrailOpenedResponse, error) {
	return nil, status.Error(codes.Unimplemented, "support trail mark opened not implemented")
}

package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// userSettingsStore is the subset of *Repository methods used by user settings RPCs.
type userSettingsStore interface {
	GetUserTimeZone(ctx context.Context, userID int64) (string, error)
	SetUserTimeZone(ctx context.Context, userID int64, zone string) error
}

// GetUserTimeZone returns the user's saved IANA time zone, or "" when unset (NULL).
func (r *Repository) GetUserTimeZone(ctx context.Context, userID int64) (string, error) {
	var zone *string
	err := r.db.QueryRow(ctx, `
		SELECT time_zone
		FROM leaflab_user
		WHERE leaflab_user_id = $1
	`, userID).Scan(&zone)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if zone == nil {
		return "", nil
	}
	return *zone, nil
}

// SetUserTimeZone stores the user's IANA time zone; "" stores NULL to clear it.
func (r *Repository) SetUserTimeZone(ctx context.Context, userID int64, zone string) error {
	var val *string
	if zone != "" {
		val = &zone
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE leaflab_user
		SET time_zone = $2
		WHERE leaflab_user_id = $1
	`, userID, val)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// GetUserSettings returns the calling user's persisted settings.
// A caller with no leaflab_user row receives an empty time_zone.
func (s *LeafLabAPIServer) GetUserSettings(ctx context.Context, _ *pb.GetUserSettingsRequest) (*pb.GetUserSettingsResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	userID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	if userID == 0 {
		return &pb.GetUserSettingsResponse{}, nil
	}

	zone, err := s.repo.GetUserTimeZone(ctx, userID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get user time zone: %v", err)
	}
	return &pb.GetUserSettingsResponse{TimeZone: zone}, nil
}

// SetUserTimeZone sets or clears the calling user's persisted time zone.
// Empty string clears it; any unrecognised name (including "Local") returns InvalidArgument.
func (s *LeafLabAPIServer) SetUserTimeZone(ctx context.Context, req *pb.SetUserTimeZoneRequest) (*pb.SetUserTimeZoneResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	userID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}

	zone := req.TimeZone
	if zone != "" {
		if _, err := loadZone(zone); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}

	if err := s.repo.SetUserTimeZone(ctx, userID, zone); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Error(codes.PermissionDenied, "caller has no leaflab_user row")
		}
		return nil, status.Errorf(codes.Internal, "set user time zone: %v", err)
	}
	return &pb.SetUserTimeZoneResponse{TimeZone: zone}, nil
}

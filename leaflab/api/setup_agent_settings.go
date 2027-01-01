package main

// setup_agent_settings.go is the per-user setting that allows the setup agent
// to change this user's LeafLab configuration. Off by default; only the user
// signed in to the web UI with their own OIDC token can change it.

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// setupAgentSettingsStore is the subset of *Repository methods used by the
// setup-agent change setting RPCs and the enforcement helper.
type setupAgentSettingsStore interface {
	GetSetupAgentChangesEnabled(ctx context.Context, userID int64) (bool, error)
	SetSetupAgentChangesEnabled(ctx context.Context, userID int64, enabled bool) error
}

// GetSetupAgentChangesEnabled returns whether userID has allowed the setup
// agent to change their configuration. Defaults to false when no row exists.
func (r *Repository) GetSetupAgentChangesEnabled(ctx context.Context, userID int64) (bool, error) {
	var enabled bool
	err := r.db.QueryRow(ctx, `
		SELECT setup_agent_changes_enabled
		FROM leaflab_user
		WHERE leaflab_user_id = $1
	`, userID).Scan(&enabled)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return enabled, nil
}

// SetSetupAgentChangesEnabled stores userID's setup-agent change setting.
func (r *Repository) SetSetupAgentChangesEnabled(ctx context.Context, userID int64, enabled bool) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE leaflab_user
		SET setup_agent_changes_enabled = $2
		WHERE leaflab_user_id = $1
	`, userID, enabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// refuseSetupAgentSettingsCaller keeps the setting off-limits to whagent
// claims, API tokens and agent credentials even if a handler is reached
// without the gRPC auth interceptor.
func refuseSetupAgentSettingsCaller(ctx context.Context, action string) error {
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		return status.Errorf(codes.PermissionDenied, "an agent cannot %s; use LeafLab's pages instead", action)
	}
	if claims, ok := grpcauth.ClaimsFromContext(ctx); ok && claims.Issuer == apitoken.Issuer {
		return status.Errorf(codes.PermissionDenied, "no API token or agent credential can %s, whatever its owner's roles", action)
	}
	return nil
}

// GetSetupAgentSettings returns the calling user's setup-agent change setting.
func (s *LeafLabAPIServer) GetSetupAgentSettings(ctx context.Context, _ *pb.GetSetupAgentSettingsRequest) (*pb.GetSetupAgentSettingsResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseSetupAgentSettingsCaller(ctx, "read the setup-agent change setting"); err != nil {
		return nil, err
	}
	userID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	if userID == 0 {
		return &pb.GetSetupAgentSettingsResponse{}, nil
	}

	enabled, err := s.setupAgentChangesAllowed(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &pb.GetSetupAgentSettingsResponse{SetupAgentChangesEnabled: enabled}, nil
}

// SetSetupAgentChanges sets the calling user's setup-agent change setting.
func (s *LeafLabAPIServer) SetSetupAgentChanges(ctx context.Context, req *pb.SetSetupAgentChangesRequest) (*pb.SetSetupAgentChangesResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := refuseSetupAgentSettingsCaller(ctx, "change the setup-agent change setting"); err != nil {
		return nil, err
	}
	userID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}

	if err := s.repo.SetSetupAgentChangesEnabled(ctx, userID, req.GetEnabled()); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Error(codes.PermissionDenied, "caller has no leaflab_user row")
		}
		return nil, status.Errorf(codes.Internal, "set setup-agent changes: %v", err)
	}
	return &pb.SetSetupAgentChangesResponse{SetupAgentChangesEnabled: req.GetEnabled()}, nil
}

// setupAgentChangesAllowed reports whether the setup agent may change userID's
// LeafLab configuration, reading the setting from the database on every call.
func (s *LeafLabAPIServer) setupAgentChangesAllowed(ctx context.Context, userID int64) (bool, error) {
	enabled, err := s.repo.GetSetupAgentChangesEnabled(ctx, userID)
	if err != nil {
		return false, status.Errorf(codes.Internal, "get setup-agent change setting: %v", err)
	}
	return enabled, nil
}

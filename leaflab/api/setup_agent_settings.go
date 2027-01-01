package main

// setup_agent_settings.go is the per-user setting that allows the setup agent
// to change this user's LeafLab configuration. Off by default; only the user
// signed in to the web UI with their own OIDC token can change it.

import (
	"context"
	"errors"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// errSetupAgentSettingsNotImplemented marks the scaffold stubs until the
// behaviour lands.
var errSetupAgentSettingsNotImplemented = errors.New("setup-agent settings: not implemented")

// setupAgentSettingsStore is the subset of *Repository methods used by the
// setup-agent change setting RPCs and the enforcement helper.
type setupAgentSettingsStore interface {
	GetSetupAgentChangesEnabled(ctx context.Context, userID int64) (bool, error)
	SetSetupAgentChangesEnabled(ctx context.Context, userID int64, enabled bool) error
}

// GetSetupAgentChangesEnabled returns whether userID has allowed the setup
// agent to change their configuration. Defaults to false when no row exists.
func (r *Repository) GetSetupAgentChangesEnabled(ctx context.Context, userID int64) (bool, error) {
	return false, errSetupAgentSettingsNotImplemented
}

// SetSetupAgentChangesEnabled stores userID's setup-agent change setting.
func (r *Repository) SetSetupAgentChangesEnabled(ctx context.Context, userID int64, enabled bool) error {
	return errSetupAgentSettingsNotImplemented
}

// GetSetupAgentSettings returns the calling user's setup-agent change setting.
func (s *LeafLabAPIServer) GetSetupAgentSettings(ctx context.Context, _ *pb.GetSetupAgentSettingsRequest) (*pb.GetSetupAgentSettingsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetSetupAgentSettings not implemented")
}

// SetSetupAgentChanges sets the calling user's setup-agent change setting.
func (s *LeafLabAPIServer) SetSetupAgentChanges(ctx context.Context, req *pb.SetSetupAgentChangesRequest) (*pb.SetSetupAgentChangesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "SetSetupAgentChanges not implemented")
}

// setupAgentChangesAllowed reports whether the setup agent may change userID's
// LeafLab configuration, reading the setting from the database on every call.
func (s *LeafLabAPIServer) setupAgentChangesAllowed(ctx context.Context, userID int64) (bool, error) {
	return false, errSetupAgentSettingsNotImplemented
}

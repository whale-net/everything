package handlers

import (
	"context"

	"github.com/whale-net/everything/manmanv2/api/repository"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetActionScope returns an owner's action list; at config level it includes
// inherited game actions with their overlay.
func (h *ActionHandler) GetActionScope(ctx context.Context, req *pb.GetActionScopeRequest) (*pb.GetActionScopeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetActionScope not implemented")
}

// SaveActionScope atomically replaces an owner's action list and overlay.
func (h *ActionHandler) SaveActionScope(ctx context.Context, req *pb.SaveActionScopeRequest) (*pb.SaveActionScopeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "SaveActionScope not implemented")
}

// actionScopeKeyFromProto validates level and entity_id into a scope key.
func actionScopeKeyFromProto(level string, entityID int64) (repository.ActionScopeKey, error) {
	return repository.ActionScopeKey{}, status.Error(codes.Unimplemented, "not implemented")
}

// actionScopeToProto converts a stored action scope to its wire form.
func (h *ActionHandler) actionScopeToProto(scope *repository.ActionScope) *pb.ActionScope {
	return nil
}

// actionScopeEntriesFromProto converts a save request into repository
// entries, rejecting duplicate own-action names.
func actionScopeEntriesFromProto(req *pb.SaveActionScopeRequest) ([]*repository.ActionScopeEntry, error) {
	return nil, status.Error(codes.Unimplemented, "not implemented")
}

// actionScopeSaveError maps a repository save error to a gRPC status.
func actionScopeSaveError(err error) error {
	return status.Errorf(codes.Internal, "failed to save action scope: %v", err)
}

package handlers

import (
	"context"
	"testing"

	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The scope save/load RPCs are contract-only until their handlers land.
func TestScopeRPCsUnimplemented(t *testing.T) {
	s := &APIServer{}
	ctx := context.Background()
	calls := map[string]func() error{
		"GetConfigurationPatchScope": func() error {
			_, err := s.GetConfigurationPatchScope(ctx, &pb.GetConfigurationPatchScopeRequest{})
			return err
		},
		"SaveConfigurationPatchScope": func() error {
			_, err := s.SaveConfigurationPatchScope(ctx, &pb.SaveConfigurationPatchScopeRequest{})
			return err
		},
		"GetGameConfigVolumeScope": func() error {
			_, err := s.GetGameConfigVolumeScope(ctx, &pb.GetGameConfigVolumeScopeRequest{})
			return err
		},
		"SaveGameConfigVolumeScope": func() error {
			_, err := s.SaveGameConfigVolumeScope(ctx, &pb.SaveGameConfigVolumeScopeRequest{})
			return err
		},
		"GetActionScope": func() error {
			_, err := s.GetActionScope(ctx, &pb.GetActionScopeRequest{})
			return err
		},
		"SaveActionScope": func() error {
			_, err := s.SaveActionScope(ctx, &pb.SaveActionScopeRequest{})
			return err
		},
	}
	for name, call := range calls {
		if got := status.Code(call()); got != codes.Unimplemented {
			t.Errorf("%s: code = %v, want Unimplemented", name, got)
		}
	}
}

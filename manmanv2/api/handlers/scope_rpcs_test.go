package handlers

import (
	"context"
	"testing"

	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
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

// A stale save surfaces ScopeConflict as a FAILED_PRECONDITION status detail
// that survives the wire with its current content intact.
func TestScopeConflictStatusDetailRoundTrip(t *testing.T) {
	conflict := &pb.ScopeConflict{
		CurrentVersion: 7,
		SavedBy:        "alice",
		SavedAt:        1700000000,
		CurrentContent: &pb.ScopeConflict_PatchScope{PatchScope: &pb.ConfigurationPatchScope{
			StrategyId: 3, Level: "game_config", EntityId: 9, Version: 7,
			Patches: []*pb.ScopedConfigurationPatch{{PatchId: 1, PatchContent: "a=1"}},
		}},
	}
	st, err := status.New(codes.FailedPrecondition, "scope version is stale").WithDetails(conflict)
	if err != nil {
		t.Fatalf("WithDetails: %v", err)
	}
	wire, err := proto.Marshal(st.Proto())
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	var decoded spb.Status
	if err := proto.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	got := status.FromProto(&decoded)
	if got.Code() != codes.FailedPrecondition {
		t.Fatalf("code = %v, want FailedPrecondition", got.Code())
	}
	details := got.Details()
	if len(details) != 1 {
		t.Fatalf("details = %d, want 1", len(details))
	}
	gotConflict, ok := details[0].(*pb.ScopeConflict)
	if !ok {
		t.Fatalf("detail type = %T, want *ScopeConflict", details[0])
	}
	if !proto.Equal(gotConflict, conflict) {
		t.Errorf("conflict = %v, want %v", gotConflict, conflict)
	}
}

// Patch content keeps leading and trailing whitespace across marshal/unmarshal.
func TestScopedPatchContentPreservedByteForByte(t *testing.T) {
	content := "\n  \tkey = value  \r\n\n"
	req := &pb.SaveConfigurationPatchScopeRequest{
		StrategyId: 1, Level: "server_game_config", EntityId: 2, ExpectedVersion: 4,
		Patches: []*pb.ScopedConfigurationPatch{{
			PatchContent: content, PatchOrder: 2, Disabled: true, Label: "l",
			VolumeId: 5, PathOverride: "cfg/x.ini",
		}},
	}
	wire, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got pb.SaveConfigurationPatchScopeRequest
	if err := proto.Unmarshal(wire, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Patches[0].PatchContent != content {
		t.Errorf("content = %q, want %q", got.Patches[0].PatchContent, content)
	}
	if !proto.Equal(&got, req) {
		t.Errorf("request = %v, want %v", &got, req)
	}
}

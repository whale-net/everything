package cmd

import (
	"context"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func TestExecuteReportProgress_AwaitingApproval(t *testing.T) {
	fake := &FakeReleaseRegistryClient{
		ReportTargetProgressFn: func(ctx context.Context, in *pb.ReportTargetProgressRequest, opts ...grpc.CallOption) (*pb.ReportTargetProgressResponse, error) {
			return &pb.ReportTargetProgressResponse{Signaled: true}, nil
		},
	}
	if err := ExecuteReportProgress(context.Background(), "run-1", 9, "leaflab-fw", "awaiting_approval", fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.ReportTargetProgressCalls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.ReportTargetProgressCalls))
	}
	c := fake.ReportTargetProgressCalls[0]
	if c.GetState() != pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_AWAITING_APPROVAL ||
		c.GetKind() != pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE || c.GetOwnerFullName() != "leaflab-fw" {
		t.Errorf("unexpected request %v", c)
	}
}

func TestExecuteReportProgress_SkipsAndRejects(t *testing.T) {
	fake := &FakeReleaseRegistryClient{}
	if err := ExecuteReportProgress(context.Background(), "", 0, "x", "building", fake); err != nil || len(fake.ReportTargetProgressCalls) != 0 {
		t.Errorf("empty run id must skip: err=%v calls=%d", err, len(fake.ReportTargetProgressCalls))
	}
	if err := ExecuteReportProgress(context.Background(), "r", 0, "x", "bogus", fake); err == nil {
		t.Error("bogus state must error")
	}
	if err := ExecuteReportProgress(context.Background(), "r", 0, "", "building", fake); err == nil {
		t.Error("missing owner must error")
	}
}

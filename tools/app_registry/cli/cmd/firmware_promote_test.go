package cmd

import (
	"bytes"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func fwBuild(n int64, id string) *pb.FirmwareArtifact {
	return &pb.FirmwareArtifact{BuildNumber: n, Artifact: &pb.Artifact{ArtifactId: id, Version: "v" + id}}
}

func TestFirmwareRowsAndRender(t *testing.T) {
	builds := []*pb.FirmwareArtifact{fwBuild(1, "a"), fwBuild(2, "b"), fwBuild(3, "c"), fwBuild(4, "d")}
	promos := []*pb.Promotion{
		{ArtifactId: "a", EnvironmentKey: "prod"},
		{ArtifactId: "c", EnvironmentKey: "prod"},
		{ArtifactId: "a", EnvironmentKey: "prod", AntiRollbackAcknowledged: true, AntiRollbackAcknowledgedBy: "alice"},
		{ArtifactId: "b", EnvironmentKey: "dev"},
	}
	rows, ratchet := buildFirmwareRows(builds, promos)
	if ratchet != 3 {
		t.Fatalf("ratchet = %d, want 3", ratchet)
	}
	var buf bytes.Buffer
	if err := renderFirmwareRows(&buf, rows, ratchet); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"built, not promoted", "below prod ratchet (build 3)", "acknowledged by alice", "dev"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if rows[3].BelowRatchet || !rows[0].BelowRatchet || len(rows[3].Envs) != 0 {
		t.Errorf("unexpected rows: %+v", rows)
	}
}

func TestWrapNotRecorded(t *testing.T) {
	err := wrapNotRecorded(status.Error(codes.NotFound, "x"), "d/app", 7)
	if err == nil || !strings.Contains(err.Error(), "not recorded") || !strings.Contains(err.Error(), "firmware list d/app") {
		t.Fatalf("got %v", err)
	}
	other := status.Error(codes.FailedPrecondition, "ratchet build 5")
	if wrapNotRecorded(other, "d/app", 7) != other {
		t.Fatal("non-NotFound must pass through")
	}
}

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

func TestWrapRollbackErr(t *testing.T) {
	fp := status.Error(codes.FailedPrecondition, "below ratchet build 5")
	got := wrapRollbackErr(fp, "d/app", false)
	if !strings.Contains(got.Error(), "ratchet build 5") || !strings.Contains(got.Error(), "--acknowledge-anti-rollback") {
		t.Fatalf("got %v", got)
	}
	if wrapRollbackErr(fp, "d/app", true) != fp {
		t.Fatal("with ack the error must pass through unchanged")
	}
	nf := wrapRollbackErr(status.Error(codes.NotFound, "none"), "d/app", false)
	if !strings.Contains(nf.Error(), "not recorded") || !strings.Contains(nf.Error(), "firmware list d/app") {
		t.Fatalf("got %v", nf)
	}
	if wrapRollbackErr(status.Error(codes.Internal, "boom"), "d/app", false).Error() != status.Error(codes.Internal, "boom").Error() {
		t.Fatal("other errors pass through")
	}
}

func TestBuildFirmwareRowsNoProdAndOrdering(t *testing.T) {
	builds := []*pb.FirmwareArtifact{fwBuild(2, "b"), fwBuild(1, "a")}
	promos := []*pb.Promotion{{ArtifactId: "b", EnvironmentKey: "dev"}, {ArtifactId: "zzz", EnvironmentKey: "prod"}}
	rows, ratchet := buildFirmwareRows(builds, promos)
	if ratchet != 0 {
		t.Fatalf("dev-only promotions must not set a ratchet, got %d", ratchet)
	}
	if rows[0].Build != 1 || rows[1].Build != 2 || rows[0].BelowRatchet || rows[1].BelowRatchet {
		t.Fatalf("rows = %+v", rows)
	}
	var buf bytes.Buffer
	_ = renderFirmwareRows(&buf, rows, ratchet)
	if strings.Contains(buf.String(), "ratchet") || strings.Count(buf.String(), "built, not promoted") != 1 {
		t.Errorf("unexpected output:\n%s", buf.String())
	}
}

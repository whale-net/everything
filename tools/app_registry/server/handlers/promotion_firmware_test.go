package handlers

import (
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func firmwareFixture(t *testing.T) (*promotionFixture, *pb.Artifact) {
	t.Helper()
	f := newPromotionFixture(t)
	if _, err := f.app.ReconcileApps(authedCtx(), &pb.ReconcileAppsRequest{
		Manifests:      manifestSet([]*appmetapb.AppManifest{oneApp("leaflab", "fw")}, nil),
		IdempotencyKey: "fw-app",
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := f.art.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwReq(5, "aa"))
	if err != nil {
		t.Fatal(err)
	}
	return f, resp.Artifact
}

func TestPromote_Firmware_RejectedNamingKind(t *testing.T) {
	f, art := firmwareFixture(t)
	req := promoteReq("dev", "leaflab-fw", pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE, "promo-fw")
	req.Version = art.Version
	_, err := f.promo.Promote(authedCtx(), req)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "FIRMWARE") {
		t.Fatalf("want FailedPrecondition naming FIRMWARE, got %v", err)
	}
	req.DryRun = true
	if _, err := f.promo.Promote(authedCtx(), req); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("dry run must also reject, got %v", err)
	}
}

func TestRollback_Firmware_RejectedNamingKind(t *testing.T) {
	f, _ := firmwareFixture(t)
	_, err := f.promo.Rollback(authedCtx(), &pb.RollbackRequest{
		EnvironmentKey: "dev", OwnerFullName: "leaflab-fw",
		Kind: pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE, IdempotencyKey: "rb-fw",
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "FIRMWARE") {
		t.Fatalf("want FailedPrecondition naming FIRMWARE, got %v", err)
	}
}

// Image promote and rollback are unaffected by the firmware guard.
func TestPromoteRollback_ImageUnchangedByFirmwareGuard(t *testing.T) {
	f := newPromotionFixture(t)
	if _, err := f.promo.Promote(authedCtx(), promoteReq("dev", "demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "p-img")); err != nil {
		t.Fatalf("image promote: %v", err)
	}
	_, err := f.promo.Rollback(authedCtx(), &pb.RollbackRequest{
		EnvironmentKey: "dev", OwnerFullName: "demo-image-app",
		Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, IdempotencyKey: "rb-img",
	})
	if status.Code(err) != codes.FailedPrecondition || strings.Contains(err.Error(), "FIRMWARE") {
		t.Fatalf("image rollback with no prior should be the generic no-prior error, got %v", err)
	}
}

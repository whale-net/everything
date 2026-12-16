package handlers

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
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

func recordFwBuild(t *testing.T, f *promotionFixture, build int64, sha string) {
	t.Helper()
	if _, err := f.art.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwReq(build, sha)); err != nil {
		t.Fatal(err)
	}
}

func fwPromote(f *promotionFixture, env string, build int, key string, opts ...func(*pb.PromoteRequest)) (*pb.PromoteResponse, error) {
	req := promoteReq(env, "leaflab-fw", pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE, key, withReason("ship"))
	req.Version = fmt.Sprintf("b%d", build)
	for _, o := range opts {
		o(req)
	}
	return f.promo.Promote(authedCtx(), req)
}

func fwProdFixture(t *testing.T) *promotionFixture {
	t.Helper()
	f, _ := firmwareFixture(t)
	if _, err := f.env.UpsertEnvironment(authedCtx(), &pb.UpsertEnvironmentRequest{Key: "prod", Rank: 20}); err != nil {
		t.Fatal(err)
	}
	recordFwBuild(t, f, 7, "bb")
	recordFwBuild(t, f, 9, "cc")
	return f
}

func TestPromote_Firmware_WritesPromotion(t *testing.T) {
	f, art := firmwareFixture(t)
	resp, err := fwPromote(f, "dev", 5, "p1")
	if err != nil {
		t.Fatal(err)
	}
	p := resp.Promotion
	if p.Version != "b5" || p.ArtifactId != art.ArtifactId || !strings.HasPrefix(p.Digest, "sha256:") {
		t.Fatalf("unexpected promotion %+v", p)
	}
	if resp.BelowRatchetWarning != "" {
		t.Fatalf("unexpected warning %q", resp.BelowRatchetWarning)
	}
}

func TestPromote_Firmware_UnrecordedBuildRejected(t *testing.T) {
	f, _ := firmwareFixture(t)
	if _, err := fwPromote(f, "dev", 99, "p-missing"); err == nil {
		t.Fatal("promoting an unrecorded build must fail")
	}
}

func TestPromote_Firmware_ProdRatchetBlocksLowerBuild(t *testing.T) {
	f := fwProdFixture(t)
	for i, b := range []int{5, 7, 9} {
		if _, err := fwPromote(f, "prod", b, fmt.Sprintf("hi%d", i)); err != nil && b == 9 {
			t.Fatal(err)
		}
	}
	// Climb to 9 explicitly in a fresh target state.
	_, err := fwPromote(f, "prod", 7, "low")
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "build 9") || !strings.Contains(err.Error(), "Rollback") {
		t.Fatalf("want FailedPrecondition naming build 9 and Rollback, got %v", err)
	}
}

func TestPromote_Firmware_DevBelowRatchetWarns(t *testing.T) {
	f := fwProdFixture(t)
	if _, err := fwPromote(f, "prod", 9, "p9"); err != nil {
		t.Fatal(err)
	}
	resp, err := fwPromote(f, "dev", 5, "d5")
	if err != nil {
		t.Fatalf("dev below ratchet must succeed: %v", err)
	}
	if !strings.Contains(resp.BelowRatchetWarning, "9") {
		t.Fatalf("want warning naming build 9, got %q", resp.BelowRatchetWarning)
	}
}

func TestPromote_Firmware_RepromoteCurrentIsNoop(t *testing.T) {
	f := fwProdFixture(t)
	first, err := fwPromote(f, "prod", 9, "p9")
	if err != nil {
		t.Fatal(err)
	}
	second, err := fwPromote(f, "prod", 9, "p9b")
	if err != nil {
		t.Fatalf("re-promote current: %v", err)
	}
	if second.Promotion.PromotionId != first.Promotion.PromotionId {
		t.Fatalf("re-promoting the current build must not write a new row")
	}
}

func TestRollback_Firmware_ProdBelowRatchetNeedsAck(t *testing.T) {
	f := fwProdFixture(t)
	for i, b := range []int{7, 9} {
		if _, err := fwPromote(f, "prod", b, fmt.Sprintf("up%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	rb := func(key string, ack bool) (*pb.RollbackResponse, error) {
		return f.promo.Rollback(authedCtx(), &pb.RollbackRequest{
			EnvironmentKey: "prod", OwnerFullName: "leaflab-fw", Kind: pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE,
			IdempotencyKey: key, Reason: "bad build", AcknowledgeAntiRollback: ack,
		})
	}
	_, err := rb("rb1", false)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "build 9") {
		t.Fatalf("want FailedPrecondition naming ratchet build 9, got %v", err)
	}
	resp, err := rb("rb2", true)
	if err != nil {
		t.Fatalf("acknowledged rollback: %v", err)
	}
	if resp.Promotion.Version != "b7" || !resp.Event.AntiRollbackAcknowledged || resp.Event.AntiRollbackAcknowledgedBy == "" {
		t.Fatalf("ack not recorded: %+v %+v", resp.Promotion, resp.Event)
	}
}

func TestPromote_Firmware_ConcurrentRatchetSerialized(t *testing.T) {
	f := fwProdFixture(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, b := range []int{7, 9} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = fwPromote(f, "prod", b, fmt.Sprintf("c%d", i))
		}()
	}
	wg.Wait()
	// Either order is legal, but 9 must win and never be followed by a stale 7.
	if errs[1] != nil {
		t.Fatalf("build 9 must succeed: %v", errs[1])
	}
	n, ok, err := f.repo.Promotions().MaxProdPromotedBuild(context.Background(), repository.FirmwareTargetKey("leaflab", "fw"))
	if err != nil || !ok || n != 9 {
		t.Fatalf("ratchet = %d,%v,%v want 9", n, ok, err)
	}
	if errs[0] != nil && status.Code(errs[0]) != codes.FailedPrecondition {
		t.Fatalf("loser must fail with FailedPrecondition, got %v", errs[0])
	}
}

func TestFirmwareTargetKey_NoCollisionAcrossDomains(t *testing.T) {
	if repository.FirmwareTargetKey("a", "x") == repository.FirmwareTargetKey("b", "x") {
		t.Fatal("same name in different domains must not collide")
	}
	if got := repository.FirmwareTargetKey("leaflab", "fw"); got != "firmware:leaflab/fw" {
		t.Fatalf("got %q", got)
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

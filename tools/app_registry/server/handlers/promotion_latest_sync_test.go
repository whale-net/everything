package handlers

import (
	"context"
	"testing"
	"time"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// latestSyncFixture promotes an image app, a chart and a firmware app to dev
// and returns their promotion ids.
func latestSyncFixture(t *testing.T) (f *promotionFixture, imageID, chartID, fwID string) {
	t.Helper()
	f, _ = firmwareFixture(t)
	ctx := authedCtx()
	img, err := f.promo.Promote(ctx, promoteReq("dev", "demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "ls-image"))
	if err != nil {
		t.Fatalf("promote image: %v", err)
	}
	chart, err := f.promo.Promote(ctx, promoteReq("dev", "demo-achart", pb.ArtifactKind_ARTIFACT_KIND_CHART, "ls-chart"))
	if err != nil {
		t.Fatalf("promote chart: %v", err)
	}
	fw, err := fwPromote(f, "dev", 5, "ls-fw")
	if err != nil {
		t.Fatalf("promote firmware: %v", err)
	}
	return f, img.Promotion.PromotionId, chart.Promotion.PromotionId, fw.Promotion.PromotionId
}

func recordLatestSyncEvent(t *testing.T, f *promotionFixture, e repository.PromotionSyncEvent) {
	t.Helper()
	if _, err := f.repo.Promotions().RecordSyncEvent(context.Background(), e); err != nil {
		t.Fatalf("record sync event: %v", err)
	}
}

func latestSyncByPromotion(t *testing.T, f *promotionFixture) (*pb.GetEnvironmentStateResponse, map[string]*pb.LatestSyncStatus) {
	t.Helper()
	state, err := f.promo.GetEnvironmentState(authedCtx(), &pb.GetEnvironmentStateRequest{EnvironmentKey: "dev"})
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	out := map[string]*pb.LatestSyncStatus{}
	for _, e := range state.Entries {
		out[e.Promotion.PromotionId] = e.LatestSync
	}
	return state, out
}

func TestGetEnvironmentState_LatestSync_ObservedNotObservedAndFirmware(t *testing.T) {
	f, imageID, chartID, fwID := latestSyncFixture(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	recordLatestSyncEvent(t, f, repository.PromotionSyncEvent{
		PromotionID: chartID, Source: repository.PromotionSyncEventSourcePollObserved,
		SyncStatus: "OutOfSync", HealthStatus: "Progressing", OperationPhase: "Running", OccurredAt: base,
	})
	recordLatestSyncEvent(t, f, repository.PromotionSyncEvent{
		PromotionID: chartID, Source: repository.PromotionSyncEventSourcePollObserved,
		SyncStatus: "Synced", HealthStatus: "Healthy", OperationPhase: "Succeeded", OccurredAt: base.Add(time.Minute),
	})
	// A later *_triggered row carries no status and must not mask the observation.
	recordLatestSyncEvent(t, f, repository.PromotionSyncEvent{
		PromotionID: chartID, Source: repository.PromotionSyncEventSourceRefreshTriggered, OccurredAt: base.Add(2 * time.Minute),
	})

	_, got := latestSyncByPromotion(t, f)

	chart := got[chartID]
	if chart.GetApplicability() != pb.SyncApplicability_SYNC_APPLICABILITY_OBSERVED ||
		chart.SyncStatus != "Synced" || chart.HealthStatus != "Healthy" || chart.OperationPhase != "Succeeded" ||
		chart.ObservedAt != base.Add(time.Minute).Unix() {
		t.Fatalf("chart latest_sync: want newest observed row, got %+v", chart)
	}
	if a := got[imageID].GetApplicability(); a != pb.SyncApplicability_SYNC_APPLICABILITY_NOT_OBSERVED {
		t.Fatalf("image latest_sync: want NOT_OBSERVED, got %v", a)
	}
	fw := got[fwID]
	if fw.GetApplicability() != pb.SyncApplicability_SYNC_APPLICABILITY_NOT_APPLICABLE || fw.SyncStatus != "" || fw.HealthStatus != "" {
		t.Fatalf("firmware latest_sync: want NOT_APPLICABLE with empty status, got %+v", fw)
	}
}

// Firmware stays NOT_APPLICABLE even if a sync row exists for it.
func TestGetEnvironmentState_LatestSync_FirmwareIgnoresSyncRows(t *testing.T) {
	f, _, _, fwID := latestSyncFixture(t)
	recordLatestSyncEvent(t, f, repository.PromotionSyncEvent{
		PromotionID: fwID, Source: repository.PromotionSyncEventSourcePollObserved, SyncStatus: "Synced", HealthStatus: "Healthy",
	})
	_, got := latestSyncByPromotion(t, f)
	if a := got[fwID].GetApplicability(); a != pb.SyncApplicability_SYNC_APPLICABILITY_NOT_APPLICABLE {
		t.Fatalf("firmware latest_sync: want NOT_APPLICABLE, got %v", a)
	}
}

func TestGetEnvironmentState_LatestSync_StateHashUnchanged(t *testing.T) {
	f, imageID, chartID, _ := latestSyncFixture(t)
	before, _ := latestSyncByPromotion(t, f)

	for _, id := range []string{imageID, chartID} {
		recordLatestSyncEvent(t, f, repository.PromotionSyncEvent{
			PromotionID: id, Source: repository.PromotionSyncEventSourcePollObserved, SyncStatus: "Synced", HealthStatus: "Degraded",
		})
	}
	after, got := latestSyncByPromotion(t, f)
	if got[imageID].GetApplicability() != pb.SyncApplicability_SYNC_APPLICABILITY_OBSERVED {
		t.Fatalf("expected the image sync event to be observed, got %+v", got[imageID])
	}
	if before.StateHash == "" || before.StateHash != after.StateHash {
		t.Fatalf("state_hash changed with sync events: before %q after %q", before.StateHash, after.StateHash)
	}
}

// A historical (`at`) read leaves latest_sync unset.
func TestGetEnvironmentState_LatestSync_UnsetForHistoricalRead(t *testing.T) {
	f, _, chartID, _ := latestSyncFixture(t)
	recordLatestSyncEvent(t, f, repository.PromotionSyncEvent{
		PromotionID: chartID, Source: repository.PromotionSyncEventSourcePollObserved, SyncStatus: "Synced",
	})
	state, err := f.promo.GetEnvironmentState(authedCtx(), &pb.GetEnvironmentStateRequest{
		EnvironmentKey: "dev", At: time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("get historical state: %v", err)
	}
	if len(state.Entries) == 0 {
		t.Fatalf("expected entries in the historical state")
	}
	for _, e := range state.Entries {
		if e.LatestSync != nil {
			t.Fatalf("expected latest_sync unset on historical read, got %+v", e.LatestSync)
		}
	}
}

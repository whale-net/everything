package fake

import (
	"context"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func TestMaxProdPromotedBuildFake(t *testing.T) {
	r := New()
	ctx := context.Background()
	for id, b := range map[string]int64{"a3": 3, "a7": 7, "a9": 9} {
		r.state.Firmware[id] = repository.FirmwareProvenance{ArtifactID: id, BuildNumber: b}
	}
	p := r.Promotions()
	if _, ok, _ := p.MaxProdPromotedBuild(ctx, "fw:x"); ok {
		t.Fatal("expected none")
	}
	promote := func(env, art string) {
		if _, _, err := p.Promote(ctx, repository.Promotion{EnvironmentID: env, EnvironmentKey: env, TargetKey: "fw:x", ArtifactID: art}); err != nil {
			t.Fatal(err)
		}
	}
	promote("prod", "a7")
	promote("prod", "a3") // closes the b7 row
	promote("dev", "a9")  // non-prod must not count
	got, ok, err := p.MaxProdPromotedBuild(ctx, "fw:x")
	if err != nil || !ok || got != 7 {
		t.Fatalf("max = %d, %v, %v; want 7 (closed row counts)", got, ok, err)
	}
	if err := p.LockTargetKey(ctx, "fw:x"); err != nil {
		t.Fatal(err)
	}
	ev, _ := p.RecordEvent(ctx, repository.PromotionEvent{AcknowledgeAntiRollback: true, AcknowledgedBy: "alice"})
	if !ev.AcknowledgeAntiRollback || ev.AcknowledgedBy != "alice" {
		t.Fatalf("ack lost: %+v", ev)
	}
}

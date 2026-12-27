package pages

import (
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const liveTriggerMarker = "data-release-failure-logs-trigger"

func liveTestRelease(states ...pb.ReleaseRunTargetState) *pb.GetReleaseResponse {
	rel := &pb.GetReleaseResponse{ReleaseRunId: "run-42"}
	for _, s := range states {
		rel.Targets = append(rel.Targets, &pb.ReleaseRunTarget{OwnerFullName: "t-" + s.String(), State: s})
	}
	return rel
}

// A target failing while the page is open reaches the page only through the
// live body, so the live body must carry the slot-filling trigger once, even
// when several targets failed.
func TestReleaseStatusLiveBody_FailedTarget_EmitsTriggerOnce(t *testing.T) {
	rel := liveTestRelease(
		pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED,
		pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED,
		pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED,
	)
	body := renderComponent(t, ReleaseStatusLiveBody(rel, nil))

	if got := strings.Count(body, liveTriggerMarker); got != 1 {
		t.Fatalf("expected exactly one live failure-log trigger, got %d; body = %q", got, body)
	}
	for _, want := range []string{
		`hx-get="/releases/run-42/failure-logs?card=1"`,
		`hx-target="#release-failure-logs-slot"`,
		`hx-swap="innerHTML"`,
		"#release-failure-logs-slot &gt; *",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("live trigger missing %q; body = %q", want, body)
		}
	}
	// The trigger only fires on load guarded by an empty-slot check, so an
	// already-loaded block is never re-fetched by later SSE swaps.
	if !strings.Contains(body, `hx-trigger="load[!document.querySelector(`) {
		t.Errorf("live trigger must be guarded on an empty slot; body = %q", body)
	}
	if strings.Contains(body, `id="release-failure-logs"`) {
		t.Errorf("live body must not render the failure-log block itself; body = %q", body)
	}
}

func TestReleaseStatusLiveBody_NoFailedTarget_NoTrigger(t *testing.T) {
	rel := liveTestRelease(
		pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILDING,
		pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED,
	)
	body := renderComponent(t, ReleaseStatusLiveBody(rel, nil))
	if strings.Contains(body, liveTriggerMarker) || strings.Contains(body, "/failure-logs") {
		t.Errorf("a run with no failed target must not emit the failure-log trigger; body = %q", body)
	}
}

// The slot sits outside the SSE swap target so a loaded block survives swaps;
// a run already failed at first render gets the loader card inside the slot.
func TestReleaseStatus_AlreadyFailed_LoaderInsideSlotOutsideSwap(t *testing.T) {
	rel := liveTestRelease(pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED)
	s := ReleaseStatusViewState{ReleaseRunID: "run-42", Release: rel, HeartbeatIntervalMs: 30000}
	full := renderComponent(t, ReleaseStatus(adminUser(), s))
	live := renderComponent(t, ReleaseStatusLiveBody(rel, nil))

	slotIdx := strings.Index(full, `id="release-failure-logs-slot"`)
	if slotIdx < 0 {
		t.Fatalf("expected the failure-log slot; body = %q", full)
	}
	if got := strings.Count(full, `id="release-failure-logs-slot"`); got != 1 {
		t.Errorf("expected one slot, got %d", got)
	}
	liveIdx := strings.Index(full, live)
	if liveIdx < 0 {
		t.Fatalf("live body must appear verbatim in the full page")
	}
	if slotIdx < liveIdx+len(live) {
		t.Errorf("slot must sit after (outside) the swap region; slotIdx=%d liveEnd=%d", slotIdx, liveIdx+len(live))
	}
	afterSlot := full[slotIdx:]
	loaderIdx := strings.Index(afterSlot, `hx-get="/releases/run-42/failure-logs"`)
	if loaderIdx < 0 {
		t.Fatalf("expected the first-render loader inside the slot; after slot = %q", afterSlot)
	}
	if !strings.Contains(afterSlot[:loaderIdx], "card") {
		t.Errorf("loader must be card-wrapped inside the slot; after slot = %q", afterSlot[:loaderIdx])
	}
}

func TestReleaseStatus_NoFailedTarget_EmptySlot(t *testing.T) {
	rel := liveTestRelease(pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILDING)
	s := ReleaseStatusViewState{ReleaseRunID: "run-42", Release: rel, HeartbeatIntervalMs: 30000}
	full := renderComponent(t, ReleaseStatus(adminUser(), s))
	if !strings.Contains(full, `<div id="release-failure-logs-slot"></div>`) {
		t.Errorf("a run with no failed target must render an empty slot for the live trigger to fill; body = %q", full)
	}
}

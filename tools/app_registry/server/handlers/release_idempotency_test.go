package handlers

import (
	"context"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	"google.golang.org/grpc/codes"
)

func keyedTriggerReq(key string, targets ...*pb.ReleaseTargetInput) *pb.TriggerReleaseRequest {
	req := triggerReq("demo", targets...)
	req.IdempotencyKey = &key
	return req
}

func listAllRuns(t *testing.T, repo repository.Registry) []repository.ReleaseRun {
	t.Helper()
	runs, _, err := repo.ReleaseRuns().ListReleaseRuns(context.Background(), "", 100, "")
	if err != nil {
		t.Fatalf("ListReleaseRuns: %v", err)
	}
	return runs
}

func requireSameResponse(t *testing.T, got, want *pb.TriggerReleaseResponse) {
	t.Helper()
	if got.GetReleaseRunId() != want.GetReleaseRunId() || got.GetTemporalWorkflowId() != want.GetTemporalWorkflowId() {
		t.Fatalf("replayed response = (%q, %q), want original (%q, %q)",
			got.GetReleaseRunId(), got.GetTemporalWorkflowId(), want.GetReleaseRunId(), want.GetTemporalWorkflowId())
	}
}

// A keyed retry while the first run is still in flight returns the original
// response, creates no second run and starts no second workflow.
func TestTriggerRelease_IdempotencyKey_RetryInFlightReplays(t *testing.T) {
	repo := fake.New()
	tc := &startCapturingTemporal{}
	pub := NewFakePublisher()
	srv := NewReleaseServer(repo, tc, pub)
	req := keyedTriggerReq("key-1", target("demo-svc", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""))

	first, err := srv.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("first TriggerRelease: %v", err)
	}
	second, err := srv.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("keyed retry: %v", err)
	}
	requireSameResponse(t, second, first)
	if got := len(listAllRuns(t, repo)); got != 1 {
		t.Fatalf("release_run rows = %d, want 1", got)
	}
	if got := len(tc.inputs); got != 1 {
		t.Fatalf("workflows started = %d, want 1", got)
	}
	if got := len(pub.GetReleaseRunPublishedEvents()); got != 1 {
		t.Fatalf("published events = %d, want 1", got)
	}
	run, err := repo.ReleaseRuns().GetReleaseRunByIdempotencyKey(context.Background(), "key-1")
	if err != nil || run.ReleaseRunID != first.GetReleaseRunId() {
		t.Fatalf("GetReleaseRunByIdempotencyKey = %+v, %v; want run %s", run, err, first.GetReleaseRunId())
	}
}

// A keyed retry after the original run finished still returns the original
// response rather than starting a fresh release.
func TestTriggerRelease_IdempotencyKey_RetryAfterTerminalReplays(t *testing.T) {
	repo := fake.New()
	tc := &startCapturingTemporal{}
	srv := NewReleaseServer(repo, tc, nil)
	req := keyedTriggerReq("key-done", target("demo-svc", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""))

	first, err := srv.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("first TriggerRelease: %v", err)
	}
	_, targets, err := repo.ReleaseRuns().GetReleaseRun(context.Background(), first.GetReleaseRunId())
	if err != nil {
		t.Fatalf("GetReleaseRun: %v", err)
	}
	for _, step := range []repository.ReleaseRunTargetState{
		repository.ReleaseRunTargetStateBuilding,
		repository.ReleaseRunTargetStatePublishing,
		repository.ReleaseRunTargetStateRecording,
		repository.ReleaseRunTargetStateSucceeded,
	} {
		if err := repo.ReleaseRuns().UpdateTargetState(context.Background(), targets[0].ReleaseRunTargetID, step, "", ""); err != nil {
			t.Fatalf("UpdateTargetState(%s): %v", step, err)
		}
	}

	second, err := srv.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("keyed retry after terminal: %v", err)
	}
	requireSameResponse(t, second, first)
	if got := len(listAllRuns(t, repo)); got != 1 {
		t.Fatalf("release_run rows = %d, want 1", got)
	}
	if got := len(tc.inputs); got != 1 {
		t.Fatalf("workflows started = %d, want 1", got)
	}
}

// Keyless triggers behave as before: after a terminal run a second trigger
// creates a second run, and while in flight the second is rejected.
func TestTriggerRelease_NoIdempotencyKey_Unchanged(t *testing.T) {
	srv, repo := newReleaseFixture()
	req := triggerReq("demo", target("demo-svc", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""))

	first, err := srv.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("first TriggerRelease: %v", err)
	}
	if run, _, _ := repo.ReleaseRuns().GetReleaseRun(context.Background(), first.GetReleaseRunId()); run.IdempotencyKey != "" {
		t.Fatalf("keyless run stored IdempotencyKey %q", run.IdempotencyKey)
	}
	_, targets, _ := repo.ReleaseRuns().GetReleaseRun(context.Background(), first.GetReleaseRunId())
	if err := repo.ReleaseRuns().UpdateTargetState(context.Background(), targets[0].ReleaseRunTargetID, repository.ReleaseRunTargetStateBuilding, "", ""); err != nil {
		t.Fatalf("advance to building: %v", err)
	}
	if err := repo.ReleaseRuns().UpdateTargetState(context.Background(), targets[0].ReleaseRunTargetID, repository.ReleaseRunTargetStateFailed, "", "boom"); err != nil {
		t.Fatalf("advance to failed: %v", err)
	}

	second, err := srv.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("second keyless TriggerRelease: %v", err)
	}
	if second.GetReleaseRunId() == first.GetReleaseRunId() {
		t.Fatalf("keyless second trigger replayed run %s; want a new run", first.GetReleaseRunId())
	}
	if got := len(listAllRuns(t, repo)); got != 2 {
		t.Fatalf("release_run rows = %d, want 2", got)
	}
}

// A different key for an in-flight target is a new request, so the in-flight
// rule still rejects it.
func TestTriggerRelease_IdempotencyKey_DifferentKeyInFlightRejected(t *testing.T) {
	srv, repo := newReleaseFixture()
	if _, err := srv.TriggerRelease(authedCtx(), keyedTriggerReq("key-a", target("demo-svc", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""))); err != nil {
		t.Fatalf("first TriggerRelease: %v", err)
	}
	_, err := srv.TriggerRelease(authedCtx(), keyedTriggerReq("key-b", target("demo-svc", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "")))
	requireCode(t, err, codes.FailedPrecondition, "TriggerRelease (different key, in flight)")
	if got := len(listAllRuns(t, repo)); got != 1 {
		t.Fatalf("release_run rows = %d, want 1", got)
	}
}

// missFirstKeyLookup simulates a concurrent same-key trigger committing just
// after this call's up-front replay lookup: the first lookup misses.
type missFirstKeyLookup struct {
	repository.ReleaseRunRepository
	missed *bool
}

func (m missFirstKeyLookup) GetReleaseRunByIdempotencyKey(ctx context.Context, key string) (*repository.ReleaseRun, error) {
	if !*m.missed {
		*m.missed = true
		return nil, repository.ErrNotFound
	}
	return m.ReleaseRunRepository.GetReleaseRunByIdempotencyKey(ctx, key)
}

type registryMissingFirstKeyLookup struct {
	repository.Registry
	missed *bool
}

func (r registryMissingFirstKeyLookup) ReleaseRuns() repository.ReleaseRunRepository {
	return missFirstKeyLookup{ReleaseRunRepository: r.Registry.ReleaseRuns(), missed: r.missed}
}

func (r registryMissingFirstKeyLookup) WithTx(ctx context.Context, fn func(ctx context.Context, reg repository.Registry) error) error {
	return r.Registry.WithTx(ctx, func(ctx context.Context, inner repository.Registry) error {
		return fn(ctx, registryMissingFirstKeyLookup{Registry: inner, missed: r.missed})
	})
}

// A same-key call that loses the race to a concurrent call (whose run
// committed after this call's replay lookup) still returns the winner's
// response instead of an in-flight rejection, and creates nothing.
func TestTriggerRelease_IdempotencyKey_LostRaceReplaysWinner(t *testing.T) {
	base := fake.New()
	req := keyedTriggerReq("key-race", target("demo-svc", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""))
	winner, err := NewReleaseServer(base, nil, nil).TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("winning TriggerRelease: %v", err)
	}

	missed := false
	tc := &startCapturingTemporal{}
	loser := NewReleaseServer(registryMissingFirstKeyLookup{Registry: base, missed: &missed}, tc, nil)
	got, err := loser.TriggerRelease(authedCtx(), req)
	if err != nil {
		t.Fatalf("losing same-key TriggerRelease: %v; want the winner's response", err)
	}
	requireSameResponse(t, got, winner)
	if n := len(listAllRuns(t, base)); n != 1 {
		t.Fatalf("release_run rows = %d, want 1", n)
	}
	if n := len(tc.inputs); n != 0 {
		t.Fatalf("losing call started %d workflows, want 0", n)
	}
}

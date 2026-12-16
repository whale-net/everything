package handlers

import (
	"context"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// releaseArtifactFixture shares the promotion fixture's repository, so an
// artifact_id GetRelease derives can be fed straight into Promote.
type releaseArtifactFixture struct {
	*promotionFixture
	rel *ReleaseServer
}

func newReleaseArtifactFixture(t *testing.T) *releaseArtifactFixture {
	t.Helper()
	f := newPromotionFixture(t)
	return &releaseArtifactFixture{promotionFixture: f, rel: NewReleaseServer(f.repo, nil, nil)}
}

func (f *releaseArtifactFixture) recordBuild(t *testing.T, key string) string {
	t.Helper()
	b, err := f.art.RecordBuild(authedCtx(), &pb.RecordBuildRequest{GitSha: key, WorkflowRunId: key, IdempotencyKey: key})
	if err != nil {
		t.Fatalf("record build %s: %v", key, err)
	}
	return b.Build.BuildId
}

// triggerOne starts a single-target release run and walks its target to the
// terminal state under buildID, returning the run id.
func (f *releaseArtifactFixture) triggerOne(t *testing.T, in *pb.ReleaseTargetInput, state repository.ReleaseRunTargetState, buildID, errDetail string) string {
	t.Helper()
	resp, err := f.rel.TriggerRelease(authedCtx(), triggerReq("demo", in))
	if err != nil {
		t.Fatalf("TriggerRelease: %v", err)
	}
	_, targets, err := f.repo.ReleaseRuns().GetReleaseRun(context.Background(), resp.ReleaseRunId)
	if err != nil {
		t.Fatalf("GetReleaseRun: %v", err)
	}
	steps := []repository.ReleaseRunTargetState{repository.ReleaseRunTargetStateBuilding}
	if state == repository.ReleaseRunTargetStateSucceeded {
		steps = append(steps, repository.ReleaseRunTargetStatePublishing, repository.ReleaseRunTargetStateRecording)
	}
	steps = append(steps, state)
	for _, st := range steps {
		detail := ""
		if st == state {
			detail = errDetail
		}
		if err := f.repo.ReleaseRuns().UpdateTargetState(context.Background(), targets[0].ReleaseRunTargetID, st, buildID, detail); err != nil {
			t.Fatalf("UpdateTargetState %s: %v", st, err)
		}
	}
	return resp.ReleaseRunId
}

func (f *releaseArtifactFixture) getOnlyTarget(t *testing.T, runID string) *pb.ReleaseRunTarget {
	t.Helper()
	got, err := f.rel.GetRelease(context.Background(), &pb.GetReleaseRequest{ReleaseRunId: runID})
	if err != nil {
		t.Fatalf("GetRelease: %v", err)
	}
	if len(got.Targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(got.Targets))
	}
	return got.Targets[0]
}

// requirePromotableID asserts Promote dry_run accepts artifactID as-is and
// resolves it to the expected digest.
func (f *releaseArtifactFixture) requirePromotableID(t *testing.T, artifactID, wantDigest string) {
	t.Helper()
	resp, err := f.promo.Promote(authedCtx(), &pb.PromoteRequest{
		EnvironmentKey: "dev", ArtifactId: artifactID, DryRun: true, IdempotencyKey: "dry-" + artifactID,
	})
	if err != nil {
		t.Fatalf("Promote dry_run with artifact_id %q: %v", artifactID, err)
	}
	if !resp.DryRun || resp.Promotion == nil {
		t.Fatalf("expected dry_run promotion, got %+v", resp)
	}
	if resp.Promotion.Digest != wantDigest {
		t.Fatalf("dry_run promoted digest %q, want %q", resp.Promotion.Digest, wantDigest)
	}
}

// A target that published under its build returns that artifact's id, and
// Promote accepts it unchanged.
func TestGetRelease_ArtifactID_PublishedTarget(t *testing.T) {
	f := newReleaseArtifactFixture(t)
	buildID := f.recordBuild(t, "rel-build-published")
	art := mustRecordArtifact(t, f.art, &pb.RecordArtifactRequest{
		BuildId: buildID, Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		OwnerFullName: "demo-image-app", Digest: "sha256:imageapp-v2", Version: "v2.0.0",
		IdempotencyKey: "rel-artifact-imageapp-v2",
	})

	runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""),
		repository.ReleaseRunTargetStateSucceeded, buildID, "")
	got := f.getOnlyTarget(t, runID)
	if got.ArtifactId != art.ArtifactId {
		t.Fatalf("artifact_id = %q, want %q", got.ArtifactId, art.ArtifactId)
	}
	f.requirePromotableID(t, got.ArtifactId, "sha256:imageapp-v2")
}

// A failed target, or one whose build only began publishing, has nothing to
// promote and reports an empty artifact_id.
func TestGetRelease_ArtifactID_UnpublishedTargetEmpty(t *testing.T) {
	f := newReleaseArtifactFixture(t)

	t.Run("failed before build", func(t *testing.T) {
		runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""),
			repository.ReleaseRunTargetStateFailed, "", "build exploded")
		if got := f.getOnlyTarget(t, runID); got.ArtifactId != "" {
			t.Fatalf("expected empty artifact_id, got %q", got.ArtifactId)
		}
	})

	t.Run("publish begun but not recorded", func(t *testing.T) {
		buildID := f.recordBuild(t, "rel-build-unrecorded")
		if _, err := f.art.BeginPublish(authedCtx(), &pb.BeginPublishRequest{
			Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, OwnerFullName: "demo-image-app", Version: "v3.0.0",
			BuildId: buildID, Repository: "ghcr.io/demo-image-app", IdempotencyKey: "rel-begin-v3",
		}); err != nil {
			t.Fatalf("BeginPublish: %v", err)
		}
		runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""),
			repository.ReleaseRunTargetStateFailed, buildID, "record failed")
		if got := f.getOnlyTarget(t, runID); got.ArtifactId != "" {
			t.Fatalf("expected empty artifact_id, got %q", got.ArtifactId)
		}
	})

	t.Run("other owner's artifact on the same build", func(t *testing.T) {
		buildID := f.recordBuild(t, "rel-build-other-owner")
		mustRecordArtifact(t, f.art, &pb.RecordArtifactRequest{
			BuildId: buildID, Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
			OwnerFullName: "demo-chart-app", Digest: "sha256:chartapp-v4", Version: "v4.0.0",
			IdempotencyKey: "rel-artifact-chartapp-v4",
		})
		runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""),
			repository.ReleaseRunTargetStateFailed, buildID, "")
		if got := f.getOnlyTarget(t, runID); got.ArtifactId != "" {
			t.Fatalf("expected empty artifact_id, got %q", got.ArtifactId)
		}
	})
}

// A pinned-digest target that built nothing new resolves to the pinned
// artifact when it belongs to that owner/kind; otherwise it stays empty.
func TestGetRelease_ArtifactID_PinnedDigest(t *testing.T) {
	f := newReleaseArtifactFixture(t)

	t.Run("resolvable pin", func(t *testing.T) {
		pinned, err := f.art.GetArtifact(authedCtx(), &pb.GetArtifactRequest{Digest: "sha256:imageapp-v1"})
		if err != nil {
			t.Fatalf("GetArtifact: %v", err)
		}
		runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "sha256:imageapp-v1"),
			repository.ReleaseRunTargetStateSucceeded, "", "")
		got := f.getOnlyTarget(t, runID)
		if got.ArtifactId != pinned.Artifact.ArtifactId {
			t.Fatalf("artifact_id = %q, want pinned %q", got.ArtifactId, pinned.Artifact.ArtifactId)
		}
		f.requirePromotableID(t, got.ArtifactId, "sha256:imageapp-v1")
	})

	t.Run("unknown digest", func(t *testing.T) {
		runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "sha256:never-recorded"),
			repository.ReleaseRunTargetStateSucceeded, "", "")
		if got := f.getOnlyTarget(t, runID); got.ArtifactId != "" {
			t.Fatalf("expected empty artifact_id, got %q", got.ArtifactId)
		}
	})

	t.Run("digest owned by another app", func(t *testing.T) {
		runID := f.triggerOne(t, target("demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "sha256:noneapp-v1"),
			repository.ReleaseRunTargetStateSucceeded, "", "")
		if got := f.getOnlyTarget(t, runID); got.ArtifactId != "" {
			t.Fatalf("expected empty artifact_id for a foreign pin, got %q", got.ArtifactId)
		}
	})
}

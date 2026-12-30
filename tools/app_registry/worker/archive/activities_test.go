package archive

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/tools/app_registry/retention"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
)

func seedArchiveRevalidationArtifact(r *fake.Registry, appID, kind, version string, age time.Duration) repository.Artifact {
	return r.SeedArtifact(repository.Artifact{
		Kind:           repository.ArtifactKind(kind),
		AppID:          appID,
		ChartID:        appID,
		Repository:     "ghcr.io/acme/" + appID,
		Version:        version,
		Digest:         "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		PublishedAt:    time.Now().UTC().Add(-age),
		State:          repository.ArtifactStatePublished,
		Provenance:     repository.ArtifactProvenanceObserved,
		VersionSource:  repository.VersionSourceTag,
		StateChangedAt: time.Now().UTC().Add(-age),
	})
}

func candidateForArtifact(art repository.Artifact, backend repository.StorageBackend, target string) repository.ArchiveCandidate {
	return repository.ArchiveCandidate{
		ArchiveCandidateID: "cand-" + art.ArtifactID,
		ArtifactID:         art.ArtifactID,
		OwnerID:            art.AppID,
		OwnerFullName:      art.AppID,
		Kind:               art.Kind,
		Version:            art.Version,
		StorageBackend:     backend,
		TargetReference:    target,
	}
}

type scopeFakeBlobRefCounter struct {
	count int
}

func (c scopeFakeBlobRefCounter) CountOtherBlobReferences(_ context.Context, _, _, _ string) (int, error) {
	return c.count, nil
}

// TestRevalidateArchiveCandidate_SkipsProtected covers each protection
// re-checked immediately before deletion: active promotion, preserved flag,
// transitive chart pin, shared S3/CAS refcount, and already-archived retry
// (FR-3, FR-8, FR-11).
func TestRevalidateArchiveCandidate_SkipsProtected(t *testing.T) {
	ctx := context.Background()

	t.Run("preserved", func(t *testing.T) {
		r := fake.New()
		v100 := seedArchiveRevalidationArtifact(r, "app-preserved", "image", "v1.0.0", 20*24*time.Hour)
		seedArchiveRevalidationArtifact(r, "app-preserved", "image", "v1.0.1", time.Hour)
		_, err := r.Archives().PreserveArtifacts(ctx, []string{v100.ArtifactID}, "admin", "release")
		require.NoError(t, err)

		a := &Activities{Registry: r}
		got, err := a.RevalidateArchiveCandidate(ctx, candidateForArtifact(v100, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
		require.NoError(t, err)
		require.True(t, got.Skip)
		require.Equal(t, "artifact is preserved", got.Reason)
	})

	t.Run("active promotion", func(t *testing.T) {
		r := fake.New()
		v100 := seedArchiveRevalidationArtifact(r, "app-promoted", "image", "v1.0.0", 20*24*time.Hour)
		seedArchiveRevalidationArtifact(r, "app-promoted", "image", "v1.0.1", time.Hour)
		r.SeedPromotion(repository.Promotion{
			ArtifactID:     v100.ArtifactID,
			EnvironmentKey: "prod",
			Kind:           repository.ArtifactKindImage,
			AppID:          "app-promoted",
			Version:        "v1.0.0",
		})

		a := &Activities{Registry: r}
		got, err := a.RevalidateArchiveCandidate(ctx, candidateForArtifact(v100, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
		require.NoError(t, err)
		require.True(t, got.Skip)
		require.Contains(t, got.Reason, "active promotion")
		require.Contains(t, got.Reason, "prod")
	})

	t.Run("transitive chart pin", func(t *testing.T) {
		r := fake.New()
		image := seedArchiveRevalidationArtifact(r, "app-pinned", "image", "v1.0.0", 20*24*time.Hour)
		seedArchiveRevalidationArtifact(r, "app-pinned", "image", "v1.0.1", time.Hour)
		chart := seedArchiveRevalidationArtifact(r, "chart-owner", "chart", "v1.0.0", time.Hour)
		chart.Contains = []repository.ArtifactLink{{ImageArtifactID: image.ArtifactID}}
		// Re-seed with the pin link attached.
		r.SeedArtifact(chart)

		a := &Activities{Registry: r}
		got, err := a.RevalidateArchiveCandidate(ctx, candidateForArtifact(image, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
		require.NoError(t, err)
		require.True(t, got.Skip)
		require.Contains(t, got.Reason, "pinned by protected chart")
	})

	t.Run("shared S3 CAS blob", func(t *testing.T) {
		r := fake.New()
		art := seedArchiveRevalidationArtifact(r, "app-shared", "image", "v1.0.0", 20*24*time.Hour)
		seedArchiveRevalidationArtifact(r, "app-shared", "image", "v1.0.1", time.Hour)
		digest := "sha256:2222222222222222222222222222222222222222222222222222222222222222"

		a := &Activities{Registry: r, BlobRefs: scopeFakeBlobRefCounter{count: 2}}
		got, err := a.RevalidateArchiveCandidate(ctx, candidateForArtifact(art, repository.StorageBackendS3, digest))
		require.NoError(t, err)
		require.True(t, got.Skip)
		require.Contains(t, got.Reason, "still referenced by 2 other artifact")
	})

	t.Run("already archived retry", func(t *testing.T) {
		r := fake.New()
		art := seedArchiveRevalidationArtifact(r, "app-archived", "image", "v1.0.0", 20*24*time.Hour)
		seedArchiveRevalidationArtifact(r, "app-archived", "image", "v1.0.1", time.Hour)
		_, err := r.MarkArtifactArchived(ctx, art.ArtifactID, time.Now().UTC())
		require.NoError(t, err)

		a := &Activities{Registry: r}
		got, err := a.RevalidateArchiveCandidate(ctx, candidateForArtifact(art, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
		require.NoError(t, err)
		require.True(t, got.Skip)
		require.Equal(t, "artifact is already archived", got.Reason)
	})
}

// TestRevalidateArchiveCandidate_AllowsEligibleCandidate proves the
// re-validation isn't overly aggressive: an unprotected superseded artifact
// still passes immediately before deletion.
func TestRevalidateArchiveCandidate_AllowsEligibleCandidate(t *testing.T) {
	ctx := context.Background()
	r := fake.New()
	v100 := seedArchiveRevalidationArtifact(r, "app-eligible", "image", "v1.0.0", 20*24*time.Hour)
	seedArchiveRevalidationArtifact(r, "app-eligible", "image", "v1.0.1", time.Hour)

	a := &Activities{Registry: r}
	got, err := a.RevalidateArchiveCandidate(ctx, candidateForArtifact(v100, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
	require.NoError(t, err)
	require.False(t, got.Skip, "eligible artifact must not be skipped")
}

// TestRevalidateArchiveCandidate_UsesConfiguredRetentionConfig proves
// revalidation uses Activities.RetentionConfig rather than hardcoding
// retention.DefaultConfig() (e.g. a raised ARCHIVE_LOOKBACK_WEEKS for backfill).
func TestRevalidateArchiveCandidate_UsesConfiguredRetentionConfig(t *testing.T) {
	ctx := context.Background()
	r := fake.New()
	// Older than the default 12-week lookback window, within a 200-week backfill window.
	old := seedArchiveRevalidationArtifact(r, "app-backfill", "image", "v1.0.0", 20*7*24*time.Hour)
	seedArchiveRevalidationArtifact(r, "app-backfill", "image", "v1.0.1", time.Hour)

	defaultActivities := &Activities{Registry: r}
	gotDefault, err := defaultActivities.RevalidateArchiveCandidate(ctx, candidateForArtifact(old, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
	require.NoError(t, err)
	require.True(t, gotDefault.Skip, "default 12-week lookback should protect 20-week-old artifact")

	backfillCfg := retention.DefaultConfig()
	backfillCfg.LookbackWeeks = 200
	backfillActivities := &Activities{Registry: r, RetentionConfig: backfillCfg}
	gotBackfill, err := backfillActivities.RevalidateArchiveCandidate(ctx, candidateForArtifact(old, repository.StorageBackendGHCR, "ghcr.io/acme/app:v1.0.0"))
	require.NoError(t, err)
	require.False(t, gotBackfill.Skip, "configured 200-week lookback must allow 20-week-old artifact")
}

// TestRecordArchiveRunItemOutcome_RecordsFailureReasonAndArchivesSuccess
// proves the activity leaves a failed artifact unarchived with its failure
// reason recorded, while a succeeded item marks the artifact archived (FR-11).
func TestRecordArchiveRunItemOutcome_RecordsFailureReasonAndArchivesSuccess(t *testing.T) {
	ctx := context.Background()
	r := fake.New()
	failedArt := seedArchiveRevalidationArtifact(r, "app-fail", "image", "v1.0.0", 20*24*time.Hour)
	okArt := seedArchiveRevalidationArtifact(r, "app-ok", "image", "v1.0.0", 20*24*time.Hour)

	plan, candidates, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{
		TriggerKind: repository.ArchivePlanTriggerManual,
	}, []repository.ArchiveCandidate{
		candidateForArtifact(failedArt, repository.StorageBackendGHCR, "ghcr.io/acme/app-fail:v1.0.0"),
		candidateForArtifact(okArt, repository.StorageBackendGHCR, "ghcr.io/acme/app-ok:v1.0.0"),
	})
	require.NoError(t, err)
	require.Len(t, candidates, 2)

	_, items, err := r.Archives().CreateArchiveRun(ctx, repository.ArchiveRun{
		ArchivePlanID: plan.ArchivePlanID,
		Status:        repository.ArchiveRunStatusRunning,
	}, []repository.ArchiveRunItem{
		{ArchiveCandidateID: candidates[0].ArchiveCandidateID, ArtifactID: failedArt.ArtifactID, StorageBackend: repository.StorageBackendGHCR},
		{ArchiveCandidateID: candidates[1].ArchiveCandidateID, ArtifactID: okArt.ArtifactID, StorageBackend: repository.StorageBackendGHCR},
	})
	require.NoError(t, err)
	require.Len(t, items, 2)

	a := &Activities{Registry: r}
	failedItem := items[0]
	failedArtifactID := failedArt.ArtifactID
	okItem := items[1]
	okArtifactID := okArt.ArtifactID

	require.NoError(t, a.RecordArchiveRunItemOutcome(ctx, RecordItemOutcomeInput{
		ArchiveRunID:     failedItem.ArchiveRunID,
		ArchiveRunItemID: failedItem.ArchiveRunItemID,
		ArtifactID:       failedArtifactID,
		Status:           repository.ArchiveRunItemStatusFailed,
		Reason:           "storage returned 503",
	}))
	require.NoError(t, a.RecordArchiveRunItemOutcome(ctx, RecordItemOutcomeInput{
		ArchiveRunID:     okItem.ArchiveRunID,
		ArchiveRunItemID: okItem.ArchiveRunItemID,
		ArtifactID:       okArtifactID,
		Status:           repository.ArchiveRunItemStatusSucceeded,
	}))

	failedGot, err := r.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: failedArtifactID})
	require.NoError(t, err)
	require.Equal(t, repository.ArtifactStatePublished, failedGot.State, "failed item must stay unarchived")
	require.Contains(t, failedGot.ArchiveFailReason, "storage returned 503")

	okGot, err := r.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: okArtifactID})
	require.NoError(t, err)
	require.Equal(t, repository.ArtifactStateArchived, okGot.State)

	_, runItems, err := r.Archives().GetArchiveRun(ctx, okItem.ArchiveRunID)
	require.NoError(t, err)
	for _, item := range runItems {
		if item.ArchiveRunItemID == failedItem.ArchiveRunItemID {
			require.Equal(t, repository.ArchiveRunItemStatusFailed, item.Status)
			require.Equal(t, "storage returned 503", item.FailureReason)
		}
	}
}

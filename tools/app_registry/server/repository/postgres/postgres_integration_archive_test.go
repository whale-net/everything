//go:build integration

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func publishedArchiveArtifact(t *testing.T, reg *Registry, pool *pgxpool.Pool, appID, version, digest string) *repository.Artifact {
	t.Helper()
	buildID := seedBuild(t, pool, "archive-"+uuid.NewString())
	out, _, err := recordArtifactTx(t, reg, repository.Artifact{
		Kind:       repository.ArtifactKindImage,
		AppID:      appID,
		Repository: "ghcr.io/acme/archive",
		Version:    version,
		Digest:     digest,
		BuildID:    buildID,
	}, nil)
	if err != nil {
		t.Fatalf("record artifact %s: %v", version, err)
	}
	return out
}

func archiveWithTx(t *testing.T, reg *Registry, fn func(ctx context.Context, r repository.Registry) error) error {
	t.Helper()
	return reg.WithTx(context.Background(), fn)
}

func TestArchiveRepository_PreservationAndAuditTrail_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "acme", "archive-preserve", "image")
	a1 := publishedArchiveArtifact(t, reg, pool, appID, "v1.0.0", "sha256:pres-1")
	a2 := publishedArchiveArtifact(t, reg, pool, appID, "v1.0.1", "sha256:pres-2")

	if _, err := reg.Archives().PreserveArtifacts(ctx, nil, "alice", "release"); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("PreserveArtifacts empty = %v, want ErrInvalidArgument", err)
	}
	if _, err := reg.Archives().PreserveArtifacts(ctx, []string{a1.ArtifactID, "00000000-0000-0000-0000-000000000000"}, "alice", "release"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("PreserveArtifacts unknown = %v, want ErrNotFound", err)
	}
	var markers []repository.ArtifactPreservation
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		markers, ferr = r.Archives().PreserveArtifacts(ctx, []string{a1.ArtifactID, a1.ArtifactID, a2.ArtifactID}, "alice", "release")
		return ferr
	}); err != nil {
		t.Fatalf("PreserveArtifacts: %v", err)
	}
	if len(markers) != 2 {
		t.Fatalf("markers = %d, want 2 deduplicated", len(markers))
	}
	var preserved bool
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		preserved, ferr = r.Archives().IsArtifactPreserved(ctx, a1.ArtifactID)
		return ferr
	}); err != nil || !preserved {
		t.Fatalf("IsArtifactPreserved a1 = %v err=%v, want true", preserved, err)
	}

	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().PreserveArtifacts(ctx, []string{a1.ArtifactID}, "bob", "second")
		return ferr
	}); err != nil {
		t.Fatalf("PreserveArtifacts repeat: %v", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		return r.Archives().UnpreserveArtifact(ctx, a1.ArtifactID, "carol", "danger-zone")
	}); err != nil {
		t.Fatalf("UnpreserveArtifact: %v", err)
	}
	// Unpreserving an unpreserved artifact is a no-op and appends no event.
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		return r.Archives().UnpreserveArtifact(ctx, a1.ArtifactID, "carol", "again")
	}); err != nil {
		t.Fatalf("second UnpreserveArtifact: %v", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		return r.Archives().UnpreserveArtifact(ctx, "00000000-0000-0000-0000-000000000000", "carol", "x")
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("UnpreserveArtifact unknown = %v, want ErrNotFound", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().IsArtifactPreserved(ctx, "00000000-0000-0000-0000-000000000000")
		return ferr
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("IsArtifactPreserved unknown = %v, want ErrNotFound", err)
	}

	events, err := reg.Archives().ListPreservationEvents(ctx, a1.ArtifactID)
	if err != nil {
		t.Fatalf("ListPreservationEvents: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}
	preserves, unpreserves := 0, 0
	for _, e := range events {
		switch e.Action {
		case repository.PreservationActionPreserve:
			preserves++
		case repository.PreservationActionUnpreserve:
			unpreserves++
			if e.Actor != "carol" || e.Reason != "danger-zone" {
				t.Fatalf("unpreserve actor/reason = %q/%q", e.Actor, e.Reason)
			}
		default:
			t.Fatalf("unexpected action %q", e.Action)
		}
	}
	if preserves != 2 || unpreserves != 1 {
		t.Fatalf("preserve/unpreserve = %d/%d, want 2/1", preserves, unpreserves)
	}

	all, err := reg.Archives().ListArtifactPreservations(ctx, nil)
	if err != nil {
		t.Fatalf("ListArtifactPreservations all: %v", err)
	}
	if len(all) != 1 || all[0].ArtifactID != a2.ArtifactID {
		t.Fatalf("all preservations = %+v, want only a2", all)
	}
	filtered, err := reg.Archives().ListArtifactPreservations(ctx, []string{a1.ArtifactID})
	if err != nil {
		t.Fatalf("ListArtifactPreservations filtered: %v", err)
	}
	if len(filtered) != 0 {
		t.Fatalf("filtered preservations = %+v, want none for a1", filtered)
	}
}

func TestArchiveRepository_MarkArchivedLifecycle_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "acme", "archive-lifecycle", "image")
	a1 := publishedArchiveArtifact(t, reg, pool, appID, "v1.0.0", "sha256:life-1")
	a2 := publishedArchiveArtifact(t, reg, pool, appID, "v1.0.1", "sha256:life-2")

	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		return r.Artifacts().RecordArtifactArchiveFailure(ctx, a1.ArtifactID, "storage timeout")
	}); err != nil {
		t.Fatalf("RecordArtifactArchiveFailure: %v", err)
	}
	failed, err := reg.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: a1.ArtifactID})
	if err != nil {
		t.Fatalf("GetArtifact after failure: %v", err)
	}
	if failed.ArchiveFailReason != "storage timeout" || failed.State != repository.ArtifactStatePublished {
		t.Fatalf("failed artifact = %+v", failed)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		return r.Artifacts().RecordArtifactArchiveFailure(ctx, "00000000-0000-0000-0000-000000000000", "x")
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("RecordArtifactArchiveFailure unknown = %v, want ErrNotFound", err)
	}

	archivedAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var archived *repository.Artifact
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		archived, ferr = r.Artifacts().MarkArtifactArchived(ctx, a1.ArtifactID, archivedAt)
		return ferr
	}); err != nil {
		t.Fatalf("MarkArtifactArchived: %v", err)
	}
	if archived.State != repository.ArtifactStateArchived ||
		archived.ArchivedAt == nil || !archived.ArchivedAt.Equal(archivedAt) ||
		!archived.StateChangedAt.Equal(archivedAt) ||
		archived.Digest != a1.Digest || archived.BuildID != a1.BuildID ||
		archived.ArchiveFailReason != "" {
		t.Fatalf("archived artifact = %+v, want archived identity/digest preserved and failure cleared", archived)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().MarkArtifactArchived(ctx, a1.ArtifactID, archivedAt)
		return ferr
	}); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("second MarkArtifactArchived = %v, want ErrArtifactArchived", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().MarkArtifactArchived(ctx, "00000000-0000-0000-0000-000000000000", archivedAt)
		return ferr
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("MarkArtifactArchived unknown = %v, want ErrNotFound", err)
	}

	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().PreserveArtifacts(ctx, []string{a2.ArtifactID}, "alice", "release")
		return ferr
	}); err != nil {
		t.Fatalf("PreserveArtifacts a2: %v", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().MarkArtifactArchived(ctx, a2.ArtifactID, archivedAt)
		return ferr
	}); !errors.Is(err, repository.ErrArtifactPreserved) {
		t.Fatalf("MarkArtifactArchived preserved = %v, want ErrArtifactPreserved", err)
	}
	a3ID := seedRawArtifact(t, pool, appID, repository.ArtifactStateAllocated, "v1.0.2", "")
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().MarkArtifactArchived(ctx, a3ID, archivedAt)
		return ferr
	}); !errors.Is(err, repository.ErrFailedPrecondition) {
		t.Fatalf("MarkArtifactArchived allocated = %v, want ErrFailedPrecondition", err)
	}

	sameDigest := repository.Artifact{
		Kind: repository.ArtifactKindImage, AppID: appID, Repository: "ghcr.io/acme/archive",
		Version: "v1.0.0", Digest: a1.Digest, BuildID: a1.BuildID,
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, _, ferr := r.Artifacts().RecordArtifact(ctx, sameDigest, nil)
		return ferr
	}); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("RecordArtifact archived same digest = %v, want ErrArtifactArchived", err)
	}
	diffDigest := sameDigest
	diffDigest.Digest = "sha256:life-other"
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, _, ferr := r.Artifacts().RecordArtifact(ctx, diffDigest, nil)
		return ferr
	}); !errors.Is(err, repository.ErrArtifactArchivedConflict) {
		t.Fatalf("RecordArtifact archived different digest = %v, want ErrArtifactArchivedConflict", err)
	}
	beginBuildID := seedBuild(t, pool, "archive-archived-begin")
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().BeginPublish(ctx, repository.ArtifactKindImage, appID, "v1.0.0", beginBuildID, "ghcr.io/acme/archive", repository.VersionSourceTag)
		return ferr
	}); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("BeginPublish archived = %v, want ErrArtifactArchived", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().FailPublish(ctx, repository.ArtifactKindImage, appID, "v1.0.0", "oops")
		return ferr
	}); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("FailPublish archived = %v, want ErrArtifactArchived", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, _, ferr := r.Artifacts().AdoptArtifact(ctx, diffDigest, nil, "recover", "alice")
		return ferr
	}); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("AdoptArtifact archived = %v, want ErrArtifactArchived", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Artifacts().AllocateVersion(ctx, repository.ArtifactKindImage, appID, "ghcr.io/acme/archive", "patch", "v1.0.0")
		return ferr
	}); !errors.Is(err, repository.ErrAlreadyExists) {
		t.Fatalf("AllocateVersion reusing archived version = %v, want ErrAlreadyExists", err)
	}
}

func TestArchiveRepository_PlansAndRuns_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "acme", "archive-plans", "image")
	a1 := publishedArchiveArtifact(t, reg, pool, appID, "v2.0.0", "sha256:plan-1")
	a2 := publishedArchiveArtifact(t, reg, pool, appID, "v2.0.1", "sha256:plan-2")
	a3 := publishedArchiveArtifact(t, reg, pool, appID, "v2.0.2", "sha256:plan-3")

	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var plan *repository.ArchivePlan
	var created []repository.ArchiveCandidate
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		plan, created, ferr = r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{
			CreatedAt:      base,
			TriggerKind:    repository.ArchivePlanTriggerManual,
			TriggeredBy:    "alice",
			ProtectedCount: 3,
			ExcludedCount:  4,
			PreservedCount: 1,
			CandidateCount: 2,
		}, []repository.ArchiveCandidate{
			{
				ArtifactID:      a1.ArtifactID,
				OwnerID:         appID,
				OwnerFullName:   "acme-archive-plans",
				Kind:            repository.ArtifactKindImage,
				Version:         "v2.0.0",
				StorageBackend:  repository.StorageBackendGHCR,
				TargetReference: "ghcr.io/acme/archive:v2.0.0",
				Reason:          "older than retention window",
			},
			{
				ArtifactID:      a2.ArtifactID,
				OwnerID:         appID,
				OwnerFullName:   "acme-archive-plans",
				Kind:            repository.ArtifactKindImage,
				Version:         "v2.0.1",
				StorageBackend:  repository.StorageBackendS3,
				TargetReference: "s3://bucket/v2.0.1",
				Reason:          "superseded",
				Preserved:       true,
			},
		})
		return ferr
	}); err != nil {
		t.Fatalf("CreateArchivePlan: %v", err)
	}
	if plan.ArchivePlanID == "" || plan.Status != repository.ArchivePlanStatusAccumulated ||
		plan.ProtectedCount != 3 || plan.ExcludedCount != 4 || plan.PreservedCount != 1 || plan.CandidateCount != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	if len(created) != 2 || created[0].ArchiveCandidateID == "" || created[0].ArchivePlanID != plan.ArchivePlanID ||
		!created[1].Preserved || created[1].StorageBackend != repository.StorageBackendS3 {
		t.Fatalf("created candidates = %+v", created)
	}

	gotPlan, gotCandidates, err := reg.Archives().GetArchivePlan(ctx, plan.ArchivePlanID)
	if err != nil {
		t.Fatalf("GetArchivePlan: %v", err)
	}
	if gotPlan.ArchivePlanID != plan.ArchivePlanID || len(gotCandidates) != 2 {
		t.Fatalf("GetArchivePlan = %+v / %d candidates", gotPlan, len(gotCandidates))
	}
	if _, _, err := reg.Archives().GetArchivePlan(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("GetArchivePlan unknown = %v, want ErrNotFound", err)
	}

	// Candidate insert failure mid-plan rolls the whole plan back.
	before, _, err := reg.Archives().ListArchivePlans(ctx, 100, "")
	if err != nil {
		t.Fatalf("ListArchivePlans before rollback: %v", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, _, ferr := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{}, []repository.ArchiveCandidate{
			{ArtifactID: a3.ArtifactID, OwnerID: appID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR},
			{ArtifactID: "00000000-0000-0000-0000-000000000000", OwnerID: appID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR},
		})
		return ferr
	}); !errors.Is(err, repository.ErrFailedPrecondition) {
		t.Fatalf("CreateArchivePlan unknown artifact = %v, want ErrFailedPrecondition", err)
	}
	after, _, err := reg.Archives().ListArchivePlans(ctx, 100, "")
	if err != nil {
		t.Fatalf("ListArchivePlans after rollback: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("rolled-back plan persisted: before=%d after=%d", len(before), len(after))
	}

	invalidPlans := []struct {
		name       string
		plan       repository.ArchivePlan
		candidates []repository.ArchiveCandidate
		want       error
	}{
		{
			name: "bad trigger",
			plan: repository.ArchivePlan{TriggerKind: "cron"},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "bad status",
			plan: repository.ArchivePlan{Status: "bogus"},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "missing artifact id",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{
				{Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "duplicate artifact",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{
				{ArtifactID: a1.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR},
				{ArtifactID: a1.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrAlreadyExists,
		},
		{
			name: "bad kind",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{
				{ArtifactID: a1.ArtifactID, Kind: "tarball", StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "bad backend",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{
				{ArtifactID: a1.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: "ftp"},
			},
			want: repository.ErrInvalidArgument,
		},
	}
	for _, tc := range invalidPlans {
		t.Run(tc.name, func(t *testing.T) {
			if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
				_, _, ferr := r.Archives().CreateArchivePlan(ctx, tc.plan, tc.candidates)
				return ferr
			}); !errors.Is(err, tc.want) {
				t.Fatalf("CreateArchivePlan = %v, want %v", err, tc.want)
			}
		})
	}

	for i, ts := range []time.Time{base.Add(1 * time.Hour), base.Add(2 * time.Hour)} {
		var seeded *repository.ArchivePlan
		if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
			var ferr error
			seeded, _, ferr = r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{CreatedAt: ts}, nil)
			return ferr
		}); err != nil {
			t.Fatalf("seed plan %d: %v", i, err)
		}
		if !seeded.CreatedAt.Equal(ts) {
			t.Fatalf("plan CreatedAt = %v, want %v", seeded.CreatedAt, ts)
		}
	}
	firstPage, token, err := reg.Archives().ListArchivePlans(ctx, 2, "")
	if err != nil {
		t.Fatalf("ListArchivePlans first: %v", err)
	}
	if len(firstPage) != 2 || token == "" {
		t.Fatalf("first page len=%d token=%q, want 2 and non-empty", len(firstPage), token)
	}
	if !firstPage[0].CreatedAt.Equal(base.Add(2*time.Hour)) || !firstPage[1].CreatedAt.Equal(base.Add(1*time.Hour)) {
		t.Fatalf("first page not newest-first: %+v", firstPage)
	}
	secondPage, token2, err := reg.Archives().ListArchivePlans(ctx, 2, token)
	if err != nil {
		t.Fatalf("ListArchivePlans second: %v", err)
	}
	if len(secondPage) != 1 || token2 != "" || !secondPage[0].CreatedAt.Equal(base) {
		t.Fatalf("second page = %+v token=%q, want original plan only", secondPage, token2)
	}
	if _, _, err := reg.Archives().ListArchivePlans(ctx, 2, "bad-token"); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("ListArchivePlans bad token = %v, want ErrInvalidArgument", err)
	}

	started := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var run *repository.ArchiveRun
	var items []repository.ArchiveRunItem
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		run, items, ferr = r.Archives().CreateArchiveRun(ctx, repository.ArchiveRun{
			ArchivePlanID: plan.ArchivePlanID,
			StartedAt:     started,
		}, []repository.ArchiveRunItem{
			{ArchiveCandidateID: created[0].ArchiveCandidateID, ArtifactID: a1.ArtifactID, StorageBackend: repository.StorageBackendGHCR, TargetReference: "ghcr.io/a1"},
			{ArchiveCandidateID: created[1].ArchiveCandidateID, ArtifactID: a2.ArtifactID, StorageBackend: repository.StorageBackendS3, TargetReference: "s3://a2"},
			{ArtifactID: a3.ArtifactID, StorageBackend: repository.StorageBackendChartMuseum, TargetReference: "chartmuseum/a3"},
		})
		return ferr
	}); err != nil {
		t.Fatalf("CreateArchiveRun: %v", err)
	}
	if run.ArchiveRunID == "" || run.Status != repository.ArchiveRunStatusRunning || !run.StartedAt.Equal(started) {
		t.Fatalf("run = %+v", run)
	}
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	for _, it := range items {
		if it.ArchiveRunItemID == "" || it.ArchiveRunID != run.ArchiveRunID || it.Status != repository.ArchiveRunItemStatusPending {
			t.Fatalf("item = %+v, want pending", it)
		}
	}

	done := started.Add(5 * time.Minute)
	var succeeded, failed *repository.ArchiveRunItem
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		succeeded, ferr = r.Archives().RecordArchiveRunItemOutcome(ctx, items[0].ArchiveRunItemID, repository.ArchiveRunItemStatusSucceeded, "ignored", done)
		return ferr
	}); err != nil {
		t.Fatalf("RecordArchiveRunItemOutcome succeeded: %v", err)
	}
	if succeeded.Status != repository.ArchiveRunItemStatusSucceeded || succeeded.FailureReason != "" ||
		succeeded.CompletedAt == nil || !succeeded.CompletedAt.Equal(done) {
		t.Fatalf("succeeded item = %+v", succeeded)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		failed, ferr = r.Archives().RecordArchiveRunItemOutcome(ctx, items[1].ArchiveRunItemID, repository.ArchiveRunItemStatusFailed, "403 denied", done)
		return ferr
	}); err != nil {
		t.Fatalf("RecordArchiveRunItemOutcome failed: %v", err)
	}
	if failed.FailureReason != "403 denied" {
		t.Fatalf("failed item FailureReason = %q", failed.FailureReason)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().RecordArchiveRunItemOutcome(ctx, items[2].ArchiveRunItemID, repository.ArchiveRunItemStatusSkipped, "ignored", done)
		return ferr
	}); err != nil {
		t.Fatalf("RecordArchiveRunItemOutcome skipped: %v", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().RecordArchiveRunItemOutcome(ctx, "00000000-0000-0000-0000-000000000000", repository.ArchiveRunItemStatusSucceeded, "", done)
		return ferr
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("RecordArchiveRunItemOutcome unknown = %v, want ErrNotFound", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().RecordArchiveRunItemOutcome(ctx, items[0].ArchiveRunItemID, "bogus", "", done)
		return ferr
	}); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("RecordArchiveRunItemOutcome bad status = %v, want ErrInvalidArgument", err)
	}

	completedAt := done.Add(time.Minute)
	var completed *repository.ArchiveRun
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		var ferr error
		completed, ferr = r.Archives().CompleteArchiveRun(ctx, run.ArchiveRunID, repository.ArchiveRunStatusPartialFailure, completedAt)
		return ferr
	}); err != nil {
		t.Fatalf("CompleteArchiveRun: %v", err)
	}
	if completed.Status != repository.ArchiveRunStatusPartialFailure ||
		completed.SucceededCount != 1 || completed.FailedCount != 1 || completed.SkippedCount != 1 ||
		completed.CompletedAt == nil || !completed.CompletedAt.Equal(completedAt) {
		t.Fatalf("completed run = %+v", completed)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().CompleteArchiveRun(ctx, "00000000-0000-0000-0000-000000000000", repository.ArchiveRunStatusSucceeded, completedAt)
		return ferr
	}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("CompleteArchiveRun unknown = %v, want ErrNotFound", err)
	}
	if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
		_, ferr := r.Archives().CompleteArchiveRun(ctx, run.ArchiveRunID, "bogus", completedAt)
		return ferr
	}); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("CompleteArchiveRun bad status = %v, want ErrInvalidArgument", err)
	}

	gotRun, gotItems, err := reg.Archives().GetArchiveRun(ctx, run.ArchiveRunID)
	if err != nil {
		t.Fatalf("GetArchiveRun: %v", err)
	}
	if gotRun.ArchiveRunID != run.ArchiveRunID || len(gotItems) != 3 {
		t.Fatalf("GetArchiveRun = %+v / %d items", gotRun, len(gotItems))
	}
	if _, _, err := reg.Archives().GetArchiveRun(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("GetArchiveRun unknown = %v, want ErrNotFound", err)
	}

	runs, err := reg.Archives().ListArchiveRuns(ctx, plan.ArchivePlanID)
	if err != nil {
		t.Fatalf("ListArchiveRuns by plan: %v", err)
	}
	if len(runs) != 1 || runs[0].ArchiveRunID != run.ArchiveRunID {
		t.Fatalf("ListArchiveRuns by plan = %+v", runs)
	}
	otherPlan, _, err := reg.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{CreatedAt: started.Add(time.Hour)}, nil)
	if err != nil {
		t.Fatalf("CreateArchivePlan second: %v", err)
	}
	if runs, err := reg.Archives().ListArchiveRuns(ctx, otherPlan.ArchivePlanID); err != nil || len(runs) != 0 {
		t.Fatalf("ListArchiveRuns empty plan = %+v err=%v", runs, err)
	}
	if runs, err := reg.Archives().ListArchiveRuns(ctx, ""); err != nil || len(runs) != 1 {
		t.Fatalf("ListArchiveRuns all = %+v err=%v", runs, err)
	}

	invalidRuns := []struct {
		name  string
		run   repository.ArchiveRun
		items []repository.ArchiveRunItem
		want  error
	}{
		{
			name: "bad status",
			run:  repository.ArchiveRun{Status: "bogus"},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "unknown plan",
			run:  repository.ArchiveRun{ArchivePlanID: "00000000-0000-0000-0000-000000000000"},
			want: repository.ErrFailedPrecondition,
		},
		{
			name: "missing artifact id",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "duplicate artifact",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{ArtifactID: a1.ArtifactID, StorageBackend: repository.StorageBackendGHCR},
				{ArtifactID: a1.ArtifactID, StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrAlreadyExists,
		},
		{
			name: "unknown artifact",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{ArtifactID: "00000000-0000-0000-0000-000000000000", StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrFailedPrecondition,
		},
		{
			name: "unknown candidate",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{ArtifactID: a1.ArtifactID, ArchiveCandidateID: "00000000-0000-0000-0000-000000000000", StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrFailedPrecondition,
		},
		{
			name: "bad backend",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{ArtifactID: a1.ArtifactID, StorageBackend: "ftp"},
			},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "bad item status",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{ArtifactID: a1.ArtifactID, StorageBackend: repository.StorageBackendGHCR, Status: "bogus"},
			},
			want: repository.ErrInvalidArgument,
		},
	}
	for _, tc := range invalidRuns {
		t.Run(tc.name, func(t *testing.T) {
			if err := archiveWithTx(t, reg, func(ctx context.Context, r repository.Registry) error {
				_, _, ferr := r.Archives().CreateArchiveRun(ctx, tc.run, tc.items)
				return ferr
			}); !errors.Is(err, tc.want) {
				t.Fatalf("CreateArchiveRun = %v, want %v", err, tc.want)
			}
		})
	}
}

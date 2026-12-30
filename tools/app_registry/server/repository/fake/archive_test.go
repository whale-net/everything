package fake

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func seedPublishedArtifact(r *Registry, appID, version, digest, buildID string) repository.Artifact {
	return r.SeedArtifact(repository.Artifact{
		Kind:           repository.ArtifactKindImage,
		AppID:          appID,
		Repository:     "ghcr.io/acme/widget",
		Version:        version,
		Digest:         digest,
		BuildID:        buildID,
		PublishedAt:    time.Now().UTC().Add(-time.Hour),
		State:          repository.ArtifactStatePublished,
		Provenance:     repository.ArtifactProvenanceObserved,
		VersionSource:  repository.VersionSourceTag,
		StateChangedAt: time.Now().UTC().Add(-time.Hour),
	})
}

func TestArchiveFake_MarkArchivedTransitionsAndPreservesIdentity(t *testing.T) {
	r := New()
	ctx := context.Background()
	art := seedPublishedArtifact(r, "app-1", "v1.0.0", "sha256:a", "build-a")
	archivedAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	if err := r.RecordArtifactArchiveFailure(ctx, art.ArtifactID, "storage timeout"); err != nil {
		t.Fatalf("RecordArtifactArchiveFailure: %v", err)
	}
	got, err := r.GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: art.ArtifactID})
	if err != nil {
		t.Fatalf("GetArtifact after failure: %v", err)
	}
	if got.ArchiveFailReason != "storage timeout" {
		t.Fatalf("ArchiveFailReason = %q, want storage timeout", got.ArchiveFailReason)
	}
	if got.State != repository.ArtifactStatePublished {
		t.Fatalf("failure changed state to %q, want published", got.State)
	}
	if err := r.RecordArtifactArchiveFailure(ctx, "missing", "x"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("RecordArtifactArchiveFailure unknown = %v, want ErrNotFound", err)
	}

	archived, err := r.MarkArtifactArchived(ctx, art.ArtifactID, archivedAt)
	if err != nil {
		t.Fatalf("MarkArtifactArchived: %v", err)
	}
	if archived.State != repository.ArtifactStateArchived {
		t.Fatalf("State = %q, want archived", archived.State)
	}
	if archived.ArchivedAt == nil || !archived.ArchivedAt.Equal(archivedAt) {
		t.Fatalf("ArchivedAt = %v, want %v", archived.ArchivedAt, archivedAt)
	}
	if !archived.StateChangedAt.Equal(archivedAt) {
		t.Fatalf("StateChangedAt = %v, want %v", archived.StateChangedAt, archivedAt)
	}
	if archived.Digest != art.Digest || archived.BuildID != art.BuildID {
		t.Fatalf("identity changed: digest=%q build=%q, want %q/%q",
			archived.Digest, archived.BuildID, art.Digest, art.BuildID)
	}
	if archived.ArchiveFailReason != "" {
		t.Fatalf("ArchiveFailReason = %q after successful archive, want empty", archived.ArchiveFailReason)
	}

	if _, err := r.MarkArtifactArchived(ctx, art.ArtifactID, archivedAt); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("second MarkArtifactArchived = %v, want ErrArtifactArchived", err)
	}
	if _, err := r.MarkArtifactArchived(ctx, "missing", archivedAt); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("MarkArtifactArchived unknown = %v, want ErrNotFound", err)
	}
}

func TestArchiveFake_MarkArchivedRejectsPreservedAndNonPublished(t *testing.T) {
	r := New()
	ctx := context.Background()
	published := seedPublishedArtifact(r, "app-1", "v1.0.0", "sha256:a", "build-a")
	allocated := r.SeedArtifact(repository.Artifact{
		Kind:          repository.ArtifactKindImage,
		AppID:         "app-1",
		Repository:    "ghcr.io/acme/widget",
		Version:       "v1.0.1",
		State:         repository.ArtifactStateAllocated,
		Provenance:    repository.ArtifactProvenanceObserved,
		VersionSource: repository.VersionSourceRegistry,
	})

	if _, err := r.Archives().PreserveArtifacts(ctx, []string{published.ArtifactID}, "alice", "release"); err != nil {
		t.Fatalf("PreserveArtifacts: %v", err)
	}
	if _, err := r.MarkArtifactArchived(ctx, published.ArtifactID, time.Now().UTC()); !errors.Is(err, repository.ErrArtifactPreserved) {
		t.Fatalf("MarkArtifactArchived preserved = %v, want ErrArtifactPreserved", err)
	}
	got, err := r.GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: published.ArtifactID})
	if err != nil {
		t.Fatalf("GetArtifact: %v", err)
	}
	if got.State != repository.ArtifactStatePublished || got.ArchivedAt != nil {
		t.Fatalf("preserved artifact was archived: %+v", got)
	}

	if _, err := r.MarkArtifactArchived(ctx, allocated.ArtifactID, time.Now().UTC()); !errors.Is(err, repository.ErrFailedPrecondition) {
		t.Fatalf("MarkArtifactArchived allocated = %v, want ErrFailedPrecondition", err)
	}
}

func TestArchiveFake_PreservationAndAuditTrail(t *testing.T) {
	r := New()
	ctx := context.Background()
	a1 := seedPublishedArtifact(r, "app-1", "v1.0.0", "sha256:a1", "build-a1")
	a2 := seedPublishedArtifact(r, "app-2", "v1.0.0", "sha256:a2", "build-a2")

	if _, err := r.Archives().PreserveArtifacts(ctx, nil, "alice", "release"); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("PreserveArtifacts empty = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.Archives().PreserveArtifacts(ctx, []string{a1.ArtifactID, "missing"}, "alice", "release"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("PreserveArtifacts unknown = %v, want ErrNotFound", err)
	}
	if preserved, err := r.Archives().IsArtifactPreserved(ctx, a1.ArtifactID); err != nil || preserved {
		t.Fatalf("a1 preserved after failed batch = %v err=%v, want false", preserved, err)
	}

	markers, err := r.Archives().PreserveArtifacts(ctx, []string{a1.ArtifactID, a1.ArtifactID, a2.ArtifactID}, "alice", "release")
	if err != nil {
		t.Fatalf("PreserveArtifacts: %v", err)
	}
	if len(markers) != 2 {
		t.Fatalf("markers = %d, want 2 (duplicates deduplicated)", len(markers))
	}
	if preserved, err := r.Archives().IsArtifactPreserved(ctx, a1.ArtifactID); err != nil || !preserved {
		t.Fatalf("a1 preserved = %v err=%v, want true", preserved, err)
	}
	if preserved, err := r.Archives().IsArtifactPreserved(ctx, "missing"); !errors.Is(err, repository.ErrNotFound) || preserved {
		t.Fatalf("IsArtifactPreserved unknown = %v err=%v, want ErrNotFound,false", preserved, err)
	}

	if _, err := r.Archives().PreserveArtifacts(ctx, []string{a1.ArtifactID}, "bob", "second"); err != nil {
		t.Fatalf("PreserveArtifacts repeat: %v", err)
	}
	if err := r.Archives().UnpreserveArtifact(ctx, a1.ArtifactID, "carol", "danger-zone"); err != nil {
		t.Fatalf("UnpreserveArtifact: %v", err)
	}
	if preserved, err := r.Archives().IsArtifactPreserved(ctx, a1.ArtifactID); err != nil || preserved {
		t.Fatalf("a1 preserved after unpreserve = %v err=%v, want false", preserved, err)
	}
	// Unpreserving an unpreserved artifact is a no-op and adds no event.
	if err := r.Archives().UnpreserveArtifact(ctx, a1.ArtifactID, "carol", "again"); err != nil {
		t.Fatalf("second UnpreserveArtifact: %v", err)
	}
	if err := r.Archives().UnpreserveArtifact(ctx, "missing", "carol", "x"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("UnpreserveArtifact unknown = %v, want ErrNotFound", err)
	}

	events, err := r.Archives().ListPreservationEvents(ctx, a1.ArtifactID)
	if err != nil {
		t.Fatalf("ListPreservationEvents: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}
	preserves, unpreserves := 0, 0
	for _, e := range events {
		if e.ArtifactID != a1.ArtifactID || e.PreservationEventID == "" {
			t.Fatalf("malformed event: %+v", e)
		}
		switch e.Action {
		case repository.PreservationActionPreserve:
			preserves++
		case repository.PreservationActionUnpreserve:
			unpreserves++
			if e.Actor != "carol" || e.Reason != "danger-zone" {
				t.Fatalf("unpreserve event actor/reason = %q/%q", e.Actor, e.Reason)
			}
		default:
			t.Fatalf("unexpected action %q", e.Action)
		}
	}
	if preserves != 2 || unpreserves != 1 {
		t.Fatalf("preserve/unpreserve events = %d/%d, want 2/1", preserves, unpreserves)
	}

	all, err := r.Archives().ListArtifactPreservations(ctx, nil)
	if err != nil {
		t.Fatalf("ListArtifactPreservations all: %v", err)
	}
	if len(all) != 1 || all[0].ArtifactID != a2.ArtifactID {
		t.Fatalf("all preservations = %+v, want only a2", all)
	}
	filtered, err := r.Archives().ListArtifactPreservations(ctx, []string{a1.ArtifactID})
	if err != nil {
		t.Fatalf("ListArtifactPreservations filtered: %v", err)
	}
	if len(filtered) != 0 {
		t.Fatalf("filtered preservations = %+v, want none for a1", filtered)
	}
}

func TestArchiveFake_PlanStoreValidationAndPagination(t *testing.T) {
	r := New()
	ctx := context.Background()
	a1 := seedPublishedArtifact(r, "app-1", "v1.0.0", "sha256:p1", "build-p1")
	a2 := seedPublishedArtifact(r, "app-2", "v1.0.0", "sha256:p2", "build-p2")

	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	candidates := []repository.ArchiveCandidate{
		{
			ArtifactID:      a1.ArtifactID,
			OwnerID:         "app-1",
			OwnerFullName:   "acme-widget",
			Kind:            repository.ArtifactKindImage,
			Version:         "v1.0.0",
			StorageBackend:  repository.StorageBackendGHCR,
			TargetReference: "ghcr.io/acme/widget:v1.0.0",
			Reason:          "older than retention window",
		},
		{
			ArtifactID:      a2.ArtifactID,
			OwnerID:         "app-2",
			OwnerFullName:   "acme-gadget",
			Kind:            repository.ArtifactKindImage,
			Version:         "v1.0.0",
			StorageBackend:  repository.StorageBackendS3,
			TargetReference: "s3://bucket/gadget",
			Reason:          "superseded",
			Preserved:       true,
		},
	}
	plan, created, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{
		CreatedAt:      base,
		TriggerKind:    repository.ArchivePlanTriggerManual,
		TriggeredBy:    "alice",
		ProtectedCount: 3,
		ExcludedCount:  4,
		PreservedCount: 1,
		CandidateCount: 2,
	}, candidates)
	if err != nil {
		t.Fatalf("CreateArchivePlan: %v", err)
	}
	if plan.ArchivePlanID == "" || plan.Status != repository.ArchivePlanStatusAccumulated {
		t.Fatalf("plan = %+v, want generated id and default accumulated status", plan)
	}
	if plan.ProtectedCount != 3 || plan.ExcludedCount != 4 || plan.PreservedCount != 1 || plan.CandidateCount != 2 {
		t.Fatalf("plan counts = %+v", plan)
	}
	if len(created) != 2 {
		t.Fatalf("candidates = %d, want 2", len(created))
	}
	for _, c := range created {
		if c.ArchiveCandidateID == "" || c.ArchivePlanID != plan.ArchivePlanID {
			t.Fatalf("candidate ids = %+v", c)
		}
	}
	if !created[1].Preserved {
		t.Fatalf("preserved flag lost: %+v", created[1])
	}

	gotPlan, gotCandidates, err := r.Archives().GetArchivePlan(ctx, plan.ArchivePlanID)
	if err != nil {
		t.Fatalf("GetArchivePlan: %v", err)
	}
	if gotPlan.ArchivePlanID != plan.ArchivePlanID || len(gotCandidates) != 2 {
		t.Fatalf("GetArchivePlan = %+v / %d candidates", gotPlan, len(gotCandidates))
	}
	if _, _, err := r.Archives().GetArchivePlan(ctx, "missing"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("GetArchivePlan unknown = %v, want ErrNotFound", err)
	}

	invalid := []struct {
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
			name:       "missing artifact id",
			plan:       repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{{Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR}},
			want:       repository.ErrInvalidArgument,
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
			name: "unknown artifact",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{{ArtifactID: "missing", Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR}},
			want: repository.ErrFailedPrecondition,
		},
		{
			name: "bad kind",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{{ArtifactID: a1.ArtifactID, Kind: "tarball", StorageBackend: repository.StorageBackendGHCR}},
			want: repository.ErrInvalidArgument,
		},
		{
			name: "bad backend",
			plan: repository.ArchivePlan{},
			candidates: []repository.ArchiveCandidate{{ArtifactID: a1.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: "ftp"}},
			want: repository.ErrInvalidArgument,
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := r.Archives().CreateArchivePlan(ctx, tc.plan, tc.candidates); !errors.Is(err, tc.want) {
				t.Fatalf("CreateArchivePlan = %v, want %v", err, tc.want)
			}
		})
	}

	for i, ts := range []time.Time{base.Add(1 * time.Hour), base.Add(2 * time.Hour)} {
		p, _, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{CreatedAt: ts}, nil)
		if err != nil {
			t.Fatalf("seed plan %d: %v", i, err)
		}
		if p.CreatedAt != ts {
			t.Fatalf("plan CreatedAt = %v, want %v", p.CreatedAt, ts)
		}
	}
	firstPage, token, err := r.Archives().ListArchivePlans(ctx, 2, "")
	if err != nil {
		t.Fatalf("ListArchivePlans first: %v", err)
	}
	if len(firstPage) != 2 || token == "" {
		t.Fatalf("first page len=%d token=%q, want 2 and non-empty", len(firstPage), token)
	}
	if !firstPage[0].CreatedAt.Equal(base.Add(2*time.Hour)) || !firstPage[1].CreatedAt.Equal(base.Add(1*time.Hour)) {
		t.Fatalf("first page not newest-first: %+v", firstPage)
	}
	secondPage, token2, err := r.Archives().ListArchivePlans(ctx, 2, token)
	if err != nil {
		t.Fatalf("ListArchivePlans second: %v", err)
	}
	if len(secondPage) != 1 || token2 != "" || !secondPage[0].CreatedAt.Equal(base) {
		t.Fatalf("second page = %+v token=%q, want original plan only", secondPage, token2)
	}
	if _, _, err := r.Archives().ListArchivePlans(ctx, 2, "bad-token"); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("ListArchivePlans bad token = %v, want ErrInvalidArgument", err)
	}
}

func TestArchiveFake_RunItemsOutcomesAndCompletion(t *testing.T) {
	r := New()
	ctx := context.Background()
	a1 := seedPublishedArtifact(r, "app-1", "v1.0.0", "sha256:r1", "build-r1")
	a2 := seedPublishedArtifact(r, "app-2", "v1.0.0", "sha256:r2", "build-r2")
	a3 := seedPublishedArtifact(r, "app-3", "v1.0.0", "sha256:r3", "build-r3")

	plan, candidates, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{}, []repository.ArchiveCandidate{
		{ArtifactID: a1.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendGHCR},
		{ArtifactID: a2.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendS3},
		{ArtifactID: a3.ArtifactID, Kind: repository.ArtifactKindImage, StorageBackend: repository.StorageBackendChartMuseum},
	})
	if err != nil {
		t.Fatalf("CreateArchivePlan: %v", err)
	}

	started := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	run, items, err := r.Archives().CreateArchiveRun(ctx, repository.ArchiveRun{
		ArchivePlanID: plan.ArchivePlanID,
		StartedAt:     started,
	}, []repository.ArchiveRunItem{
		{ArchiveCandidateID: candidates[0].ArchiveCandidateID, ArtifactID: a1.ArtifactID, StorageBackend: repository.StorageBackendGHCR, TargetReference: "ghcr.io/a1"},
		{ArchiveCandidateID: candidates[1].ArchiveCandidateID, ArtifactID: a2.ArtifactID, StorageBackend: repository.StorageBackendS3, TargetReference: "s3://a2"},
		{ArchiveCandidateID: candidates[2].ArchiveCandidateID, ArtifactID: a3.ArtifactID, StorageBackend: repository.StorageBackendChartMuseum, TargetReference: "chartmuseum/a3"},
	})
	if err != nil {
		t.Fatalf("CreateArchiveRun: %v", err)
	}
	if run.ArchiveRunID == "" || run.Status != repository.ArchiveRunStatusRunning || run.StartedAt != started {
		t.Fatalf("run = %+v", run)
	}
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	for _, it := range items {
		if it.ArchiveRunItemID == "" || it.ArchiveRunID != run.ArchiveRunID || it.Status != repository.ArchiveRunItemStatusPending {
			t.Fatalf("item = %+v", it)
		}
	}

	done := started.Add(5 * time.Minute)
	succeeded, err := r.Archives().RecordArchiveRunItemOutcome(ctx, items[0].ArchiveRunItemID, repository.ArchiveRunItemStatusSucceeded, "ignored", done)
	if err != nil {
		t.Fatalf("RecordArchiveRunItemOutcome succeeded: %v", err)
	}
	if succeeded.Status != repository.ArchiveRunItemStatusSucceeded || succeeded.FailureReason != "" ||
		succeeded.CompletedAt == nil || !succeeded.CompletedAt.Equal(done) {
		t.Fatalf("succeeded item = %+v", succeeded)
	}
	failed, err := r.Archives().RecordArchiveRunItemOutcome(ctx, items[1].ArchiveRunItemID, repository.ArchiveRunItemStatusFailed, "403 denied", done)
	if err != nil {
		t.Fatalf("RecordArchiveRunItemOutcome failed: %v", err)
	}
	if failed.FailureReason != "403 denied" {
		t.Fatalf("failed item FailureReason = %q", failed.FailureReason)
	}
	if _, err := r.Archives().RecordArchiveRunItemOutcome(ctx, items[2].ArchiveRunItemID, repository.ArchiveRunItemStatusSkipped, "ignored", done); err != nil {
		t.Fatalf("RecordArchiveRunItemOutcome skipped: %v", err)
	}
	if _, err := r.Archives().RecordArchiveRunItemOutcome(ctx, "missing", repository.ArchiveRunItemStatusSucceeded, "", done); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("RecordArchiveRunItemOutcome unknown = %v, want ErrNotFound", err)
	}
	if _, err := r.Archives().RecordArchiveRunItemOutcome(ctx, items[0].ArchiveRunItemID, "bogus", "", done); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("RecordArchiveRunItemOutcome bad status = %v, want ErrInvalidArgument", err)
	}

	completedAt := done.Add(time.Minute)
	completed, err := r.Archives().CompleteArchiveRun(ctx, run.ArchiveRunID, repository.ArchiveRunStatusPartialFailure, completedAt)
	if err != nil {
		t.Fatalf("CompleteArchiveRun: %v", err)
	}
	if completed.Status != repository.ArchiveRunStatusPartialFailure ||
		completed.SucceededCount != 1 || completed.FailedCount != 1 || completed.SkippedCount != 1 ||
		completed.CompletedAt == nil || !completed.CompletedAt.Equal(completedAt) {
		t.Fatalf("completed run = %+v", completed)
	}
	if _, err := r.Archives().CompleteArchiveRun(ctx, "missing", repository.ArchiveRunStatusSucceeded, completedAt); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("CompleteArchiveRun unknown = %v, want ErrNotFound", err)
	}
	if _, err := r.Archives().CompleteArchiveRun(ctx, run.ArchiveRunID, "bogus", completedAt); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("CompleteArchiveRun bad status = %v, want ErrInvalidArgument", err)
	}

	gotRun, gotItems, err := r.Archives().GetArchiveRun(ctx, run.ArchiveRunID)
	if err != nil {
		t.Fatalf("GetArchiveRun: %v", err)
	}
	if gotRun.ArchiveRunID != run.ArchiveRunID || len(gotItems) != 3 {
		t.Fatalf("GetArchiveRun = %+v / %d items", gotRun, len(gotItems))
	}
	if _, _, err := r.Archives().GetArchiveRun(ctx, "missing"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("GetArchiveRun unknown = %v, want ErrNotFound", err)
	}

	runs, err := r.Archives().ListArchiveRuns(ctx, plan.ArchivePlanID)
	if err != nil {
		t.Fatalf("ListArchiveRuns by plan: %v", err)
	}
	if len(runs) != 1 || runs[0].ArchiveRunID != run.ArchiveRunID {
		t.Fatalf("ListArchiveRuns by plan = %+v", runs)
	}
	otherPlan, _, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{CreatedAt: started.Add(time.Hour)}, nil)
	if err != nil {
		t.Fatalf("CreateArchivePlan second: %v", err)
	}
	if runs, err := r.Archives().ListArchiveRuns(ctx, otherPlan.ArchivePlanID); err != nil || len(runs) != 0 {
		t.Fatalf("ListArchiveRuns empty plan = %+v err=%v", runs, err)
	}
	if runs, err := r.Archives().ListArchiveRuns(ctx, ""); err != nil || len(runs) != 1 {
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
			run:  repository.ArchiveRun{ArchivePlanID: "missing"},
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
				{ArtifactID: "missing", StorageBackend: repository.StorageBackendGHCR},
			},
			want: repository.ErrFailedPrecondition,
		},
		{
			name: "unknown candidate",
			run:  repository.ArchiveRun{},
			items: []repository.ArchiveRunItem{
				{ArtifactID: a1.ArtifactID, ArchiveCandidateID: "missing", StorageBackend: repository.StorageBackendGHCR},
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
			if _, _, err := r.Archives().CreateArchiveRun(ctx, tc.run, tc.items); !errors.Is(err, tc.want) {
				t.Fatalf("CreateArchiveRun = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestArchiveFake_ArchivedArtifactRejectedByWritePaths(t *testing.T) {
	r := New()
	ctx := context.Background()
	art := seedPublishedArtifact(r, "app-1", "v1.0.0", "sha256:arch", "build-arch")
	if _, err := r.MarkArtifactArchived(ctx, art.ArtifactID, time.Now().UTC()); err != nil {
		t.Fatalf("MarkArtifactArchived: %v", err)
	}

	request := repository.Artifact{
		Kind:       repository.ArtifactKindImage,
		AppID:      "app-1",
		Repository: "ghcr.io/acme/widget",
		Version:    "v1.0.0",
		Digest:     "sha256:arch",
		BuildID:    "build-arch",
	}
	if _, _, err := r.RecordArtifact(ctx, request, nil); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("RecordArtifact archived same digest = %v, want ErrArtifactArchived", err)
	}
	request.Digest = "sha256:different"
	if _, _, err := r.RecordArtifact(ctx, request, nil); !errors.Is(err, repository.ErrArtifactArchivedConflict) {
		t.Fatalf("RecordArtifact archived different digest = %v, want ErrArtifactArchivedConflict", err)
	}
	if _, err := r.BeginPublish(ctx, repository.ArtifactKindImage, "app-1", "v1.0.0", "build-new", "ghcr.io/acme/widget", repository.VersionSourceTag); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("BeginPublish archived = %v, want ErrArtifactArchived", err)
	}
	if _, err := r.FailPublish(ctx, repository.ArtifactKindImage, "app-1", "v1.0.0", "oops"); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("FailPublish archived = %v, want ErrArtifactArchived", err)
	}
	if _, _, err := r.AdoptArtifact(ctx, request, nil, "recover", "alice"); !errors.Is(err, repository.ErrArtifactArchived) {
		t.Fatalf("AdoptArtifact archived = %v, want ErrArtifactArchived", err)
	}
}

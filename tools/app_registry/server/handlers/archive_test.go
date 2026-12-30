package handlers

import (
	"context"
	"strings"
	"testing"
	"time"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func artifactIDByOwnerVersion(t *testing.T, repo repository.Registry, owner string, kind repository.ArtifactKind, version string) string {
	t.Helper()
	a, err := repo.Artifacts().GetArtifact(context.Background(), repository.ArtifactLookup{
		OwnerFullName: owner, Kind: kind, Version: version,
	})
	if err != nil {
		t.Fatalf("lookup artifact %s %s %s: %v", owner, kind, version, err)
	}
	return a.ArtifactID
}

func archiveViaRPC(t *testing.T, srv *ArtifactServer, artifactID string) *pb.Artifact {
	t.Helper()
	resp, err := srv.ArchiveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.ArchiveArtifactRequest{
		ArtifactId: artifactID, Reason: "retention",
	})
	if err != nil {
		t.Fatalf("ArchiveArtifact: %v", err)
	}
	return resp.Artifact
}

func TestRecordArtifact_ArchivedSameDigestIdempotentDifferentDigestConflict(t *testing.T) {
	f := newPromotionFixture(t)
	ctx := authedCtx()
	artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")
	original, err := f.repo.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: artifactID})
	if err != nil {
		t.Fatal(err)
	}

	archived := archiveViaRPC(t, f.art, artifactID)
	if archived.State != pb.ArtifactState_ARTIFACT_STATE_ARCHIVED || archived.ArchivedAt == 0 {
		t.Fatalf("ArchiveArtifact response = %+v, want archived with timestamp", archived)
	}

	replay, err := f.art.RecordArtifact(ctx, &pb.RecordArtifactRequest{
		BuildId:        original.BuildID,
		Kind:           pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		OwnerFullName:  "demo-image-app",
		Digest:         original.Digest,
		Version:        "v1.0.0",
		IdempotencyKey: "record-archived-replay",
	})
	if err != nil {
		t.Fatalf("same-digest replay on archived version should be idempotent, got %v", err)
	}
	if !replay.AlreadyRecorded || replay.Artifact.ArtifactId != artifactID {
		t.Fatalf("replay response = %+v, want AlreadyRecorded=true for %s", replay, artifactID)
	}
	if replay.Artifact.State != pb.ArtifactState_ARTIFACT_STATE_ARCHIVED {
		t.Fatalf("replay state = %v, want ARCHIVED", replay.Artifact.State)
	}

	_, err = f.art.RecordArtifact(ctx, &pb.RecordArtifactRequest{
		BuildId:        original.BuildID,
		Kind:           pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		OwnerFullName:  "demo-image-app",
		Digest:         "sha256:different-digest",
		Version:        "v1.0.0",
		IdempotencyKey: "record-archived-conflict",
	})
	requireCode(t, err, codes.AlreadyExists, "RecordArtifact archived conflict")
	if !strings.Contains(err.Error(), "archived") {
		t.Fatalf("conflict error %q should mention archived", err.Error())
	}
}

func TestAllocateVersion_PreventsArchivedVersionReuse(t *testing.T) {
	f := newPromotionFixture(t)
	ctx := authedCtx()
	artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")
	archiveViaRPC(t, f.art, artifactID)

	_, err := f.art.AllocateVersion(ctx, &pb.AllocateVersionRequest{
		Kind:            pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		OwnerFullName:   "demo-image-app",
		ExplicitVersion: "v1.0.0",
		IdempotencyKey:  "alloc-archived-explicit",
	})
	requireCode(t, err, codes.AlreadyExists, "AllocateVersion explicit archived version")

	next, err := f.art.AllocateVersion(ctx, &pb.AllocateVersionRequest{
		Kind:           pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		OwnerFullName:  "demo-image-app",
		Increment:      "patch",
		IdempotencyKey: "alloc-archived-next",
	})
	if err != nil {
		t.Fatalf("auto-increment after archived latest: %v", err)
	}
	if next.Version != "v1.0.1" {
		t.Fatalf("next version = %q, want v1.0.1", next.Version)
	}
}

func TestArchivedArtifact_ReadVisibility(t *testing.T) {
	f := newPromotionFixture(t)
	ctx := authedCtx()
	artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")

	if err := f.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		return r.Artifacts().RecordArtifactArchiveFailure(ctx, artifactID, "blob delete timed out")
	}); err != nil {
		t.Fatalf("RecordArtifactArchiveFailure: %v", err)
	}
	got, err := f.art.GetArtifact(ctx, &pb.GetArtifactRequest{ArtifactId: artifactID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Artifact.ArchiveFailReason != "blob delete timed out" {
		t.Fatalf("archive_fail_reason = %q", got.Artifact.ArchiveFailReason)
	}

	archiveViaRPC(t, f.art, artifactID)

	got, err = f.art.GetArtifact(ctx, &pb.GetArtifactRequest{ArtifactId: artifactID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Artifact.State != pb.ArtifactState_ARTIFACT_STATE_ARCHIVED || got.Artifact.ArchivedAt == 0 {
		t.Fatalf("GetArtifact archived = %+v", got.Artifact)
	}
	list, err := f.art.ListArtifacts(ctx, &pb.ListArtifactsRequest{OwnerFullName: "demo-image-app"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Artifacts) != 1 || list.Artifacts[0].State != pb.ArtifactState_ARTIFACT_STATE_ARCHIVED {
		t.Fatalf("ListArtifacts = %+v, want archived row still visible", list.Artifacts)
	}
}

func TestPreserve_Unpreserve_AuditTrailAndArchiveRejection(t *testing.T) {
	f := newPromotionFixture(t)
	artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")

	preserve, err := f.art.PreserveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.PreserveArtifactRequest{
		ArtifactId: artifactID, Reason: "compliance hold",
	})
	if err != nil {
		t.Fatalf("PreserveArtifact: %v", err)
	}
	if preserve.Preservation.ArtifactId != artifactID || preserve.Preservation.PreservedBy != "test-user" || preserve.Preservation.Reason != "compliance hold" {
		t.Fatalf("preservation = %+v", preserve.Preservation)
	}

	got, err := f.art.GetArtifact(authedCtx(), &pb.GetArtifactRequest{ArtifactId: artifactID})
	if err != nil || !got.Artifact.Preserved {
		t.Fatalf("GetArtifact preserved = %v, err=%v", got.GetArtifact().GetPreserved(), err)
	}
	list, err := f.art.ListArtifacts(authedCtx(), &pb.ListArtifactsRequest{OwnerFullName: "demo-image-app"})
	if err != nil || len(list.Artifacts) != 1 || !list.Artifacts[0].Preserved {
		t.Fatalf("ListArtifacts preserved = %+v, err=%v", list.GetArtifacts(), err)
	}
	preservedList, err := f.art.ListArtifactPreservations(authedCtx(), &pb.ListArtifactPreservationsRequest{ArtifactIds: []string{artifactID}})
	if err != nil || len(preservedList.Preservations) != 1 || preservedList.Preservations[0].ArtifactId != artifactID {
		t.Fatalf("preservations while preserved = %+v, err=%v", preservedList.GetPreservations(), err)
	}

	_, err = f.art.ArchiveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.ArchiveArtifactRequest{ArtifactId: artifactID})
	requireCode(t, err, codes.FailedPrecondition, "ArchiveArtifact preserved")
	if !strings.Contains(err.Error(), "preserved") {
		t.Fatalf("archive preserved error %q should mention preserved", err.Error())
	}
	still, err := f.art.GetArtifact(authedCtx(), &pb.GetArtifactRequest{ArtifactId: artifactID})
	if err != nil || still.Artifact.State == pb.ArtifactState_ARTIFACT_STATE_ARCHIVED {
		t.Fatalf("preserved artifact archived: %+v, err=%v", still.GetArtifact(), err)
	}

	if _, err := f.art.UnpreserveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.UnpreserveArtifactRequest{
		ArtifactId: artifactID, Reason: "hold lifted",
	}); err != nil {
		t.Fatalf("UnpreserveArtifact: %v", err)
	}
	events, err := f.art.ListPreservationEvents(authedCtx(), &pb.ListPreservationEventsRequest{ArtifactId: artifactID})
	if err != nil {
		t.Fatal(err)
	}
	if len(events.Events) != 2 ||
		events.Events[0].Action != "preserve" || events.Events[0].Actor != "test-user" || events.Events[0].Reason != "compliance hold" ||
		events.Events[1].Action != "unpreserve" || events.Events[1].Actor != "test-user" || events.Events[1].Reason != "hold lifted" {
		t.Fatalf("preservation events = %+v", events.Events)
	}
	preservations, err := f.art.ListArtifactPreservations(authedCtx(), &pb.ListArtifactPreservationsRequest{ArtifactIds: []string{artifactID}})
	if err != nil || len(preservations.Preservations) != 0 {
		t.Fatalf("preservations after unpreserve = %+v, err=%v", preservations.GetPreservations(), err)
	}

	archiveViaRPC(t, f.art, artifactID)
}

func TestArchivePreserve_Authorization(t *testing.T) {
	f := newPromotionFixture(t)
	artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")
	otherID := artifactIDByOwnerVersion(t, f.repo, "demo-none-app", repository.ArtifactKindImage, "v1.0.0")

	t.Run("PreserveArtifact", func(t *testing.T) {
		_, err := f.art.PreserveArtifact(ctxWithRoles(auth.RoleBuilder), &pb.PreserveArtifactRequest{ArtifactId: artifactID})
		requireCode(t, err, codes.PermissionDenied, "PreserveArtifact builder")
		_, err = f.art.PreserveArtifact(context.Background(), &pb.PreserveArtifactRequest{ArtifactId: artifactID})
		requireCode(t, err, codes.Unauthenticated, "PreserveArtifact anonymous")
		if _, err := f.art.PreserveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.PreserveArtifactRequest{ArtifactId: artifactID}); err != nil {
			t.Fatalf("admin preserve: %v", err)
		}
	})

	t.Run("PreserveArtifacts", func(t *testing.T) {
		_, err := f.art.PreserveArtifacts(ctxWithRoles(auth.RoleBuilder), &pb.PreserveArtifactsRequest{ArtifactIds: []string{artifactID, otherID}})
		requireCode(t, err, codes.PermissionDenied, "PreserveArtifacts builder")
		bulk, err := f.art.PreserveArtifacts(ctxWithRoles(auth.RoleAdmin), &pb.PreserveArtifactsRequest{ArtifactIds: []string{artifactID, otherID}, Reason: "bulk"})
		if err != nil || len(bulk.Preservations) != 2 {
			t.Fatalf("admin bulk preserve = %+v, err=%v", bulk, err)
		}
	})

	t.Run("UnpreserveArtifact", func(t *testing.T) {
		_, err := f.art.UnpreserveArtifact(ctxWithRoles(auth.RoleBuilder), &pb.UnpreserveArtifactRequest{ArtifactId: artifactID})
		requireCode(t, err, codes.PermissionDenied, "UnpreserveArtifact builder")
		_, err = f.art.UnpreserveArtifact(context.Background(), &pb.UnpreserveArtifactRequest{ArtifactId: artifactID})
		requireCode(t, err, codes.Unauthenticated, "UnpreserveArtifact anonymous")
		if _, err := f.art.UnpreserveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.UnpreserveArtifactRequest{ArtifactId: artifactID}); err != nil {
			t.Fatalf("admin unpreserve: %v", err)
		}
	})
}

func TestArchivePlan_RPCs(t *testing.T) {
	f := newPromotionFixture(t)
	ctx := authedCtx()
	artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")

	var accumulatedPlanID, completedPlanID string
	if err := f.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		p, _, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{
			CreatedAt:      time.Now().UTC().Add(-time.Minute),
			TriggerKind:    repository.ArchivePlanTriggerManual,
			TriggeredBy:    "alice",
			ProtectedCount: 3, ExcludedCount: 4, PreservedCount: 1, CandidateCount: 2,
		}, []repository.ArchiveCandidate{{
			ArtifactID: artifactID, OwnerID: "app-1", OwnerFullName: "demo-image-app",
			Kind: repository.ArtifactKindImage, Version: "v1.0.0",
			StorageBackend: repository.StorageBackendGHCR, TargetReference: "ghcr.io/demo/image-app:v1.0.0",
			Reason: "superseded patch", Preserved: true,
		}})
		if err != nil {
			return err
		}
		accumulatedPlanID = p.ArchivePlanID

		completed, _, err := r.Archives().CreateArchivePlan(ctx, repository.ArchivePlan{
			CreatedAt:      time.Now().UTC(),
			TriggerKind:    repository.ArchivePlanTriggerSchedule,
			TriggeredBy:    "cron",
			Status:         repository.ArchivePlanStatusCompleted,
			CandidateCount: 5,
		}, nil)
		if err != nil {
			return err
		}
		completedPlanID = completed.ArchivePlanID
		return nil
	}); err != nil {
		t.Fatalf("seed archive plans: %v", err)
	}

	plans, err := f.art.ListArchivePlans(authedCtx(), &pb.ListArchivePlansRequest{})
	if err != nil {
		t.Fatalf("ListArchivePlans: %v", err)
	}
	if len(plans.Plans) != 2 || plans.Plans[0].ArchivePlanId != completedPlanID || plans.Plans[1].ArchivePlanId != accumulatedPlanID {
		t.Fatalf("ListArchivePlans = %+v", plans.Plans)
	}

	got, err := f.art.GetArchivePlan(authedCtx(), &pb.GetArchivePlanRequest{ArchivePlanId: accumulatedPlanID})
	if err != nil {
		t.Fatalf("GetArchivePlan: %v", err)
	}
	if got.Plan.TriggeredBy != "alice" || got.Plan.CandidateCount != 2 || len(got.Candidates) != 1 {
		t.Fatalf("GetArchivePlan = %+v candidates=%+v", got.Plan, got.Candidates)
	}
	c := got.Candidates[0]
	if c.ArtifactId != artifactID || c.Kind != pb.ArtifactKind_ARTIFACT_KIND_IMAGE ||
		c.StorageBackend != "ghcr" || c.OwnerFullName != "demo-image-app" || !c.Preserved || c.Reason != "superseded patch" {
		t.Fatalf("candidate = %+v", c)
	}

	summary, err := f.art.GetArchivePlanSummary(authedCtx(), &pb.GetArchivePlanSummaryRequest{})
	if err != nil {
		t.Fatalf("GetArchivePlanSummary: %v", err)
	}
	s := summary.Summary
	if s.TotalPlans != 2 || s.AccumulatedPlans != 1 || s.CompletedPlans != 1 || s.PendingCandidates != 2 {
		t.Fatalf("summary = %+v", s)
	}

	_, err = f.art.GetArchivePlan(authedCtx(), &pb.GetArchivePlanRequest{ArchivePlanId: "00000000-0000-0000-0000-000000000000"})
	requireCode(t, err, codes.NotFound, "GetArchivePlan unknown")
}

func TestPromote_Rollback_RejectArchivedArtifact(t *testing.T) {
	t.Run("promote", func(t *testing.T) {
		f := newPromotionFixture(t)
		artifactID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")
		archiveViaRPC(t, f.art, artifactID)

		_, err := f.promo.Promote(authedCtx(), promoteReq("dev", "demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "promote-archived"))
		requireCode(t, err, codes.FailedPrecondition, "Promote archived")
		if !strings.Contains(err.Error(), "archived") || !strings.Contains(err.Error(), "backing blob has been removed") {
			t.Fatalf("error %q should state archived and backing blob removed", err.Error())
		}
	})

	t.Run("rollback", func(t *testing.T) {
		f := newPromotionFixture(t)
		ctx := authedCtx()
		if _, err := f.promo.Promote(ctx, promoteReq("dev", "demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "rb-archived-v1")); err != nil {
			t.Fatal(err)
		}
		build := mustRecordBuild(t, f.art, "run-rb-archived-v2")
		mustRecordArtifact(t, f.art, &pb.RecordArtifactRequest{
			BuildId: build.BuildId, Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
			OwnerFullName: "demo-image-app", Digest: "sha256:imageapp-archived-v2", Version: "v2.0.0",
			IdempotencyKey: "rb-archived-v2",
		})
		v2 := promoteReq("dev", "demo-image-app", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, "rb-archived-v2-promote")
		v2.Version = "v2.0.0"
		if _, err := f.promo.Promote(ctx, v2); err != nil {
			t.Fatal(err)
		}
		v1ID := artifactIDByOwnerVersion(t, f.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")
		archiveViaRPC(t, f.art, v1ID)

		_, err := f.promo.Rollback(ctx, &pb.RollbackRequest{
			EnvironmentKey: "dev", OwnerFullName: "demo-image-app",
			Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, IdempotencyKey: "rb-archived-attempt",
		})
		requireCode(t, err, codes.FailedPrecondition, "Rollback archived")
		if !strings.Contains(err.Error(), "archived") || !strings.Contains(err.Error(), "backing blob has been removed") {
			t.Fatalf("error %q should state archived and backing blob removed", err.Error())
		}
	})
}

func TestDownload_RejectsArchivedBinary(t *testing.T) {
	f := seedBinaries(t)
	ctx := context.Background()
	artifactID := artifactIDByOwnerVersion(t, f.repo, "beta-tool", repository.ArtifactKindBinary, "v2.0.0")
	f.promote(t, "prod", "beta-tool", "v2.0.0")
	archiveViaRPC(t, f.srv, artifactID)

	_, err := f.srv.ResolveBinary(ctx, &pb.ResolveBinaryRequest{
		Binary: "beta/tool", Version: "v2.0.0", Os: "darwin", Arch: "arm64",
	})
	requireCode(t, err, codes.FailedPrecondition, "ResolveBinary archived")
	if !strings.Contains(err.Error(), "archived") || !strings.Contains(err.Error(), "backing blob has been removed") {
		t.Fatalf("ResolveBinary error %q", err.Error())
	}

	_, err = f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{
		Binary: "beta/tool", Version: "v2.0.0", Os: "darwin", Arch: "arm64",
	})
	requireCode(t, err, codes.FailedPrecondition, "ResolveBinaryURL archived")

	_, err = f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{
		Binary: "beta/tool", Environment: "prod", Os: "darwin", Arch: "arm64",
	})
	requireCode(t, err, codes.FailedPrecondition, "ResolvePromotedBinary archived")
	_, err = f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{
		Binary: "beta/tool", Environment: "prod",
	})
	requireCode(t, err, codes.FailedPrecondition, "ResolvePromotedBinary archived without platform")
}

func TestDownload_RejectsArchivedFirmware(t *testing.T) {
	f := newResolveFirmwareFixture(t, "blobs")
	if _, err := fwPromote(f, "dev", 5, "p-fw-archived"); err != nil {
		t.Fatal(err)
	}
	artifactID := artifactIDByOwnerVersion(t, f.repo, "leaflab-fw", repository.ArtifactKindFirmware, "b5")
	archiveViaRPC(t, f.art, artifactID)

	_, err := f.art.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: artifactID})
	requireCode(t, err, codes.FailedPrecondition, "DownloadFirmware archived")
	if !strings.Contains(err.Error(), "archived") || !strings.Contains(err.Error(), "backing blob has been removed") {
		t.Fatalf("DownloadFirmware error %q", err.Error())
	}

	_, err = f.art.ResolvePromotedFirmware(context.Background(), &pb.ResolvePromotedFirmwareRequest{
		Domain: "leaflab", Name: "fw", Environment: "dev",
	})
	requireCode(t, err, codes.FailedPrecondition, "ResolvePromotedFirmware archived")
}

func TestArchiveArtifact_NonPublishedRejected(t *testing.T) {
	_, artSrv, _ := setup(t)
	ctx := authedCtx()
	build := recordBuild(t, artSrv, "run-archive-nonpub")
	if _, err := artSrv.BeginPublish(ctx, &pb.BeginPublishRequest{
		BuildId: build.BuildId, Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		OwnerFullName: "demo-image-app", Version: "v1.0.0", Repository: "ghcr.io/demo/image-app",
		IdempotencyKey: "archive-nonpub-begin",
	}); err != nil {
		t.Fatal(err)
	}
	id := artifactIDByOwnerVersion(t, artSrv.repo, "demo-image-app", repository.ArtifactKindImage, "v1.0.0")
	_, err := artSrv.ArchiveArtifact(ctxWithRoles(auth.RoleAdmin), &pb.ArchiveArtifactRequest{ArtifactId: id})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("archive publishing artifact = %v, want FailedPrecondition", err)
	}
}

package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/whale-net/everything/libs/go/logging"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var archiveLog = logging.Get("app-registry-handlers")

// archivedArtifactError is FR-6's rejection for operations targeting an
// archived artifact: its metadata remains visible, but its backing blob is gone.
func archivedArtifactError(artifactID string) error {
	return status.Errorf(codes.FailedPrecondition,
		"artifact %s is archived and its backing blob has been removed", artifactID)
}

// ArchiveArtifact marks an artifact archived after its backing object has
// been removed. Preserved artifacts must be rejected (FR-12).
func (s *ArtifactServer) ArchiveArtifact(ctx context.Context, req *pb.ArchiveArtifactRequest) (*pb.ArchiveArtifactResponse, error) {
	if err := auth.RequireAny(ctx, auth.RoleBuilder, auth.RoleAdmin); err != nil {
		return nil, err
	}
	if req.ArtifactId == "" {
		return nil, status.Error(codes.InvalidArgument, "artifact_id is required")
	}

	var archived *repository.Artifact
	err := s.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		preserved, err := r.Archives().IsArtifactPreserved(ctx, req.ArtifactId)
		if err != nil {
			return err
		}
		if preserved {
			return fmt.Errorf("%w: artifact %s is preserved and cannot be archived until explicitly unpreserved", repository.ErrArtifactPreserved, req.ArtifactId)
		}
		out, err := r.Artifacts().MarkArtifactArchived(ctx, req.ArtifactId, time.Now().UTC())
		if err != nil {
			return err
		}
		archived = out
		return nil
	})
	if err != nil {
		return nil, mapRepoErr(err)
	}

	artifactPB, err := artifactToPBWithPreserved(ctx, s.repo, *archived)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	archiveLog.Info("artifact archived",
		slog.String("artifact_id", archived.ArtifactID),
		slog.String("actor", actorFromCtx(ctx)),
		slog.String("reason", req.Reason),
	)
	return &pb.ArchiveArtifactResponse{Artifact: artifactPB}, nil
}

// PreserveArtifact marks one artifact exempt from archival (FR-12).
func (s *ArtifactServer) PreserveArtifact(ctx context.Context, req *pb.PreserveArtifactRequest) (*pb.PreserveArtifactResponse, error) {
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return nil, err
	}
	if req.ArtifactId == "" {
		return nil, status.Error(codes.InvalidArgument, "artifact_id is required")
	}

	var preservations []repository.ArtifactPreservation
	err := s.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		var err error
		preservations, err = r.Archives().PreserveArtifacts(ctx, []string{req.ArtifactId}, actorFromCtx(ctx), req.Reason)
		return err
	})
	if err != nil {
		return nil, mapRepoErr(err)
	}
	archiveLog.Info("artifact preserved",
		slog.String("artifact_id", req.ArtifactId),
		slog.String("actor", actorFromCtx(ctx)),
		slog.String("reason", req.Reason),
	)
	return &pb.PreserveArtifactResponse{Preservation: preservationToPB(preservations[0])}, nil
}

// PreserveArtifacts marks several artifacts exempt from archival (FR-12).
func (s *ArtifactServer) PreserveArtifacts(ctx context.Context, req *pb.PreserveArtifactsRequest) (*pb.PreserveArtifactsResponse, error) {
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return nil, err
	}
	if len(req.ArtifactIds) == 0 {
		return nil, status.Error(codes.InvalidArgument, "artifact_ids must not be empty")
	}

	var preservations []repository.ArtifactPreservation
	err := s.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		var err error
		preservations, err = r.Archives().PreserveArtifacts(ctx, req.ArtifactIds, actorFromCtx(ctx), req.Reason)
		return err
	})
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.ArtifactPreservation, 0, len(preservations))
	for _, p := range preservations {
		out = append(out, preservationToPB(p))
	}
	archiveLog.Info("artifacts preserved",
		slog.Int("count", len(out)),
		slog.String("actor", actorFromCtx(ctx)),
		slog.String("reason", req.Reason),
	)
	return &pb.PreserveArtifactsResponse{Preservations: out}, nil
}

// UnpreserveArtifact lifts a preservation marker (danger zone, FR-12).
func (s *ArtifactServer) UnpreserveArtifact(ctx context.Context, req *pb.UnpreserveArtifactRequest) (*pb.UnpreserveArtifactResponse, error) {
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return nil, err
	}
	if req.ArtifactId == "" {
		return nil, status.Error(codes.InvalidArgument, "artifact_id is required")
	}

	err := s.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		return r.Archives().UnpreserveArtifact(ctx, req.ArtifactId, actorFromCtx(ctx), req.Reason)
	})
	if err != nil {
		return nil, mapRepoErr(err)
	}
	archiveLog.Warn("artifact unpreserved (danger zone)",
		slog.String("artifact_id", req.ArtifactId),
		slog.String("actor", actorFromCtx(ctx)),
		slog.String("reason", req.Reason),
	)
	return &pb.UnpreserveArtifactResponse{}, nil
}

// ListArtifactPreservations returns current preservation markers.
func (s *ArtifactServer) ListArtifactPreservations(ctx context.Context, req *pb.ListArtifactPreservationsRequest) (*pb.ListArtifactPreservationsResponse, error) {
	preservations, err := s.repo.Archives().ListArtifactPreservations(ctx, req.ArtifactIds)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.ArtifactPreservation, 0, len(preservations))
	for _, p := range preservations {
		out = append(out, preservationToPB(p))
	}
	return &pb.ListArtifactPreservationsResponse{Preservations: out}, nil
}

// ListPreservationEvents returns the preserve/unpreserve audit trail.
func (s *ArtifactServer) ListPreservationEvents(ctx context.Context, req *pb.ListPreservationEventsRequest) (*pb.ListPreservationEventsResponse, error) {
	if req.ArtifactId == "" {
		return nil, status.Error(codes.InvalidArgument, "artifact_id is required")
	}
	events, err := s.repo.Archives().ListPreservationEvents(ctx, req.ArtifactId)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.ArtifactPreservationEvent, 0, len(events))
	for _, e := range events {
		out = append(out, preservationEventToPB(e))
	}
	return &pb.ListPreservationEventsResponse{Events: out}, nil
}

// ListArchivePlans lists accumulated candidate plans (FR-4).
func (s *ArtifactServer) ListArchivePlans(ctx context.Context, req *pb.ListArchivePlansRequest) (*pb.ListArchivePlansResponse, error) {
	plans, nextToken, err := s.repo.Archives().ListArchivePlans(ctx, req.GetPage().GetPageSize(), req.GetPage().GetPageToken())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.ArchivePlan, 0, len(plans))
	for _, p := range plans {
		out = append(out, archivePlanToPB(p))
	}
	return &pb.ListArchivePlansResponse{
		Plans: out,
		Page:  &pb.PageResponse{NextPageToken: nextToken, TotalSize: int32(len(out))},
	}, nil
}

// GetArchivePlan returns one plan and its candidates (FR-4).
func (s *ArtifactServer) GetArchivePlan(ctx context.Context, req *pb.GetArchivePlanRequest) (*pb.GetArchivePlanResponse, error) {
	if req.ArchivePlanId == "" {
		return nil, status.Error(codes.InvalidArgument, "archive_plan_id is required")
	}
	plan, candidates, err := s.repo.Archives().GetArchivePlan(ctx, req.ArchivePlanId)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.ArchiveCandidate, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, archiveCandidateToPB(c))
	}
	return &pb.GetArchivePlanResponse{Plan: archivePlanToPB(*plan), Candidates: out}, nil
}

// GetArchivePlanSummary returns aggregate plan and candidate counts (FR-4).
func (s *ArtifactServer) GetArchivePlanSummary(ctx context.Context, req *pb.GetArchivePlanSummaryRequest) (*pb.GetArchivePlanSummaryResponse, error) {
	const pageSize int32 = 100
	var summary pb.ArchivePlanSummary
	token := ""
	for {
		plans, next, err := s.repo.Archives().ListArchivePlans(ctx, pageSize, token)
		if err != nil {
			return nil, mapRepoErr(err)
		}
		for _, p := range plans {
			summary.TotalPlans++
			switch p.Status {
			case repository.ArchivePlanStatusAccumulated:
				summary.AccumulatedPlans++
				summary.PendingCandidates += p.CandidateCount
			case repository.ArchivePlanStatusApproved, repository.ArchivePlanStatusExecuting, repository.ArchivePlanStatusFailed:
				summary.PendingCandidates += p.CandidateCount
			case repository.ArchivePlanStatusCompleted:
				summary.CompletedPlans++
			}
		}
		if next == "" {
			break
		}
		token = next
	}
	return &pb.GetArchivePlanSummaryResponse{Summary: &summary}, nil
}

// artifactToPBWithPreserved converts an artifact and adds FR-12's preserved flag.
func artifactToPBWithPreserved(ctx context.Context, r repository.Registry, a repository.Artifact) (*pb.Artifact, error) {
	out := artifactToPB(a)
	preserves, err := r.Archives().ListArtifactPreservations(ctx, []string{a.ArtifactID})
	if err != nil {
		return nil, err
	}
	out.Preserved = len(preserves) > 0
	return out, nil
}

func artifactsToPBWithPreserved(ctx context.Context, r repository.Registry, artifacts []repository.Artifact) ([]*pb.Artifact, error) {
	out := artifactsToPB(artifacts)
	if len(artifacts) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(artifacts))
	for _, a := range artifacts {
		ids = append(ids, a.ArtifactID)
	}
	preserves, err := r.Archives().ListArtifactPreservations(ctx, ids)
	if err != nil {
		return nil, err
	}
	preserved := make(map[string]bool, len(preserves))
	for _, p := range preserves {
		preserved[p.ArtifactID] = true
	}
	for i := range artifacts {
		out[i].Preserved = preserved[artifacts[i].ArtifactID]
	}
	return out, nil
}

func preservationToPB(p repository.ArtifactPreservation) *pb.ArtifactPreservation {
	return &pb.ArtifactPreservation{
		ArtifactId:  p.ArtifactID,
		PreservedAt: timeToUnix(p.PreservedAt),
		PreservedBy: p.PreservedBy,
		Reason:      p.Reason,
	}
}

func preservationEventToPB(e repository.ArtifactPreservationEvent) *pb.ArtifactPreservationEvent {
	return &pb.ArtifactPreservationEvent{
		PreservationEventId: e.PreservationEventID,
		ArtifactId:          e.ArtifactID,
		Action:              string(e.Action),
		Actor:               e.Actor,
		Reason:              e.Reason,
		OccurredAt:          timeToUnix(e.OccurredAt),
	}
}

func archivePlanToPB(p repository.ArchivePlan) *pb.ArchivePlan {
	return &pb.ArchivePlan{
		ArchivePlanId:  p.ArchivePlanID,
		CreatedAt:      timeToUnix(p.CreatedAt),
		TriggerKind:    string(p.TriggerKind),
		TriggeredBy:    p.TriggeredBy,
		Status:         string(p.Status),
		ProtectedCount: p.ProtectedCount,
		ExcludedCount:  p.ExcludedCount,
		PreservedCount: p.PreservedCount,
		CandidateCount: p.CandidateCount,
	}
}

func archiveCandidateToPB(c repository.ArchiveCandidate) *pb.ArchiveCandidate {
	return &pb.ArchiveCandidate{
		ArchiveCandidateId: c.ArchiveCandidateID,
		ArchivePlanId:      c.ArchivePlanID,
		ArtifactId:         c.ArtifactID,
		OwnerId:            c.OwnerID,
		OwnerFullName:      c.OwnerFullName,
		Kind:               artifactKindToPB(c.Kind),
		Version:            c.Version,
		StorageBackend:     string(c.StorageBackend),
		TargetReference:    c.TargetReference,
		Reason:             c.Reason,
		Preserved:          c.Preserved,
	}
}

package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

var errArchiveNotImplemented = errors.New("archive repository: not implemented")

func (r *artifactRepo) MarkArtifactArchived(ctx context.Context, artifactID string, archivedAt time.Time) (*repository.Artifact, error) {
	return nil, errArchiveNotImplemented
}

func (r *artifactRepo) RecordArtifactArchiveFailure(ctx context.Context, artifactID, reason string) error {
	return errArchiveNotImplemented
}

// archiveRepo implements repository.ArchiveRepository against migration
// 037's preservation, archive_plan/candidate, and archive_run/item tables.
type archiveRepo struct{ ex dbtx }

func (r *archiveRepo) PreserveArtifacts(ctx context.Context, artifactIDs []string, actor, reason string) ([]repository.ArtifactPreservation, error) {
	return nil, errArchiveNotImplemented
}

func (r *archiveRepo) UnpreserveArtifact(ctx context.Context, artifactID, actor, reason string) error {
	return errArchiveNotImplemented
}

func (r *archiveRepo) IsArtifactPreserved(ctx context.Context, artifactID string) (bool, error) {
	return false, errArchiveNotImplemented
}

func (r *archiveRepo) ListArtifactPreservations(ctx context.Context, artifactIDs []string) ([]repository.ArtifactPreservation, error) {
	return nil, errArchiveNotImplemented
}

func (r *archiveRepo) ListPreservationEvents(ctx context.Context, artifactID string) ([]repository.ArtifactPreservationEvent, error) {
	return nil, errArchiveNotImplemented
}

func (r *archiveRepo) CreateArchivePlan(ctx context.Context, plan repository.ArchivePlan, candidates []repository.ArchiveCandidate) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	return nil, nil, errArchiveNotImplemented
}

func (r *archiveRepo) GetArchivePlan(ctx context.Context, planID string) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	return nil, nil, errArchiveNotImplemented
}

func (r *archiveRepo) ListArchivePlans(ctx context.Context, pageSize int32, pageToken string) ([]repository.ArchivePlan, string, error) {
	return nil, "", errArchiveNotImplemented
}

func (r *archiveRepo) CreateArchiveRun(ctx context.Context, run repository.ArchiveRun, items []repository.ArchiveRunItem) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	return nil, nil, errArchiveNotImplemented
}

func (r *archiveRepo) RecordArchiveRunItemOutcome(ctx context.Context, itemID string, status repository.ArchiveRunItemStatus, failureReason string, completedAt time.Time) (*repository.ArchiveRunItem, error) {
	return nil, errArchiveNotImplemented
}

func (r *archiveRepo) CompleteArchiveRun(ctx context.Context, runID string, status repository.ArchiveRunStatus, completedAt time.Time) (*repository.ArchiveRun, error) {
	return nil, errArchiveNotImplemented
}

func (r *archiveRepo) GetArchiveRun(ctx context.Context, runID string) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	return nil, nil, errArchiveNotImplemented
}

func (r *archiveRepo) ListArchiveRuns(ctx context.Context, planID string) ([]repository.ArchiveRun, error) {
	return nil, errArchiveNotImplemented
}

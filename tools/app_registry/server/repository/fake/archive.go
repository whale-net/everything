package fake

import (
	"context"
	"errors"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

var errArchiveFakeNotImplemented = errors.New("fake: archive repository not implemented")

func (r *Registry) MarkArtifactArchived(ctx context.Context, artifactID string, archivedAt time.Time) (*repository.Artifact, error) {
	return nil, errArchiveFakeNotImplemented
}

func (r *Registry) RecordArtifactArchiveFailure(ctx context.Context, artifactID, reason string) error {
	return errArchiveFakeNotImplemented
}

// archiveFake implements repository.ArchiveRepository against the fake's
// in-memory state.
type archiveFake struct{ r *Registry }

func (f archiveFake) PreserveArtifacts(ctx context.Context, artifactIDs []string, actor, reason string) ([]repository.ArtifactPreservation, error) {
	return nil, errArchiveFakeNotImplemented
}

func (f archiveFake) UnpreserveArtifact(ctx context.Context, artifactID, actor, reason string) error {
	return errArchiveFakeNotImplemented
}

func (f archiveFake) IsArtifactPreserved(ctx context.Context, artifactID string) (bool, error) {
	return false, errArchiveFakeNotImplemented
}

func (f archiveFake) ListArtifactPreservations(ctx context.Context, artifactIDs []string) ([]repository.ArtifactPreservation, error) {
	return nil, errArchiveFakeNotImplemented
}

func (f archiveFake) ListPreservationEvents(ctx context.Context, artifactID string) ([]repository.ArtifactPreservationEvent, error) {
	return nil, errArchiveFakeNotImplemented
}

func (f archiveFake) CreateArchivePlan(ctx context.Context, plan repository.ArchivePlan, candidates []repository.ArchiveCandidate) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	return nil, nil, errArchiveFakeNotImplemented
}

func (f archiveFake) GetArchivePlan(ctx context.Context, planID string) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	return nil, nil, errArchiveFakeNotImplemented
}

func (f archiveFake) ListArchivePlans(ctx context.Context, pageSize int32, pageToken string) ([]repository.ArchivePlan, string, error) {
	return nil, "", errArchiveFakeNotImplemented
}

func (f archiveFake) CreateArchiveRun(ctx context.Context, run repository.ArchiveRun, items []repository.ArchiveRunItem) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	return nil, nil, errArchiveFakeNotImplemented
}

func (f archiveFake) RecordArchiveRunItemOutcome(ctx context.Context, itemID string, status repository.ArchiveRunItemStatus, failureReason string, completedAt time.Time) (*repository.ArchiveRunItem, error) {
	return nil, errArchiveFakeNotImplemented
}

func (f archiveFake) CompleteArchiveRun(ctx context.Context, runID string, status repository.ArchiveRunStatus, completedAt time.Time) (*repository.ArchiveRun, error) {
	return nil, errArchiveFakeNotImplemented
}

func (f archiveFake) GetArchiveRun(ctx context.Context, runID string) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	return nil, nil, errArchiveFakeNotImplemented
}

func (f archiveFake) ListArchiveRuns(ctx context.Context, planID string) ([]repository.ArchiveRun, error) {
	return nil, errArchiveFakeNotImplemented
}

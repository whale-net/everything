package archive

import (
	"context"
	"errors"

	"github.com/whale-net/everything/tools/app_registry/retention"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/worker/archivedelete"
)

// ErrNotImplemented marks scaffold activity placeholders.
var ErrNotImplemented = errors.New("archive activities: not implemented")

// Activities is the worker-side implementation of the archive workflow
// activity boundary. Registry and Adapters are injected by worker/main.go.
type Activities struct {
	Registry repository.Registry
	Adapters map[repository.StorageBackend]archivedelete.Adapter
}

var _ ArchiveActivities = (*Activities)(nil)

// LoadRetentionSnapshot loads the read-only repository state retention
// evaluation runs against.
func (a *Activities) LoadRetentionSnapshot(ctx context.Context, in EvaluationWorkflowInput) (*retention.Snapshot, error) {
	return nil, ErrNotImplemented
}

// RecordArchivePlan persists the accumulated candidate plan.
func (a *Activities) RecordArchivePlan(ctx context.Context, in EvaluationWorkflowInput, result *retention.Result) (*RecordArchivePlanResult, error) {
	return nil, ErrNotImplemented
}

// CreateArchiveRun persists a run and pending items for the approved
// selection.
func (a *Activities) CreateArchiveRun(ctx context.Context, in ExecutionWorkflowInput) (*CreateArchiveRunResult, error) {
	return nil, ErrNotImplemented
}

// RevalidateArchiveCandidate re-checks active promotion, chart pin, preserved
// flag, and CAS refcounts immediately before deletion.
func (a *Activities) RevalidateArchiveCandidate(ctx context.Context, candidate repository.ArchiveCandidate) (RevalidationResult, error) {
	return RevalidationResult{}, ErrNotImplemented
}

// DeleteArchiveCandidate deletes one candidate's backing object through its
// storage backend adapter.
func (a *Activities) DeleteArchiveCandidate(ctx context.Context, candidate repository.ArchiveCandidate) (archivedelete.DeleteResult, error) {
	return archivedelete.DeleteResult{}, ErrNotImplemented
}

// RecordArchiveRunItemOutcome records one item outcome and updates the
// artifact's archived state or failure reason.
func (a *Activities) RecordArchiveRunItemOutcome(ctx context.Context, in RecordItemOutcomeInput) error {
	return ErrNotImplemented
}

// CompleteArchiveRun stamps the terminal run status and counts.
func (a *Activities) CompleteArchiveRun(ctx context.Context, in CompleteArchiveRunInput) (*repository.ArchiveRun, error) {
	return nil, ErrNotImplemented
}

// Package archivedelete contains worker-only adapters that delete backing
// artifacts from GHCR, ChartMuseum, and S3/CAS for approved archive runs.
package archivedelete

import (
	"context"
	"errors"
	"fmt"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// OutcomeStatus describes the result of one backend deletion attempt.
type OutcomeStatus string

const (
	// OutcomeDeleted means the backing object was removed, or was already
	// absent (404/NoSuchKey is idempotent success, FR-11).
	OutcomeDeleted OutcomeStatus = "deleted"
	// OutcomeSkipped means the object was deliberately retained, e.g. an
	// S3/CAS blob still referenced by another artifact (FR-8).
	OutcomeSkipped OutcomeStatus = "skipped"
)

// DeleteResult is the per-candidate outcome returned by an Adapter.
type DeleteResult struct {
	Status     OutcomeStatus
	SkipReason string
}

// ErrorKind classifies a backend deletion failure for retry decisions.
type ErrorKind string

const (
	// ErrorKindTransient marks failures where retrying may succeed.
	ErrorKindTransient ErrorKind = "transient"
	// ErrorKindPermanent marks failures that retrying cannot fix.
	ErrorKindPermanent ErrorKind = "permanent"
)

// DeleteError is a classified adapter failure.
type DeleteError struct {
	Kind ErrorKind
	Op   string
	Err  error
}

func (e *DeleteError) Error() string {
	return fmt.Sprintf("archive delete %s (%s): %v", e.Op, e.Kind, e.Err)
}

func (e *DeleteError) Unwrap() error { return e.Err }

// IsPermanent reports whether err is a permanent deletion failure.
func IsPermanent(err error) bool {
	var de *DeleteError
	return errors.As(err, &de) && de.Kind == ErrorKindPermanent
}

// IsTransient reports whether err is a transient deletion failure.
func IsTransient(err error) bool {
	var de *DeleteError
	return errors.As(err, &de) && de.Kind == ErrorKindTransient
}

// Adapter deletes one artifact candidate from a storage backend.
type Adapter interface {
	// Backend identifies the repository.StorageBackend this adapter handles.
	Backend() repository.StorageBackend
	// Delete removes the candidate's backing object. Missing objects are
	// idempotent successes (FR-11); shared S3/CAS blobs return OutcomeSkipped.
	Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error)
}

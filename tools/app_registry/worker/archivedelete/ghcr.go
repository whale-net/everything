package archivedelete

import (
	"context"
	"errors"
	"fmt"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// ErrNotImplemented marks scaffold placeholders.
var ErrNotImplemented = errors.New("not implemented")

// GHCRConfig holds worker-held GHCR delete credentials. The token needs the
// delete:packages scope and must never be passed to server or UI handlers
// (NFR-1).
type GHCRConfig struct {
	Token string
	// APIBaseURL defaults to https://api.github.com when empty.
	APIBaseURL string
}

// GHCRAdapter deletes container image package versions from GHCR (FR-7).
type GHCRAdapter struct {
	cfg GHCRConfig
}

// NewGHCRAdapter validates cfg and returns a GHCR adapter.
func NewGHCRAdapter(cfg GHCRConfig) (*GHCRAdapter, error) {
	if cfg.Token == "" {
		return nil, errors.New("ghcr deletion token is required")
	}
	return &GHCRAdapter{cfg: cfg}, nil
}

// Backend implements Adapter.
func (a *GHCRAdapter) Backend() repository.StorageBackend {
	return repository.StorageBackendGHCR
}

// Delete implements Adapter.
func (a *GHCRAdapter) Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error) {
	return DeleteResult{}, fmt.Errorf("%w: ghcr delete %s", ErrNotImplemented, candidate.TargetReference)
}

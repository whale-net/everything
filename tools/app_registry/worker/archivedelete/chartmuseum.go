package archivedelete

import (
	"context"
	"errors"
	"fmt"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// ChartMuseumConfig holds worker-held ChartMuseum delete credentials (NFR-1).
type ChartMuseumConfig struct {
	BaseURL  string
	Username string
	Password string
}

// ChartMuseumAdapter deletes Helm chart versions from ChartMuseum (FR-7).
type ChartMuseumAdapter struct {
	cfg ChartMuseumConfig
}

// NewChartMuseumAdapter validates cfg and returns a ChartMuseum adapter.
func NewChartMuseumAdapter(cfg ChartMuseumConfig) (*ChartMuseumAdapter, error) {
	if cfg.BaseURL == "" {
		return nil, errors.New("chartmuseum base URL is required")
	}
	if cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("chartmuseum delete credentials are required")
	}
	return &ChartMuseumAdapter{cfg: cfg}, nil
}

// Backend implements Adapter.
func (a *ChartMuseumAdapter) Backend() repository.StorageBackend {
	return repository.StorageBackendChartMuseum
}

// Delete implements Adapter.
func (a *ChartMuseumAdapter) Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error) {
	return DeleteResult{}, fmt.Errorf("%w: chartmuseum delete %s", ErrNotImplemented, candidate.TargetReference)
}

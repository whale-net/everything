package fake

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func (r *Registry) InsertFirmwareFlashParts(ctx context.Context, artifactID string, parts []repository.FirmwareFlashPart) error {
	if _, ok := r.state.Firmware[artifactID]; !ok {
		return repository.ErrNotFound
	}
	if len(r.state.FirmwareFlashParts[artifactID]) > 0 {
		return fmt.Errorf("%w: firmware flash part", repository.ErrAlreadyExists)
	}
	now := time.Now()
	for _, p := range parts {
		p.ArtifactID = artifactID
		p.CreatedAt = now
		r.state.FirmwareFlashParts[artifactID] = append(r.state.FirmwareFlashParts[artifactID], p)
	}
	return nil
}

func (r *Registry) ListFirmwareFlashParts(ctx context.Context, artifactID string) ([]repository.FirmwareFlashPart, error) {
	out := append([]repository.FirmwareFlashPart(nil), r.state.FirmwareFlashParts[artifactID]...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Offset != out[j].Offset {
			return out[i].Offset < out[j].Offset
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (r *Registry) GetFirmwareFlashPart(ctx context.Context, artifactID, name string) (*repository.FirmwareFlashPart, error) {
	for _, p := range r.state.FirmwareFlashParts[artifactID] {
		if p.Name == name {
			return &p, nil
		}
	}
	return nil, repository.ErrNotFound
}

package fake

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func (r *Registry) InsertFirmwareProvenance(ctx context.Context, p repository.FirmwareProvenance) error {
	if _, ok := r.state.Artifacts[p.ArtifactID]; !ok {
		return fmt.Errorf("%w: artifact", repository.ErrFailedPrecondition)
	}
	for _, e := range r.state.Firmware {
		if e.ArtifactID == p.ArtifactID || (e.AppID == p.AppID && e.BuildNumber == p.BuildNumber) {
			return fmt.Errorf("%w: firmware provenance", repository.ErrAlreadyExists)
		}
	}
	p.CreatedAt = time.Now()
	r.state.Firmware[p.ArtifactID] = p
	return nil
}

func (r *Registry) GetFirmwareProvenanceByBuild(ctx context.Context, appID string, build int64) (*repository.FirmwareProvenance, error) {
	for _, e := range r.state.Firmware {
		if e.AppID == appID && e.BuildNumber == build {
			return &e, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (r *Registry) GetFirmwareProvenanceByArtifactID(ctx context.Context, artifactID string) (*repository.FirmwareProvenance, error) {
	if e, ok := r.state.Firmware[artifactID]; ok {
		return &e, nil
	}
	return nil, repository.ErrNotFound
}

func (r *Registry) GetFirmwareProvenanceBySHA256(ctx context.Context, sha256 string) (*repository.FirmwareProvenance, error) {
	for _, e := range r.state.Firmware {
		if e.ImageSHA256 == sha256 {
			return &e, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (r *Registry) ListFirmwareProvenanceAfterBuild(ctx context.Context, appID string, cursor int64, limit int) ([]repository.FirmwareProvenance, error) {
	var out []repository.FirmwareProvenance
	for _, e := range r.state.Firmware {
		if e.AppID == appID && e.BuildNumber > cursor {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BuildNumber < out[j].BuildNumber })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

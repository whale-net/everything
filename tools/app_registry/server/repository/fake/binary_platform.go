package fake

import (
	"context"
	"fmt"
	"sort"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func (r *Registry) RecordBinaryPlatforms(ctx context.Context, artifactID, storagePrefix string, platforms []repository.BinaryPlatform) error {
	a, ok := r.state.Artifacts[artifactID]
	if !ok {
		return repository.ErrNotFound
	}
	if a.Kind != repository.ArtifactKindBinary {
		return fmt.Errorf("%w: platforms are only valid for binary artifacts", repository.ErrInvalidArgument)
	}
	if _, set := r.state.StoragePrefixes[artifactID]; !set && storagePrefix != "" {
		r.state.StoragePrefixes[artifactID] = storagePrefix
	}
	for _, p := range platforms {
		dup := false
		for _, e := range r.state.BinaryPlatforms[artifactID] {
			if e.OS == p.OS && e.Arch == p.Arch {
				dup = true
				break
			}
		}
		if !dup {
			r.state.BinaryPlatforms[artifactID] = append(r.state.BinaryPlatforms[artifactID], p)
		}
	}
	return nil
}

func (r *Registry) ListBinaryPlatforms(ctx context.Context, artifactID string) ([]repository.BinaryPlatform, error) {
	out := append([]repository.BinaryPlatform(nil), r.state.BinaryPlatforms[artifactID]...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].OS != out[j].OS {
			return out[i].OS < out[j].OS
		}
		return out[i].Arch < out[j].Arch
	})
	return out, nil
}

func (r *Registry) ListBinaryArtifactsByApp(ctx context.Context, domain, name string) ([]repository.BinaryArtifact, error) {
	var out []repository.BinaryArtifact
	for id, a := range r.state.Artifacts {
		if a.Kind != repository.ArtifactKindBinary || a.State != repository.ArtifactStatePublished {
			continue
		}
		app, ok := r.state.Apps[a.AppID]
		if !ok || app.Domain != domain || app.Name != name {
			continue
		}
		plats, _ := r.ListBinaryPlatforms(ctx, id)
		out = append(out, repository.BinaryArtifact{Artifact: a, StoragePrefix: r.state.StoragePrefixes[id], Platforms: plats})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Artifact.PublishedAt.After(out[j].Artifact.PublishedAt)
	})
	return out, nil
}

package fake

import (
	"context"
	"sort"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func (r *Registry) GetBlob(ctx context.Context, digest string) (*repository.Blob, error) {
	b, ok := r.state.Blobs[digest]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return &b, nil
}

func (r *Registry) InsertBlob(ctx context.Context, b repository.Blob) error {
	if _, err := repository.ParseDigest(b.Digest); err != nil {
		return err
	}
	if _, ok := r.state.Blobs[b.Digest]; !ok {
		b.CreatedAt = time.Now()
		r.state.Blobs[b.Digest] = b
	}
	return nil
}

func (r *Registry) UpsertVersionBlobRef(ctx context.Context, ref repository.VersionBlobRef) error {
	if _, err := repository.ParseDigest(ref.BlobDigest); err != nil {
		return err
	}
	if _, ok := r.state.Artifacts[ref.ArtifactID]; !ok {
		return repository.ErrNotFound
	}
	if _, ok := r.state.Blobs[ref.BlobDigest]; !ok {
		return repository.ErrNotFound
	}
	if r.state.VersionBlobRefs[ref.ArtifactID] == nil {
		r.state.VersionBlobRefs[ref.ArtifactID] = map[string]string{}
	}
	r.state.VersionBlobRefs[ref.ArtifactID][ref.Role] = ref.BlobDigest
	return nil
}

func (r *Registry) ListVersionBlobRefs(ctx context.Context, artifactID string) ([]repository.VersionBlobRef, error) {
	var out []repository.VersionBlobRef
	for role, d := range r.state.VersionBlobRefs[artifactID] {
		out = append(out, repository.VersionBlobRef{ArtifactID: artifactID, Role: role, BlobDigest: d})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Role < out[j].Role })
	return out, nil
}

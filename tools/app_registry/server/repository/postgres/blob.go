package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func (r *artifactRepo) GetBlob(ctx context.Context, digest string) (*repository.Blob, error) {
	var b repository.Blob
	err := r.ex.QueryRow(ctx, `SELECT digest, size_bytes, media_kind, created_at FROM blob WHERE digest = $1`, digest).
		Scan(&b.Digest, &b.SizeBytes, &b.MediaKind, &b.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, repository.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *artifactRepo) InsertBlob(ctx context.Context, b repository.Blob) error {
	if _, err := repository.ParseDigest(b.Digest); err != nil {
		return err
	}
	_, err := r.ex.Exec(ctx, `
		INSERT INTO blob (digest, size_bytes, media_kind) VALUES ($1, $2, $3)
		ON CONFLICT (digest) DO NOTHING`, b.Digest, b.SizeBytes, b.MediaKind)
	return err
}

func (r *artifactRepo) UpsertVersionBlobRef(ctx context.Context, ref repository.VersionBlobRef) error {
	if _, err := repository.ParseDigest(ref.BlobDigest); err != nil {
		return err
	}
	_, err := r.ex.Exec(ctx, `
		INSERT INTO artifact_version_blob (artifact_id, role, blob_digest) VALUES ($1, $2, $3)
		ON CONFLICT (artifact_id, role) DO UPDATE SET blob_digest = EXCLUDED.blob_digest`,
		ref.ArtifactID, ref.Role, ref.BlobDigest)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return repository.ErrNotFound
	}
	return err
}

func (r *artifactRepo) ListVersionBlobRefs(ctx context.Context, artifactID string) ([]repository.VersionBlobRef, error) {
	rows, err := r.ex.Query(ctx, `SELECT artifact_id, role, blob_digest FROM artifact_version_blob WHERE artifact_id = $1 ORDER BY role`, artifactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []repository.VersionBlobRef
	for rows.Next() {
		var v repository.VersionBlobRef
		if err := rows.Scan(&v.ArtifactID, &v.Role, &v.BlobDigest); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

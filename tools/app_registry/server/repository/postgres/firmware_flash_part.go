package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

const flashPartCols = `artifact_id, name, part_offset, size, sha256, storage_key, created_at`

func scanFlashPart(row pgx.Row) (*repository.FirmwareFlashPart, error) {
	var p repository.FirmwareFlashPart
	err := row.Scan(&p.ArtifactID, &p.Name, &p.Offset, &p.Size, &p.SHA256, &p.StorageKey, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, repository.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// provenanceForArtifact returns the firmware_provenance_id of artifactID.
func (r *artifactRepo) provenanceForArtifact(ctx context.Context, artifactID string) (string, error) {
	var id string
	err := r.ex.QueryRow(ctx, `SELECT firmware_provenance_id FROM firmware_provenance WHERE artifact_id = $1`, artifactID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", repository.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func (r *artifactRepo) InsertFirmwareFlashParts(ctx context.Context, artifactID string, parts []repository.FirmwareFlashPart) error {
	provID, err := r.provenanceForArtifact(ctx, artifactID)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if _, err := r.ex.Exec(ctx, `
			INSERT INTO firmware_flash_part (firmware_provenance_id, name, part_offset, size, sha256, storage_key)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			provID, p.Name, p.Offset, p.Size, p.SHA256, p.StorageKey); err != nil {
			if de, ok := translatePgError(err, "firmware flash part"); ok {
				return de
			}
			return err
		}
	}
	return nil
}

func (r *artifactRepo) ListFirmwareFlashParts(ctx context.Context, artifactID string) ([]repository.FirmwareFlashPart, error) {
	rows, err := r.ex.Query(ctx, `SELECT fp.artifact_id, part.name, part.part_offset, part.size,
			part.sha256, part.storage_key, part.created_at
		FROM firmware_flash_part part
		JOIN firmware_provenance fp ON fp.firmware_provenance_id = part.firmware_provenance_id
		WHERE fp.artifact_id = $1 ORDER BY part.part_offset ASC`, artifactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []repository.FirmwareFlashPart
	for rows.Next() {
		p, err := scanFlashPart(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *artifactRepo) GetFirmwareFlashPart(ctx context.Context, artifactID, name string) (*repository.FirmwareFlashPart, error) {
	return scanFlashPart(r.ex.QueryRow(ctx, `SELECT fp.artifact_id, part.name, part.part_offset,
			part.size, part.sha256, part.storage_key, part.created_at
		FROM firmware_flash_part part
		JOIN firmware_provenance fp ON fp.firmware_provenance_id = part.firmware_provenance_id
		WHERE fp.artifact_id = $1 AND part.name = $2`, artifactID, name))
}

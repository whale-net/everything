package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

const firmwareCols = `artifact_id, app_id, build_number, git_commit, signature_digest, key_slot_id,
	channel, hardware_target, image_size, trust_anchor_marker, image_sha256,
	storage_bucket, storage_key, chip, flash_size, created_at`

func scanFirmware(row pgx.Row) (*repository.FirmwareProvenance, error) {
	var p repository.FirmwareProvenance
	err := row.Scan(&p.ArtifactID, &p.AppID, &p.BuildNumber, &p.GitCommit, &p.SignatureDigest,
		&p.KeySlotID, &p.Channel, &p.HardwareTarget, &p.ImageSize, &p.TrustAnchorMarker,
		&p.ImageSHA256, &p.StorageBucket, &p.StorageKey, &p.Chip, &p.FlashSize, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, repository.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *artifactRepo) InsertFirmwareProvenance(ctx context.Context, p repository.FirmwareProvenance) error {
	_, err := r.ex.Exec(ctx, `
		INSERT INTO firmware_provenance (artifact_id, app_id, build_number, git_commit,
			signature_digest, key_slot_id, channel, hardware_target, image_size,
			trust_anchor_marker, image_sha256, storage_bucket, storage_key, chip, flash_size)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		p.ArtifactID, p.AppID, p.BuildNumber, p.GitCommit, p.SignatureDigest, p.KeySlotID,
		p.Channel, p.HardwareTarget, p.ImageSize, p.TrustAnchorMarker, p.ImageSHA256,
		p.StorageBucket, p.StorageKey, p.Chip, p.FlashSize)
	if err != nil {
		if de, ok := translatePgError(err, "firmware provenance"); ok {
			return de
		}
		return err
	}
	return nil
}

func (r *artifactRepo) GetFirmwareProvenanceByBuild(ctx context.Context, appID string, build int64) (*repository.FirmwareProvenance, error) {
	return scanFirmware(r.ex.QueryRow(ctx, `SELECT `+firmwareCols+` FROM firmware_provenance WHERE app_id = $1 AND build_number = $2`, appID, build))
}

func (r *artifactRepo) GetFirmwareProvenanceByArtifactID(ctx context.Context, artifactID string) (*repository.FirmwareProvenance, error) {
	return scanFirmware(r.ex.QueryRow(ctx, `SELECT `+firmwareCols+` FROM firmware_provenance WHERE artifact_id = $1`, artifactID))
}

func (r *artifactRepo) GetFirmwareProvenanceBySHA256(ctx context.Context, sha256 string) (*repository.FirmwareProvenance, error) {
	return scanFirmware(r.ex.QueryRow(ctx, `SELECT `+firmwareCols+` FROM firmware_provenance WHERE image_sha256 = $1 ORDER BY build_number LIMIT 1`, sha256))
}

func (r *artifactRepo) ListFirmwareProvenanceAfterBuild(ctx context.Context, appID string, cursor int64, limit int) ([]repository.FirmwareProvenance, error) {
	rows, err := r.ex.Query(ctx, `SELECT `+firmwareCols+` FROM firmware_provenance
		WHERE app_id = $1 AND build_number > $2 ORDER BY build_number ASC LIMIT $3`, appID, cursor, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []repository.FirmwareProvenance
	for rows.Next() {
		p, err := scanFirmware(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

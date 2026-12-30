package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"google.golang.org/protobuf/encoding/protojson"
)

// staleVersionSteps is how far above the rejected version each successive
// re-issue jumps, at least. The board does not say what it holds, so the jumps
// escalate. Their number caps the rejections answered per staleVersionWindow.
var staleVersionSteps = []time.Duration{
	time.Minute,
	time.Hour,
	24 * time.Hour,
	30 * 24 * time.Hour,
	10 * 365 * 24 * time.Hour,
}

const staleVersionWindow = 10 * time.Minute

// reissueStaleConfig sends what LeafLab wants of the board under a new version
// after the board answered stale_version to the newest one.
func (h *MessageHandler) reissueStaleConfig(ctx context.Context, deviceID string, boardID, rejected int64) error {
	count, newest, err := h.repo.StaleRejections(ctx, boardID, rejected, staleVersionWindow)
	if err != nil {
		return err
	}
	// A newer config is already on its way and will get its own answer.
	if !newest {
		return nil
	}
	// count is 0 when the rejected version had been accepted before.
	step := staleVersionSteps[min(max(count-1, 0), len(staleVersionSteps)-1)].Milliseconds()
	if count > len(staleVersionSteps) || rejected > math.MaxInt64-step {
		h.logger.Error("giving up on stale_version: board keeps rejecting new config versions",
			"device_id", deviceID, "version", rejected, "rejections", count)
		return nil
	}

	input, err := h.composeInput(ctx, deviceID, boardID)
	if err != nil {
		return err
	}
	cfg := &configpb.DeviceConfig{DeviceId: deviceID, Sensors: configcompose.Compose(input)}
	configJSON, err := protojson.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal reissued config for %s: %w", deviceID, err)
	}
	version, err := h.repo.InsertReissuedConfig(ctx, boardID, rejected, rejected+step, configJSON)
	if err != nil {
		return err
	}
	if version == 0 {
		return nil
	}
	cfg.Version = uint64(version)
	if err := h.publishConfig(ctx, deviceID, cfg); err != nil {
		return err
	}
	h.logger.Warn("re-issued config after stale_version",
		"device_id", deviceID, "rejected_version", rejected, "version", version)
	return nil
}

// StaleRejections counts the board's stale_version answers within window since
// its newest accepted config, and reports whether no standing config is newer
// than rejected. One rejected for its content does not supersede it.
func (r *Repository) StaleRejections(ctx context.Context, boardID, rejected int64, window time.Duration) (int, bool, error) {
	var count int
	var newest bool
	err := r.db.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM device_config
			 WHERE board_id = $1 AND NOT accepted AND rejection_reason = $2
			   AND acked_at > NOW() - make_interval(secs => $3)
			   AND version > COALESCE((SELECT MAX(version) FROM device_config
			                           WHERE board_id = $1 AND accepted), 0)),
			NOT EXISTS (SELECT 1 FROM device_config
			            WHERE board_id = $1 AND version > $4 AND `+standingConfig+`)
	`, boardID, desiredstate.StaleVersion, window.Seconds(), rejected).Scan(&count, &newest)
	if err != nil {
		return 0, false, fmt.Errorf("count stale rejections for board %d: %w", boardID, err)
	}
	return count, newest, nil
}

// InsertReissuedConfig records the replacement for a stale version, carrying the
// open changes. It returns 0 if a newer standing config was recorded meanwhile.
func (r *Repository) InsertReissuedConfig(ctx context.Context, boardID, rejected, floor int64, configJSON []byte) (int64, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin reissue tx for board %d: %w", boardID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds

	if err := desiredstate.LockBoardVersions(ctx, tx, boardID); err != nil {
		return 0, err
	}
	var superseding int64
	err = tx.QueryRow(ctx,
		`SELECT version FROM device_config WHERE board_id = $1 AND version > $3 AND `+standingConfig+` LIMIT 1`,
		boardID, desiredstate.StaleVersion, rejected).Scan(&superseding)
	if err == nil {
		return 0, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("check newest config for board %d: %w", boardID, err)
	}

	version, err := desiredstate.InsertConfig(ctx, tx, boardID, configJSON, floor)
	if err != nil {
		return 0, err
	}
	if err := desiredstate.MarkOpenSent(ctx, tx, boardID, version); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit reissue tx for board %d: %w", boardID, err)
	}
	return version, nil
}

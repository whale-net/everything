package desiredstate

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// InsertConfig records configJSON as the board's next DeviceConfig and returns
// its version. Every version LeafLab sends is allocated here.
//
// A board rejects any version at or below the one in its flash, which LeafLab
// cannot read (a reset database, or a board moved between environments), so a
// version is the database clock in Unix milliseconds: above any counted-up or
// earlier-allocated one. floor raises it further, and it always exceeds every
// version already recorded. Run it in a transaction.
func InsertConfig(ctx context.Context, q Querier, boardID int64, configJSON []byte, floor int64) (int64, error) {
	if err := LockBoardVersions(ctx, q, boardID); err != nil {
		return 0, err
	}
	for {
		var version int64
		err := q.QueryRow(ctx, `
			WITH next AS (
				SELECT GREATEST(
					COALESCE(MAX(version), 0) + 1,
					(EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint,
					$3::bigint
				) AS v
				FROM device_config
				WHERE board_id = $1
			)
			INSERT INTO device_config (board_id, version, config_json)
			SELECT $1, next.v, $2 FROM next
			ON CONFLICT (board_id, version) DO NOTHING
			RETURNING version
		`, boardID, configJSON, floor).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			// A writer outside this function claimed the version.
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("insert device_config for board %d: %w", boardID, err)
		}
		return version, nil
	}
}

// LockBoardVersions serializes version allocation for the board until the
// transaction ends.
func LockBoardVersions(ctx context.Context, q Querier, boardID int64) error {
	if _, err := q.Exec(ctx, `SELECT 1 FROM board WHERE board_id = $1 FOR NO KEY UPDATE`, boardID); err != nil {
		return fmt.Errorf("lock config versions of board %d: %w", boardID, err)
	}
	return nil
}

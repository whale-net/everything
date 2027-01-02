package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// StopSwitch reads the single stop switch.
func (s *Store) StopSwitch(ctx context.Context) (StopSwitchState, error) {
	var st StopSwitchState
	var iss, sub *string
	err := s.pool.QueryRow(ctx, `
		SELECT stopped, changed_by_iss, changed_by_sub, changed_at
		FROM stop_switch WHERE id = 1`).
		Scan(&st.Stopped, &iss, &sub, &st.ChangedAt)
	if err != nil {
		return StopSwitchState{}, notFound(err)
	}
	if iss != nil && sub != nil {
		st.ChangedBy = &Identity{Iss: *iss, Sub: *sub}
	}
	return st, nil
}

// SetStopSwitch turns calling on or off and records who changed it. It takes
// the admission lock, so no start is admitted between its check and the stop.
func (s *Store) SetStopSwitch(ctx context.Context, stopped bool, by Identity) error {
	if by.Iss == "" || by.Sub == "" {
		return ErrIncompleteRecord
	}
	return s.withAdmissionLock(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE stop_switch SET stopped = $1, changed_by_iss = $2,
				changed_by_sub = $3, changed_at = NOW()
			WHERE id = 1`, stopped, by.Iss, by.Sub)
		if err != nil {
			return fmt.Errorf("calling/store: set stop switch: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrNotFound
		}
		return nil
	})
}

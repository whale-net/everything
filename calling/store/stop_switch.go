package store

import "context"

// StopSwitch reads the single stop switch.
func (s *Store) StopSwitch(ctx context.Context) (StopSwitchState, error) {
	return StopSwitchState{}, ErrNotImplemented
}

// SetStopSwitch turns calling on or off and records who changed it.
func (s *Store) SetStopSwitch(ctx context.Context, stopped bool, by Identity) error {
	return ErrNotImplemented
}

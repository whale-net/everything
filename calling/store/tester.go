package store

import (
	"context"
	"time"
)

// AddTesterEntry records a new current entry for a tester. It fails if the
// tester already has one.
func (s *Store) AddTesterEntry(ctx context.Context, e TesterEntry) (TesterEntry, error) {
	return TesterEntry{}, ErrNotImplemented
}

// EndTesterEntry ends the tester's current entry. The row is kept.
func (s *Store) EndTesterEntry(ctx context.Context, tester Identity, endedAt time.Time) error {
	return ErrNotImplemented
}

// CurrentTesterEntry returns the tester's entry with no end time, or
// ErrNotFound.
func (s *Store) CurrentTesterEntry(ctx context.Context, tester Identity) (TesterEntry, error) {
	return TesterEntry{}, ErrNotImplemented
}

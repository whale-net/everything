// Package store is calling's only access to its Postgres tables: the tester
// list, test calls, live state, charges and the stop switch. Every query on
// those tables lives here.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the pgx-backed repository over migration 002's tables.
type Store struct {
	pool *pgxpool.Pool
}

// New returns a Store backed by pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// ErrNotImplemented marks a method whose query lands in the Implementation
// phase.
var ErrNotImplemented = errors.New("calling/store: not implemented")

// ErrNotFound is returned when no row matches.
var ErrNotFound = errors.New("calling/store: not found")

// Refusals from the admission step. Each one means nobody was rung.
var (
	ErrCallingStopped    = errors.New("calling/store: calling is stopped")
	ErrNoTesterEntry     = errors.New("calling/store: tester has no current entry")
	ErrTesterHasOpenCall = errors.New("calling/store: tester already has a live call")
	ErrDailyCallLimit    = errors.New("calling/store: daily call limit reached")
	ErrDailyMinuteLimit  = errors.New("calling/store: daily reserved-minute limit reached")
	ErrLimitNotSet       = errors.New("calling/store: daily limit not set")
	ErrStartKeyUsed      = errors.New("calling/store: start key already used")
)

// Invalid input. Each one means the record could not be made complete, so
// nobody was rung.
var (
	ErrIncompleteRecord = errors.New("calling/store: record is incomplete")
	ErrInvalidTiming    = errors.New("calling/store: ring time or maximum length out of range")
	ErrCallEnded        = errors.New("calling/store: call has already ended")
)

// Refusals and input errors from setting the whagent-net session id.
var (
	ErrSessionIDEmpty      = errors.New("calling/store: session id is empty")
	ErrSessionIDAlreadySet = errors.New("calling/store: session id already set")
	ErrSessionIDAfterDial  = errors.New("calling/store: session id set after dial claim")
)

// admissionLockKey serialises admission and the stop switch, so starts made
// at the same moment cannot together pass a limit, and a stop cannot land
// between an admission's check and its insert.
const admissionLockKey int64 = 0x63616c6c696e67

// withAdmissionLock runs fn in one transaction holding the admission lock.
func (s *Store) withAdmissionLock(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("calling/store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, admissionLockKey); err != nil {
		return fmt.Errorf("calling/store: admission lock: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("calling/store: commit: %w", err)
	}
	return nil
}

// notFound maps pgx's no-rows error to ErrNotFound and passes others through.
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

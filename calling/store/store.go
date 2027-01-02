// Package store is calling's only access to its Postgres tables: the tester
// list, test calls, live state, charges and the stop switch. Every query on
// those tables lives here.
package store

import (
	"errors"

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

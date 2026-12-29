// Package desiredstate reads and writes owner-wanted sensor state and sensor
// retirement, shared by leaflab-api and leaflab-processor.
package desiredstate

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/whale-net/everything/leaflab/configcompose"
)

var errNotImplemented = errors.New("desiredstate: not implemented")

// Querier is satisfied by both *pgxpool.Pool and pgx.Tx, so a caller can make
// these writes atomic with its own.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// RecordChanges opens a row per change, closing the one it supersedes for the
// same sensor and field.
func RecordChanges(ctx context.Context, q Querier, boardID int64, changes []configcompose.DesiredChange) error {
	return errNotImplemented
}

// OpenChanges returns the board's unrejected owner changes.
func OpenChanges(ctx context.Context, q Querier, boardID int64) ([]configcompose.DesiredChange, error) {
	return nil, errNotImplemented
}

// HoldStates returns the input to configcompose.Holds for every sensor on the
// board, keyed by sensor_id.
func HoldStates(ctx context.Context, q Querier, boardID int64) (map[int64]configcompose.HoldState, error) {
	return nil, errNotImplemented
}

// MarkSent records that config version carries the given changes.
func MarkSent(ctx context.Context, q Querier, version int64, changeIDs []int64) error {
	return errNotImplemented
}

// MarkAccepted records the board's acceptance of the changes version carried.
func MarkAccepted(ctx context.Context, q Querier, boardID, version int64) error {
	return errNotImplemented
}

// MarkRejected closes the unaccepted changes version carried. A stale_version
// reason rejects nothing.
func MarkRejected(ctx context.Context, q Querier, boardID, version int64, reason string) error {
	return errNotImplemented
}

// Retire opens a retirement for each sensor not already retired.
func Retire(ctx context.Context, q Querier, sensorIDs []int64) error {
	return errNotImplemented
}

// Unretire closes the sensor's open retirement, if any.
func Unretire(ctx context.Context, q Querier, sensorID int64) error {
	return errNotImplemented
}

// RetiredSensorIDs returns the board's retired sensors.
func RetiredSensorIDs(ctx context.Context, q Querier, boardID int64) (map[int64]bool, error) {
	return nil, errNotImplemented
}

package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

// BoundAuthCode is a pending authorization code whose token will work only
// for Resource.
type BoundAuthCode struct {
	AuthCode

	// Resource is the canonical URL, filters included, that was granted.
	Resource string
}

// BoundAuthCodeStore is the save/consume lifecycle of bound authorization
// codes. They are kept apart from AuthCodeStore's: a server that knows only
// AuthCodeStore would redeem one for a token that works everywhere.
type BoundAuthCodeStore interface {
	// Save persists a pending code. code.Code is the hash of the raw code. An
	// empty Resource is refused.
	Save(ctx context.Context, code BoundAuthCode) error

	// Consume atomically redeems a code exactly once. An unknown, expired or
	// already-consumed code returns ErrAuthCodeNotFound.
	Consume(ctx context.Context, rawCode string) (BoundAuthCode, error)
}

const defaultBoundAuthCodeTableName = "mcp_bound_auth_code"

// BoundAuthCodeStoreConfig configures NewPostgresBoundAuthCodeStore.
type BoundAuthCodeStoreConfig struct {
	// Pool is the PostgreSQL connection pool. Required.
	Pool *pgxpool.Pool

	// TableName is the unqualified name of the bound-code table (see
	// README.md's schema contract). Defaults to "mcp_bound_auth_code".
	TableName string
}

// NewPostgresBoundAuthCodeStore constructs a BoundAuthCodeStore that is safe
// across replicas. It fails, naming the table, if the table is missing or
// lacks a column.
func NewPostgresBoundAuthCodeStore(ctx context.Context, cfg BoundAuthCodeStoreConfig) (BoundAuthCodeStore, error) {
	return nil, errors.New("auth: bound auth code store is not implemented")
}

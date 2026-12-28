package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/auth/internal/credential"
)

// This file stores credentials that work for exactly one URL. It is opt-in
// and separate from CredentialStore down to the table: a server that knows
// only CredentialStore must never find a bound token, because it would accept
// the token everywhere.

// BoundCredential is a credential that works for exactly one URL: a
// Credential plus the Resource it is bound to and an optional ExpiresAt.
type BoundCredential = credential.BoundCredential

// BoundCredentialStore is the lifecycle of URL-bound credentials. The token
// and hash-at-rest contract is CredentialStore's.
type BoundCredentialStore interface {
	// MintBound issues a credential for identity that works only for
	// resource, and returns the raw token exactly once. resource must already
	// be canonical: it is stored and later compared as given. The persona
	// comes from ctx (WithPersona). An empty resource or persona is refused.
	// The credential does not expire.
	MintBound(ctx context.Context, identity, resource string) (rawToken string, cred BoundCredential, err error)

	// Verify resolves rawToken to its identity and stamps LastUsedAt, only if
	// the credential is bound to exactly resource, is not revoked and has not
	// expired. Every other token is refused with ErrInvalidCredential, which
	// never says why, and is left untouched.
	Verify(ctx context.Context, rawToken, resource string) (identity string, cred BoundCredential, err error)

	// Revoke closes the credential if it is live and owned by identity.
	// Anything else is a no-op, not an error.
	Revoke(ctx context.Context, id uuid.UUID, identity string) error

	// List returns every bound credential identity has ever had, live,
	// expired and revoked, most recent first.
	List(ctx context.Context, identity string) ([]BoundCredential, error)
}

const defaultBoundTableName = "mcp_bound_credential"

// BoundStoreConfig configures NewBoundCredentialStore.
type BoundStoreConfig struct {
	// Pool is the PostgreSQL connection pool. Required.
	Pool *pgxpool.Pool

	// TableName is the unqualified name of the bound-credential table (see
	// README.md's schema contract). Defaults to "mcp_bound_credential".
	TableName string
}

// NewBoundCredentialStore constructs a Postgres-backed BoundCredentialStore.
// It fails, naming the table, if the table is missing or lacks a column.
func NewBoundCredentialStore(ctx context.Context, cfg BoundStoreConfig) (BoundCredentialStore, error) {
	return nil, errors.New("auth: bound credential store is not implemented")
}

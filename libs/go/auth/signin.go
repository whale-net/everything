package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/auth/internal/credential"
)

// SignIn is one live sign-in: a user's grant to one client for one URL. It
// lasts across renewals and never carries a token.
type SignIn = credential.SignIn

// SignInTokens is the access and renewal token pair issued by a sign-in or a
// renewal. Both are raw and returned exactly once: never log it.
type SignInTokens = credential.SignInTokens

const (
	// AccessTokenLifetime is how long a sign-in's access token works.
	AccessTokenLifetime = credential.AccessTokenLifetime

	// SignInLapse is how long a sign-in lives after its last renewal.
	SignInLapse = credential.SignInLapse

	// ParallelRenewalWindow is how long a replaced renewal token still gets a
	// new pair, so processes sharing it can renew at the same moment.
	ParallelRenewalWindow = credential.ParallelRenewalWindow

	// signInTimeout bounds each SignInStore call that takes locks.
	signInTimeout = 5 * time.Second
)

var (
	// ErrInvalidRenewal refuses a renewal token: unknown, another client's,
	// or of a sign-in that has ended or lapsed. It never says which. A client
	// may discard its sign-in on it, so a database failure is never this.
	ErrInvalidRenewal = credential.ErrInvalidRenewal

	// ErrRenewalTarget refuses a renewal that names a URL other than the
	// sign-in's. The renewal token stays as it was.
	ErrRenewalTarget = credential.ErrRenewalTarget
)

// SignInStore is the lifecycle of sign-ins whose access tokens expire and are
// renewed. Access tokens are bound credentials: BoundCredentialStore.Verify
// checks them. A renewal token is only ever accepted by Renew.
type SignInStore interface {
	// Start opens a sign-in for identity at resource and issues its first
	// pair. resource must already be canonical, and only clientID can renew.
	// The persona comes from ctx (WithPersona). An empty resource, clientID
	// or persona is refused.
	Start(ctx context.Context, identity, resource, clientID string) (SignInTokens, error)

	// Renew exchanges renewalToken for a new pair with the same identity,
	// persona and resource, and restarts SignInLapse. resource must be
	// canonical, or empty if the client named none.
	//
	// A replaced token still works for ParallelRenewalWindow. Later, it ends
	// the sign-in if any token issued since it was replaced has been used;
	// otherwise those tokens are superseded and a new pair is issued.
	//
	// Refusals are ErrInvalidRenewal and ErrRenewalTarget. Any other error
	// leaves renewalToken as it was.
	Renew(ctx context.Context, renewalToken, clientID, resource string) (SignInTokens, error)

	// Revoke ends the sign-in if it is live and owned by identity: every
	// token it has issued is refused at once. Anything else is a no-op, not
	// an error.
	Revoke(ctx context.Context, id uuid.UUID, identity string) error

	// List returns identity's live sign-ins, most recent first. Ended and
	// lapsed ones are left out.
	List(ctx context.Context, identity string) ([]SignIn, error)
}

const (
	defaultSignInTableName       = "mcp_sign_in"
	defaultRenewalTokenTableName = "mcp_renewal_token"
)

// SignInStoreConfig configures NewPostgresSignInStore. Table names are
// unqualified (see README.md's schema contract).
type SignInStoreConfig struct {
	// Pool is the PostgreSQL connection pool. Required.
	Pool *pgxpool.Pool

	// TableName is the sign-in table. Defaults to "mcp_sign_in".
	TableName string

	// RenewalTokenTableName defaults to "mcp_renewal_token".
	RenewalTokenTableName string

	// CredentialTableName is where access tokens are stored. It must be the
	// BoundStoreConfig.TableName of the servers that verify them. Defaults to
	// "mcp_bound_credential".
	CredentialTableName string
}

// NewPostgresSignInStore constructs a SignInStore that is safe across
// replicas. It fails, naming the table, if a table is missing or lacks a
// column.
func NewPostgresSignInStore(ctx context.Context, cfg SignInStoreConfig) (SignInStore, error) {
	if cfg.Pool == nil {
		return nil, errors.New("auth: SignInStoreConfig.Pool is required")
	}
	if cfg.TableName == "" {
		cfg.TableName = defaultSignInTableName
	}
	if cfg.RenewalTokenTableName == "" {
		cfg.RenewalTokenTableName = defaultRenewalTokenTableName
	}
	if cfg.CredentialTableName == "" {
		cfg.CredentialTableName = defaultBoundTableName
	}

	for _, t := range []struct{ field, table, columns string }{
		{"TableName", cfg.TableName, signInColumns + ", ended_at, end_reason"},
		{"RenewalTokenTableName", cfg.RenewalTokenTableName, renewalTokenColumns},
		{"CredentialTableName", cfg.CredentialTableName, boundColumns + ", sign_in_id"},
	} {
		if err := validateIdentifier(t.table, t.field); err != nil {
			return nil, err
		}
		if _, err := cfg.Pool.Exec(ctx, "SELECT "+t.columns+" FROM "+t.table+" LIMIT 0"); err != nil {
			return nil, fmt.Errorf(
				"auth: sign-in table preflight failed for table %q — apply your domain's mcp_sign_in migration (see libs/go/auth/README.md schema contract) before calling NewPostgresSignInStore: %w",
				t.table, err,
			)
		}
	}

	return &pgxSignInStore{
		pool:        cfg.Pool,
		signIns:     cfg.TableName,
		renewals:    cfg.RenewalTokenTableName,
		credentials: cfg.CredentialTableName,
	}, nil
}

const (
	signInColumns       = "id, identity, persona, resource, client_id, created_at, last_renewed_at"
	renewalTokenColumns = "token_hash, sign_in_id, seq, credential_id, used_at, replaced_at, replaced_by"
)

type pgxSignInStore struct {
	pool *pgxpool.Pool

	// Table names.
	signIns, renewals, credentials string
}

var _ SignInStore = (*pgxSignInStore)(nil)

var errSignInNotImplemented = errors.New("auth: SignInStore is not implemented")

func (s *pgxSignInStore) Start(ctx context.Context, identity, resource, clientID string) (SignInTokens, error) {
	return SignInTokens{}, errSignInNotImplemented
}

func (s *pgxSignInStore) Renew(ctx context.Context, renewalToken, clientID, resource string) (SignInTokens, error) {
	return SignInTokens{}, errSignInNotImplemented
}

func (s *pgxSignInStore) Revoke(ctx context.Context, id uuid.UUID, identity string) error {
	return errSignInNotImplemented
}

func (s *pgxSignInStore) List(ctx context.Context, identity string) ([]SignIn, error) {
	return nil, errSignInNotImplemented
}

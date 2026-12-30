package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

	// MintHandMade issues a credential for identity that works only for
	// resource and stops working at expiresAt. name is the operator's label,
	// or "" for an unnamed credential; origin is OriginNamed or
	// OriginSelfServe. resource must be canonical, the persona comes from ctx,
	// and a zero expiresAt is refused. An expired credential of the same
	// identity and name is revoked in the same transaction, so its name is
	// reusable; a live one returns ErrCredentialNameTaken.
	MintHandMade(ctx context.Context, identity, resource, name, origin string, expiresAt time.Time) (rawToken string, cred BoundCredential, err error)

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

	// RequireExpiry makes Verify refuse a credential with no recorded expiry,
	// as it refuses an expired one. Off by default.
	RequireExpiry bool
}

// NewBoundCredentialStore constructs a Postgres-backed BoundCredentialStore.
// It fails, naming the table, if the table is missing or lacks a column.
func NewBoundCredentialStore(ctx context.Context, cfg BoundStoreConfig) (BoundCredentialStore, error) {
	if cfg.Pool == nil {
		return nil, errors.New("auth: BoundStoreConfig.Pool is required")
	}
	if cfg.TableName == "" {
		cfg.TableName = defaultBoundTableName
	}
	if err := validateIdentifier(cfg.TableName, "TableName"); err != nil {
		return nil, err
	}

	s := &pgxBoundCredentialStore{pool: cfg.Pool, table: cfg.TableName}
	expiryFilter := "(expires_at IS NULL OR expires_at > NOW())"
	if cfg.RequireExpiry {
		expiryFilter = "expires_at > NOW()"
	}
	s.verifyQuery = fmt.Sprintf(`
		UPDATE %s SET last_used_at = NOW()
		WHERE token_hash = $1 AND resource = $2 AND revoked_at IS NULL
		  AND %s
		RETURNING %s
	`, s.table, expiryFilter, boundColumns)

	// Naming every column also refuses a TableName pointed at a table of
	// unbound credentials.
	if _, err := s.pool.Exec(ctx, "SELECT "+boundColumns+" FROM "+s.table+" LIMIT 0"); err != nil {
		return nil, fmt.Errorf(
			"auth: bound credential table preflight failed for table %q — apply your domain's mcp_bound_credential migration (see libs/go/auth/README.md schema contract) before calling NewBoundCredentialStore: %w",
			s.table, err,
		)
	}
	return s, nil
}

// boundColumns is the RETURNING/SELECT column list, in scanBound's order.
const boundColumns = "id, identity, token_hash, persona, resource, origin, name, created_at, last_used_at, expires_at, revoked_at"

type pgxBoundCredentialStore struct {
	pool        *pgxpool.Pool
	table       string
	verifyQuery string
}

var _ BoundCredentialStore = (*pgxBoundCredentialStore)(nil)

func scanBound(row pgx.Row) (BoundCredential, error) {
	var c BoundCredential
	var name *string
	err := row.Scan(
		&c.ID, &c.Identity, &c.TokenHash, &c.Persona, &c.Resource, &c.Origin,
		&name, &c.CreatedAt, &c.LastUsedAt, &c.ExpiresAt, &c.RevokedAt,
	)
	if name != nil {
		c.Name = *name
	}
	return c, err
}

func (s *pgxBoundCredentialStore) MintBound(ctx context.Context, identity, resource string) (string, BoundCredential, error) {
	persona := personaFromContext(ctx)
	if err := credential.CheckBoundMint(resource, persona); err != nil {
		return "", BoundCredential{}, err
	}
	rawToken, err := generateToken()
	if err != nil {
		return "", BoundCredential{}, fmt.Errorf("auth: generate credential token: %w", err)
	}

	query := fmt.Sprintf(`
		INSERT INTO %s (identity, token_hash, persona, resource, origin)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING %s
	`, s.table, boundColumns)
	cred, err := scanBound(s.pool.QueryRow(ctx, query, identity, hashToken(rawToken), persona, resource, OriginSignIn))
	if err != nil {
		return "", BoundCredential{}, fmt.Errorf("auth: insert bound credential: %w", err)
	}
	return rawToken, cred, nil
}

func (s *pgxBoundCredentialStore) MintHandMade(ctx context.Context, identity, resource, name, origin string, expiresAt time.Time) (string, BoundCredential, error) {
	persona := personaFromContext(ctx)
	if err := credential.CheckHandMadeMint(resource, persona, origin, expiresAt); err != nil {
		return "", BoundCredential{}, err
	}
	rawToken, err := generateToken()
	if err != nil {
		return "", BoundCredential{}, fmt.Errorf("auth: generate credential token: %w", err)
	}
	var nameArg *string
	if name != "" {
		nameArg = &name
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", BoundCredential{}, fmt.Errorf("auth: begin bound credential mint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if nameArg != nil {
		closeExpired := fmt.Sprintf(`
			UPDATE %s SET revoked_at = NOW()
			WHERE identity = $1 AND name = $2 AND revoked_at IS NULL AND expires_at <= NOW()
		`, s.table)
		if _, err := tx.Exec(ctx, closeExpired, identity, name); err != nil {
			return "", BoundCredential{}, fmt.Errorf("auth: close expired bound credential name: %w", err)
		}
	}

	insert := fmt.Sprintf(`
		INSERT INTO %s (identity, token_hash, persona, resource, origin, name, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING %s
	`, s.table, boundColumns)
	cred, err := scanBound(tx.QueryRow(ctx, insert, identity, hashToken(rawToken), persona, resource, origin, nameArg, expiresAt))
	if err != nil {
		if isBoundNameTaken(err) {
			return "", BoundCredential{}, ErrCredentialNameTaken
		}
		return "", BoundCredential{}, fmt.Errorf("auth: insert bound credential: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		if isBoundNameTaken(err) {
			return "", BoundCredential{}, ErrCredentialNameTaken
		}
		return "", BoundCredential{}, fmt.Errorf("auth: commit bound credential mint: %w", err)
	}
	return rawToken, cred, nil
}

// isBoundNameTaken reports whether err is the live (identity, name) unique
// index refusing a second credential. The token_hash unique constraint is a
// different failure and is not a name conflict.
func isBoundNameTaken(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return false
	}
	return strings.Contains(strings.ToLower(pgErr.ConstraintName), "identity_name")
}

func (s *pgxBoundCredentialStore) Verify(ctx context.Context, rawToken, resource string) (string, BoundCredential, error) {
	cred, err := scanBound(s.pool.QueryRow(ctx, s.verifyQuery, hashToken(rawToken), resource))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", BoundCredential{}, ErrInvalidCredential
	}
	if err != nil {
		return "", BoundCredential{}, fmt.Errorf("auth: verify bound credential: %w", err)
	}
	return cred.Identity, cred, nil
}

func (s *pgxBoundCredentialStore) Revoke(ctx context.Context, id uuid.UUID, identity string) error {
	query := fmt.Sprintf(`
		UPDATE %s SET revoked_at = NOW()
		WHERE id = $1 AND identity = $2 AND revoked_at IS NULL
	`, s.table)
	if _, err := s.pool.Exec(ctx, query, id, identity); err != nil {
		return fmt.Errorf("auth: revoke bound credential: %w", err)
	}
	return nil
}

func (s *pgxBoundCredentialStore) List(ctx context.Context, identity string) ([]BoundCredential, error) {
	query := fmt.Sprintf(`
		SELECT %s FROM %s
		WHERE identity = $1
		ORDER BY created_at DESC, id
	`, boundColumns, s.table)
	// A Query error surfaces through CollectRows.
	rows, _ := s.pool.Query(ctx, query, identity)
	creds, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (BoundCredential, error) {
		return scanBound(row)
	})
	if err != nil {
		return nil, fmt.Errorf("auth: list bound credentials: %w", err)
	}
	return creds, nil
}

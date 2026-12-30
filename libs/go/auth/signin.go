package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// Values of mcp_sign_in.end_reason.
const (
	signInRevoked = "revoked"
	signInReused  = "reused"
)

// inTx runs fn in a transaction. signInTimeout covers all of it, including the
// waits for a connection and for locks, and on any error nothing is kept.
//
// Read committed is required: each statement after a lock wait must see what
// the previous lock holder committed.
func (s *pgxSignInStore) inTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		return fn(ctx, tx)
	})
}

func (s *pgxSignInStore) Start(ctx context.Context, identity, resource, clientID string) (SignInTokens, error) {
	persona := personaFromContext(ctx)
	if err := credential.CheckSignInStart(resource, clientID, persona); err != nil {
		return SignInTokens{}, err
	}

	var tokens SignInTokens
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		si := SignIn{Identity: identity, Persona: persona, Resource: resource}
		query := fmt.Sprintf(`
			INSERT INTO %s (identity, persona, resource, client_id)
			VALUES ($1, $2, $3, $4)
			RETURNING id, created_at
		`, s.signIns)
		if err := tx.QueryRow(ctx, query, identity, persona, resource, clientID).Scan(&si.ID, &si.CreatedAt); err != nil {
			return err
		}
		var err error
		tokens, err = s.issue(ctx, tx, si, 1, si.CreatedAt)
		return err
	})
	if err != nil {
		return SignInTokens{}, fmt.Errorf("auth: start sign-in: %w", err)
	}
	return tokens, nil
}

func (s *pgxSignInStore) Renew(ctx context.Context, renewalToken, clientID, resource string) (SignInTokens, error) {
	var tokens SignInTokens
	var reused bool
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		tokens, reused, err = s.renew(ctx, tx, hashToken(renewalToken), clientID, resource)
		return err
	})
	switch {
	case err == ErrInvalidRenewal || err == ErrRenewalTarget:
		return SignInTokens{}, err
	case err != nil:
		return SignInTokens{}, fmt.Errorf("auth: renew sign-in: %w", err)
	case reused:
		return SignInTokens{}, ErrInvalidRenewal
	}
	return tokens, nil
}

// renew decides one renewal. reused reports that it ended the sign-in and
// issued nothing, which the caller must commit before refusing.
func (s *pgxSignInStore) renew(ctx context.Context, tx pgx.Tx, tokenHash, clientID, resource string) (tokens SignInTokens, reused bool, err error) {
	// Every change to a sign-in and its tokens happens under this row lock.
	var si SignIn
	query := fmt.Sprintf(`
		SELECT id, identity, persona, resource, last_renewed_at FROM %s
		WHERE id = (SELECT sign_in_id FROM %s WHERE token_hash = $1)
		  AND client_id = $2 AND ended_at IS NULL
		FOR UPDATE
	`, s.signIns, s.renewals)
	err = tx.QueryRow(ctx, query, tokenHash, clientID).Scan(&si.ID, &si.Identity, &si.Persona, &si.Resource, &si.LastRenewedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SignInTokens{}, false, ErrInvalidRenewal
	}
	if err != nil {
		return SignInTokens{}, false, err
	}

	// A second statement, so the clock and the token's state are read after
	// the lock is held. NOW() would be the time before the wait.
	var now time.Time
	var next int64 // seq of the pair to issue
	var replacedAt *time.Time
	var replacedBy *int64
	query = fmt.Sprintf(`
		SELECT clock_timestamp(), replaced_at, replaced_by,
		       (SELECT max(seq) + 1 FROM %[1]s WHERE sign_in_id = $2)
		FROM %[1]s WHERE token_hash = $1
	`, s.renewals)
	if err := tx.QueryRow(ctx, query, tokenHash, si.ID).Scan(&now, &replacedAt, &replacedBy, &next); err != nil {
		return SignInTokens{}, false, err
	}

	if !now.Before(si.LastRenewedAt.Add(SignInLapse)) {
		return SignInTokens{}, false, ErrInvalidRenewal
	}
	if resource != "" && resource != si.Resource {
		return SignInTokens{}, false, ErrRenewalTarget
	}

	if replacedAt != nil && now.Sub(*replacedAt) > ParallelRenewalWindow {
		used, err := s.usedSince(ctx, tx, si.ID, *replacedBy)
		if err != nil {
			return SignInTokens{}, false, err
		}
		if used {
			query = fmt.Sprintf("UPDATE %s SET ended_at = $2, end_reason = $3 WHERE id = $1", s.signIns)
			if _, err := tx.Exec(ctx, query, si.ID, now, signInReused); err != nil {
				return SignInTokens{}, false, err
			}
			return SignInTokens{}, true, s.revokeAccess(ctx, tx, si.ID, now)
		}
		if err := s.supersede(ctx, tx, si.ID, *replacedBy, next, now); err != nil {
			return SignInTokens{}, false, err
		}
	}

	// The first use and the first replacement stand: presenting the token
	// again must not extend its window.
	query = fmt.Sprintf(`
		UPDATE %s SET used_at = COALESCE(used_at, $2),
			replaced_at = COALESCE(replaced_at, $2), replaced_by = COALESCE(replaced_by, $3)
		WHERE token_hash = $1
	`, s.renewals)
	if _, err := tx.Exec(ctx, query, tokenHash, now, next); err != nil {
		return SignInTokens{}, false, err
	}
	query = fmt.Sprintf("UPDATE %s SET last_renewed_at = $2 WHERE id = $1", s.signIns)
	if _, err := tx.Exec(ctx, query, si.ID, now); err != nil {
		return SignInTokens{}, false, err
	}
	tokens, err = s.issue(ctx, tx, si, next, now)
	return tokens, false, err
}

// issue stores a new pair as number seq of the sign-in.
func (s *pgxSignInStore) issue(ctx context.Context, tx pgx.Tx, si SignIn, seq int64, now time.Time) (SignInTokens, error) {
	access, err := generateToken()
	if err != nil {
		return SignInTokens{}, fmt.Errorf("generate access token: %w", err)
	}
	renewal, err := generateToken()
	if err != nil {
		return SignInTokens{}, fmt.Errorf("generate renewal token: %w", err)
	}

	query := fmt.Sprintf(`
		WITH access AS (
			INSERT INTO %s (identity, token_hash, persona, resource, origin, created_at, expires_at, sign_in_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id
		)
		INSERT INTO %s (token_hash, sign_in_id, seq, credential_id)
		SELECT $9::text, $8::uuid, $10::bigint, id FROM access
	`, s.credentials, s.renewals)
	if _, err := tx.Exec(ctx, query,
		si.Identity, hashToken(access), si.Persona, si.Resource, OriginSignIn, now, now.Add(AccessTokenLifetime), si.ID,
		hashToken(renewal), seq,
	); err != nil {
		return SignInTokens{}, err
	}
	return SignInTokens{AccessToken: access, AccessTokenLifetime: AccessTokenLifetime, RenewalToken: renewal}, nil
}

// usedSince reports whether any token of the pairs from seq on has been used.
//
// It locks the access rows first. A concurrent Verify has then either stamped
// last_used_at, which this sees, or waits and finds the row as this
// transaction leaves it.
func (s *pgxSignInStore) usedSince(ctx context.Context, tx pgx.Tx, id uuid.UUID, seq int64) (bool, error) {
	query := fmt.Sprintf(`
		SELECT c.last_used_at, r.used_at
		FROM %s r JOIN %s c ON c.id = r.credential_id
		WHERE r.sign_in_id = $1 AND r.seq >= $2
		FOR UPDATE OF c
	`, s.renewals, s.credentials)
	// A Query error surfaces through ForEachRow.
	rows, _ := tx.Query(ctx, query, id, seq)
	used := false
	var accessUsed, renewalUsed *time.Time
	_, err := pgx.ForEachRow(rows, []any{&accessUsed, &renewalUsed}, func() error {
		used = used || accessUsed != nil || renewalUsed != nil
		return nil
	})
	return used, err
}

// supersede refuses the access tokens of the pairs from seq on, and marks
// their renewal tokens replaced by pair next. That is not use.
func (s *pgxSignInStore) supersede(ctx context.Context, tx pgx.Tx, id uuid.UUID, seq, next int64, now time.Time) error {
	query := fmt.Sprintf(`
		UPDATE %s SET revoked_at = $3
		WHERE id IN (SELECT credential_id FROM %s WHERE sign_in_id = $1 AND seq >= $2) AND revoked_at IS NULL
	`, s.credentials, s.renewals)
	if _, err := tx.Exec(ctx, query, id, seq, now); err != nil {
		return err
	}
	query = fmt.Sprintf(`
		UPDATE %s SET replaced_at = $3, replaced_by = $4
		WHERE sign_in_id = $1 AND seq >= $2 AND replaced_at IS NULL
	`, s.renewals)
	_, err := tx.Exec(ctx, query, id, seq, now, next)
	return err
}

// revokeAccess refuses every access token of a sign-in that is ending. Servers
// check only the access row, so ending without this would leave them working.
func (s *pgxSignInStore) revokeAccess(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	query := fmt.Sprintf("UPDATE %s SET revoked_at = $2 WHERE sign_in_id = $1 AND revoked_at IS NULL", s.credentials)
	_, err := tx.Exec(ctx, query, id, now)
	return err
}

func (s *pgxSignInStore) Revoke(ctx context.Context, id uuid.UUID, identity string) error {
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var now time.Time
		query := fmt.Sprintf(`
			UPDATE %s SET ended_at = clock_timestamp(), end_reason = $3
			WHERE id = $1 AND identity = $2 AND ended_at IS NULL
			  AND last_renewed_at > clock_timestamp() - $4::interval
			RETURNING ended_at
		`, s.signIns)
		err := tx.QueryRow(ctx, query, id, identity, signInRevoked, SignInLapse).Scan(&now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Not one statement with the above: this one must see a pair issued
		// while the first waited for the row lock.
		return s.revokeAccess(ctx, tx, id, now)
	})
	if err != nil {
		return fmt.Errorf("auth: revoke sign-in: %w", err)
	}
	return nil
}

func (s *pgxSignInStore) List(ctx context.Context, identity string) ([]SignIn, error) {
	query := fmt.Sprintf(`
		SELECT %s, (SELECT max(c.last_used_at) FROM %s c WHERE c.sign_in_id = s.id)
		FROM %s s
		WHERE identity = $1 AND ended_at IS NULL AND last_renewed_at > NOW() - $2::interval
		ORDER BY created_at DESC, id
	`, signInColumns, s.credentials, s.signIns)
	// A Query error surfaces through CollectRows.
	rows, _ := s.pool.Query(ctx, query, identity, SignInLapse)
	signIns, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SignIn, error) {
		var si SignIn
		err := row.Scan(
			&si.ID, &si.Identity, &si.Persona, &si.Resource, &si.ClientID,
			&si.CreatedAt, &si.LastRenewedAt, &si.LastUsedAt,
		)
		si.LapsesAt = si.LastRenewedAt.Add(SignInLapse)
		return si, err
	})
	if err != nil {
		return nil, fmt.Errorf("auth: list sign-ins: %w", err)
	}
	return signIns, nil
}

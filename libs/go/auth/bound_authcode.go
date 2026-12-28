package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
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
	if cfg.Pool == nil {
		return nil, errors.New("auth: BoundAuthCodeStoreConfig.Pool is required")
	}
	if cfg.TableName == "" {
		cfg.TableName = defaultBoundAuthCodeTableName
	}
	if err := validateIdentifier(cfg.TableName, "TableName"); err != nil {
		return nil, err
	}

	s := &pgxBoundAuthCodeStore{pool: cfg.Pool, table: cfg.TableName}
	if _, err := s.pool.Exec(ctx, "SELECT "+boundAuthCodeColumns+" FROM "+s.table+" LIMIT 0"); err != nil {
		return nil, fmt.Errorf(
			"auth: bound auth code table preflight failed for table %q — apply your domain's mcp_bound_auth_code migration (see libs/go/auth/README.md schema contract) before calling NewPostgresBoundAuthCodeStore: %w",
			s.table, err,
		)
	}
	return s, nil
}

// errBoundCodeResource refuses a code that would not be bound to anything.
var errBoundCodeResource = errors.New("auth: a bound authorization code requires a resource")

const boundAuthCodeColumns = "code_hash, client_id, redirect_uri, identity, code_challenge, code_challenge_method, expires_at, persona, resource"

type pgxBoundAuthCodeStore struct {
	pool  *pgxpool.Pool
	table string
}

var _ BoundAuthCodeStore = (*pgxBoundAuthCodeStore)(nil)

// pruneExpired best-effort deletes expired codes on every access, so the
// store needs no background goroutine. Consume does not depend on it.
func (s *pgxBoundAuthCodeStore) pruneExpired(ctx context.Context) {
	_, _ = s.pool.Exec(ctx, "DELETE FROM "+s.table+" WHERE expires_at <= NOW()")
}

func (s *pgxBoundAuthCodeStore) Save(ctx context.Context, code BoundAuthCode) error {
	if code.Resource == "" {
		return errBoundCodeResource
	}
	s.pruneExpired(ctx)

	query := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9)",
		s.table, boundAuthCodeColumns,
	)
	if _, err := s.pool.Exec(ctx, query,
		code.Code, code.ClientID, code.RedirectURI, code.Identity, code.CodeChallenge,
		code.CodeChallengeMethod, code.ExpiresAt, code.Persona, code.Resource,
	); err != nil {
		return fmt.Errorf("auth: insert bound auth code: %w", err)
	}
	return nil
}

// Consume relies on DELETE ... RETURNING for single use across replicas: of
// two concurrent calls, the second matches no row.
func (s *pgxBoundAuthCodeStore) Consume(ctx context.Context, rawCode string) (BoundAuthCode, error) {
	s.pruneExpired(ctx)

	query := fmt.Sprintf("DELETE FROM %s WHERE code_hash = $1 AND expires_at > NOW() RETURNING %s", s.table, boundAuthCodeColumns)
	var code BoundAuthCode
	var persona *string
	err := s.pool.QueryRow(ctx, query, hashToken(rawCode)).Scan(
		&code.Code, &code.ClientID, &code.RedirectURI, &code.Identity, &code.CodeChallenge,
		&code.CodeChallengeMethod, &code.ExpiresAt, &persona, &code.Resource,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return BoundAuthCode{}, ErrAuthCodeNotFound
	}
	if err != nil {
		return BoundAuthCode{}, fmt.Errorf("auth: consume bound auth code: %w", err)
	}
	if persona != nil {
		code.Persona = *persona
	}
	return code, nil
}

type memoryBoundAuthCodeStore struct {
	mu    sync.Mutex
	codes map[string]BoundAuthCode
}

var _ BoundAuthCodeStore = (*memoryBoundAuthCodeStore)(nil)

// NewMemoryBoundAuthCodeStore constructs a BoundAuthCodeStore backed by an
// in-process map. Like NewMemoryAuthCodeStore, it only suits a single
// replica.
func NewMemoryBoundAuthCodeStore() BoundAuthCodeStore {
	return &memoryBoundAuthCodeStore{codes: make(map[string]BoundAuthCode)}
}

func (m *memoryBoundAuthCodeStore) pruneLocked() {
	now := time.Now()
	for hash, code := range m.codes {
		if !code.ExpiresAt.After(now) {
			delete(m.codes, hash)
		}
	}
}

func (m *memoryBoundAuthCodeStore) Save(_ context.Context, code BoundAuthCode) error {
	if code.Resource == "" {
		return errBoundCodeResource
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	m.codes[code.Code] = code
	return nil
}

func (m *memoryBoundAuthCodeStore) Consume(_ context.Context, rawCode string) (BoundAuthCode, error) {
	hash := hashToken(rawCode)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	code, ok := m.codes[hash]
	if !ok {
		return BoundAuthCode{}, ErrAuthCodeNotFound
	}
	delete(m.codes, hash)
	return code, nil
}

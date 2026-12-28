package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/auth"
)

// mcpCallerResolver adapts ui's Keycloak sign-in session to auth.CallerResolver so
// /authorize resolves the signed-in operator's (iss, sub) identity and persona
// without rendering a login form; callers holding neither role are refused.
func (app *App) mcpCallerResolver() auth.CallerResolver {
	return mcpResolver{app: app}
}

type mcpResolver struct{ app *App }

func (m mcpResolver) ResolveCaller(r *http.Request) (string, bool) {
	return m.app.operatorEncodedIdentity(r)
}

func (m mcpResolver) ResolveCallerPersona(r *http.Request) (string, bool) {
	persona, ok := m.app.operatorPersona(r)
	return string(persona), ok
}

// setupMCPAuth builds the OAuth2 authorization-server front end on Postgres-backed
// stores, since /authorize, /token and /register can land on different replicas.
func setupMCPAuth(ctx context.Context, pool *pgxpool.Pool, cfg config, resolver auth.CallerResolver) (*auth.Provider, auth.NamedCredentialStore, error) {
	recordOrigin, err := hasOriginColumn(ctx, pool)
	if err != nil {
		return nil, nil, err
	}
	provider, credentials, err := auth.NewPostgresProvider(ctx, mcpProviderConfig(pool, cfg, resolver, recordOrigin))
	if err != nil {
		return nil, nil, err
	}
	named, ok := credentials.(auth.NamedCredentialStore)
	if !ok {
		return nil, nil, errors.New("krill/ui: MCP credential store does not implement auth.NamedCredentialStore — apply migration 039 (mcp_credential.name) and set StoreConfig.NameColumn")
	}
	return provider, named, nil
}

// mcpProviderConfig is the sign-in provider's configuration. Binding is unset,
// so every sign-in issues a credential that is not tied to a URL.
func mcpProviderConfig(pool *pgxpool.Pool, cfg config, resolver auth.CallerResolver, recordOrigin bool) auth.PostgresProviderConfig {
	credentials := auth.StoreConfig{PersonaColumn: "persona", NameColumn: "name"}
	if recordOrigin {
		credentials.OriginColumn = "origin"
	}
	return auth.PostgresProviderConfig{
		Pool:         pool,
		Issuer:       cfg.UIPublicURL,
		Resource:     cfg.MCPPublicURL,
		ResourceName: "krill MCP",
		Resolver:     resolver,
		Credentials:  credentials,
	}
}

// hasOriginColumn reports whether mcp_credential has the origin column. The
// store's own preflight checks only that the table exists, so configuring a
// missing column would make every sign-in and credential listing fail.
func hasOriginColumn(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	_, err := pool.Exec(ctx, "SELECT origin FROM mcp_credential LIMIT 0")
	switch {
	case err == nil:
		return true, nil
	case pgErrorCode(err) == pgUndefinedColumn:
		slog.Warn("mcp_credential.origin is missing; new credentials will not record how they were created until migration 040 is applied and krill-ui restarts", "error", err)
		return false, nil
	default:
		return false, fmt.Errorf("check mcp_credential.origin: %w", err)
	}
}

// Postgres error codes for a table or column that does not exist, as when a
// migration has not been applied yet.
const (
	pgUndefinedTable  = "42P01"
	pgUndefinedColumn = "42703"
)

func pgErrorCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// boundCredentials is the part of auth.BoundCredentialStore this binary uses:
// it shows and revokes URL-bound credentials and never mints one.
type boundCredentials interface {
	Revoke(ctx context.Context, id uuid.UUID, identity string) error
	List(ctx context.Context, identity string) ([]auth.BoundCredential, error)
}

// lazyBoundCredentials opens the bound store on first use and retries until it
// opens, so a replica that started before the table existed picks it up without
// a restart. While the table is missing there are no bound credentials.
type lazyBoundCredentials struct {
	pool *pgxpool.Pool

	mu    sync.Mutex
	store auth.BoundCredentialStore
}

// newBoundCredentials logs one warning if the table is missing at boot.
func newBoundCredentials(ctx context.Context, pool *pgxpool.Pool) *lazyBoundCredentials {
	l := &lazyBoundCredentials{pool: pool}
	if _, err := l.open(ctx); err != nil {
		slog.Warn("bound credential store unavailable; the credentials page will retry on each request", "error", err)
	}
	return l
}

func (l *lazyBoundCredentials) open(ctx context.Context) (auth.BoundCredentialStore, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store == nil {
		store, err := auth.NewBoundCredentialStore(ctx, auth.BoundStoreConfig{Pool: l.pool})
		if err != nil {
			return nil, err
		}
		l.store = store
	}
	return l.store, nil
}

func (l *lazyBoundCredentials) List(ctx context.Context, identity string) ([]auth.BoundCredential, error) {
	store, err := l.open(ctx)
	if err == nil {
		var creds []auth.BoundCredential
		if creds, err = store.List(ctx, identity); err == nil {
			return creds, nil
		}
	}
	if pgErrorCode(err) == pgUndefinedTable {
		return nil, nil
	}
	return nil, err
}

func (l *lazyBoundCredentials) Revoke(ctx context.Context, id uuid.UUID, identity string) error {
	store, err := l.open(ctx)
	if err != nil {
		return err
	}
	return store.Revoke(ctx, id, identity)
}

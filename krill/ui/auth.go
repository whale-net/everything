package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/krill/mcpurl"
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
	urls, err := mcpurl.New(cfg.MCPPublicURL)
	if err != nil {
		return nil, nil, fmt.Errorf("krill/ui: KRILL_MCP_PUBLIC_URL: %w", err)
	}
	providerCfg := mcpProviderConfig(pool, cfg, resolver, recordOrigin)
	providerCfg.Binding = mcpURLBinding(ctx, pool, urls)
	provider, credentials, err := auth.NewPostgresProvider(ctx, providerCfg)
	if err != nil {
		return nil, nil, err
	}
	named, ok := credentials.(auth.NamedCredentialStore)
	if !ok {
		return nil, nil, errors.New("krill/ui: MCP credential store does not implement auth.NamedCredentialStore — apply migration 039 (mcp_credential.name) and set StoreConfig.NameColumn")
	}
	return provider, named, nil
}

// mcpProviderConfig is the sign-in provider's configuration. setupMCPAuth sets
// Binding, which decides whether a sign-in's token is tied to a URL.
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

// handMadeCredentialLifetime is how long a credential created by hand works.
// It is also the expiry the self-serve API applies, so both creation paths agree.
const handMadeCredentialLifetime = 30 * 24 * time.Hour

// mcpURLBinding makes a sign-in's token bound to the /mcp URL the client names
// (RFC 8707). RequireBound refuses a sign-in that names no URL or only the base
// address. The bound stores open lazily, so a filtered URL is refused, not
// issued unbound, while a table is missing.
func mcpURLBinding(ctx context.Context, pool *pgxpool.Pool, urls *mcpurl.Resolver) *auth.ResourceBinding {
	return &auth.ResourceBinding{
		Classify: func(resource string) (auth.ResourceKind, string) {
			target, err := urls.Resolve(resource)
			if err != nil {
				return auth.ResourceInvalid, ""
			}
			switch target.Kind {
			case mcpurl.KindBound:
				return auth.ResourceBound, target.URL
			case mcpurl.KindUnbound:
				return auth.ResourceUnbound, ""
			}
			return auth.ResourceInvalid, ""
		},
		Credentials:      &lazyBoundCredentials{pool: pool},
		AuthCodes:        newBoundAuthCodes(ctx, pool),
		SignIns:          newSignIns(ctx, pool),
		HandMadeLifetime: handMadeCredentialLifetime,
		RequireBound:     true,
	}
}

// lazyBoundAuthCodes opens the bound auth-code store on first use and retries
// until it opens. While the table is missing, a bound sign-in fails at Save.
type lazyBoundAuthCodes struct {
	pool *pgxpool.Pool

	mu    sync.Mutex
	store auth.BoundAuthCodeStore
}

// newBoundAuthCodes logs one warning if the table is missing at boot.
func newBoundAuthCodes(ctx context.Context, pool *pgxpool.Pool) *lazyBoundAuthCodes {
	l := &lazyBoundAuthCodes{pool: pool}
	if _, err := l.open(ctx); err != nil {
		slog.Warn("bound auth code store unavailable; URL-bound sign-ins are refused until it opens", "error", err)
	}
	return l
}

func (l *lazyBoundAuthCodes) open(ctx context.Context) (auth.BoundAuthCodeStore, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store == nil {
		store, err := auth.NewPostgresBoundAuthCodeStore(ctx, auth.BoundAuthCodeStoreConfig{Pool: l.pool})
		if err != nil {
			return nil, err
		}
		l.store = store
	}
	return l.store, nil
}

func (l *lazyBoundAuthCodes) Save(ctx context.Context, code auth.BoundAuthCode) error {
	store, err := l.open(ctx)
	if err != nil {
		return err
	}
	return store.Save(ctx, code)
}

func (l *lazyBoundAuthCodes) Consume(ctx context.Context, rawCode string) (auth.BoundAuthCode, error) {
	store, err := l.open(ctx)
	if err != nil {
		return auth.BoundAuthCode{}, err
	}
	return store.Consume(ctx, rawCode)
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
	MintHandMade(ctx context.Context, identity, resource, name, origin string, expiresAt time.Time) (string, auth.BoundCredential, error)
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

func (l *lazyBoundCredentials) MintBound(ctx context.Context, identity, resource string) (string, auth.BoundCredential, error) {
	store, err := l.open(ctx)
	if err != nil {
		return "", auth.BoundCredential{}, err
	}
	return store.MintBound(ctx, identity, resource)
}

func (l *lazyBoundCredentials) MintHandMade(ctx context.Context, identity, resource, name, origin string, expiresAt time.Time) (string, auth.BoundCredential, error) {
	store, err := l.open(ctx)
	if err != nil {
		return "", auth.BoundCredential{}, err
	}
	return store.MintHandMade(ctx, identity, resource, name, origin, expiresAt)
}

func (l *lazyBoundCredentials) Verify(ctx context.Context, rawToken, resource string) (string, auth.BoundCredential, error) {
	store, err := l.open(ctx)
	if err != nil {
		return "", auth.BoundCredential{}, err
	}
	return store.Verify(ctx, rawToken, resource)
}

// signInStore is the part of auth.SignInStore this binary uses, plus the ids of
// the bound credentials that are a sign-in's access tokens. Those are never
// listed as rows of their own: the sign-in is the row.
type signInStore interface {
	List(ctx context.Context, identity string) ([]auth.SignIn, error)
	Revoke(ctx context.Context, id uuid.UUID, identity string) error
	AccessTokenIDs(ctx context.Context, identity string) (map[uuid.UUID]bool, error)
}

// lazySignIns opens the sign-in store on first use and retries until it opens,
// so a replica that started before migration 041 picks the table up later.
// While the table is missing there are no sign-ins.
type lazySignIns struct {
	pool *pgxpool.Pool

	mu    sync.Mutex
	store auth.SignInStore
}

// newSignIns logs one warning if the table is missing at boot.
func newSignIns(ctx context.Context, pool *pgxpool.Pool) *lazySignIns {
	l := &lazySignIns{pool: pool}
	if _, err := l.open(ctx); err != nil {
		slog.Warn("sign-in store unavailable; the credentials page will retry on each request", "error", err)
	}
	return l
}

func (l *lazySignIns) open(ctx context.Context) (auth.SignInStore, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store == nil {
		store, err := auth.NewPostgresSignInStore(ctx, auth.SignInStoreConfig{Pool: l.pool})
		if err != nil {
			return nil, err
		}
		l.store = store
	}
	return l.store, nil
}

// Start and Renew fail while the table is missing, so a bound sign-in is
// refused rather than issued a token with no expiry.
func (l *lazySignIns) Start(ctx context.Context, identity, resource, clientID string) (auth.SignInTokens, error) {
	store, err := l.open(ctx)
	if err != nil {
		return auth.SignInTokens{}, err
	}
	return store.Start(ctx, identity, resource, clientID)
}

func (l *lazySignIns) Renew(ctx context.Context, renewalToken, clientID, resource string) (auth.SignInTokens, error) {
	store, err := l.open(ctx)
	if err != nil {
		return auth.SignInTokens{}, err
	}
	return store.Renew(ctx, renewalToken, clientID, resource)
}

// missingSignInSchema reports whether err says the sign-in table, or the
// sign_in_id column on the bound table, is not there yet.
func missingSignInSchema(err error) bool {
	code := pgErrorCode(err)
	return code == pgUndefinedTable || code == pgUndefinedColumn
}

func (l *lazySignIns) List(ctx context.Context, identity string) ([]auth.SignIn, error) {
	store, err := l.open(ctx)
	if err == nil {
		var signIns []auth.SignIn
		if signIns, err = store.List(ctx, identity); err == nil {
			return signIns, nil
		}
	}
	if missingSignInSchema(err) {
		return nil, nil
	}
	return nil, err
}

func (l *lazySignIns) Revoke(ctx context.Context, id uuid.UUID, identity string) error {
	store, err := l.open(ctx)
	if err != nil {
		return err
	}
	return store.Revoke(ctx, id, identity)
}

// AccessTokenIDs reads which of identity's bound credentials are sign-in access
// tokens. auth.BoundCredential does not carry sign_in_id, so this reads the
// column directly, as the mcp_credential origin preflight does.
func (l *lazySignIns) AccessTokenIDs(ctx context.Context, identity string) (map[uuid.UUID]bool, error) {
	rows, err := l.pool.Query(ctx,
		"SELECT id FROM mcp_bound_credential WHERE identity = $1 AND sign_in_id IS NOT NULL", identity)
	if err != nil {
		if missingSignInSchema(err) {
			return map[uuid.UUID]bool{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	ids := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	if err := rows.Err(); err != nil {
		if missingSignInSchema(err) {
			return map[uuid.UUID]bool{}, nil
		}
		return nil, err
	}
	return ids, nil
}

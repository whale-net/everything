// Package apitoken is the opaque API token store for leaflab-api. Developers
// mint a token in the LeafLab UI and send it as a bearer (dev_ota reads it
// from LEAFLAB_API_TOKEN). The store is a libs/go/auth CredentialStore over
// leaflab_api_token (migration 021): only SHA-256 hashes are persisted, and
// a token's identity is the owner's OIDC sub.
package apitoken

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/auth"
)

// TableName is the leaflab_api_token table created by migration 021.
const TableName = "leaflab_api_token"

// Issuer is the grpcauth.Claims.Issuer stamped on a token-authenticated call,
// so handlers can tell it apart from a Keycloak JWT.
const Issuer = "leaflab-api-token"

// Origin values persisted in the leaflab_api_token.origin column (migration 028).
const (
	OriginSignIn    = auth.OriginSignIn
	OriginNamed     = auth.OriginNamed
	OriginSelfServe = auth.OriginSelfServe
	// OriginTokensPage marks a token the user minted on the UI's /tokens page.
	OriginTokensPage = "tokens_page"
)

// ErrWrongOrigin is returned by VerifyWithOrigin when a verified credential's
// origin is missing, empty, or not in the caller's allowedOrigins list.
var ErrWrongOrigin = errors.New("apitoken: credential origin not allowed")

// VerifyWithOrigin verifies raw via store and checks that the credential's
// origin is present and listed in allowedOrigins. Missing, empty, or
// non-matching origins are refused with ErrWrongOrigin.
func VerifyWithOrigin(ctx context.Context, store auth.CredentialStore, raw string, allowedOrigins []string) (identity string, cred auth.Credential, err error) {
	identity, cred, err = store.Verify(ctx, raw)
	if err != nil {
		return "", auth.Credential{}, err
	}
	if cred.Origin == "" || !slices.Contains(allowedOrigins, cred.Origin) {
		return "", auth.Credential{}, ErrWrongOrigin
	}
	return identity, cred, nil
}

// NewStore returns the named-credential store over TableName. It fails at
// construction if the migration has not been applied.
func NewStore(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	store, err := auth.NewCredentialStore(ctx, auth.StoreConfig{
		Pool:         pool,
		TableName:    TableName,
		NameColumn:   "name",
		OriginColumn: "origin",
	})
	if err != nil {
		return nil, err
	}
	named, ok := store.(auth.NamedCredentialStore)
	if !ok {
		return nil, errors.New("apitoken: credential store does not support named credentials")
	}
	return &Store{NamedCredentialStore: named, pool: pool}, nil
}

// Store is the named-credential store over TableName.
type Store struct {
	auth.NamedCredentialStore
	pool *pgxpool.Pool
}

// MintTokensPage mints a named token with OriginTokensPage, with change access
// only when the owner asked for it. If that cannot be recorded, the token is
// revoked and never returned.
func (s *Store) MintTokensPage(ctx context.Context, identity, name string, changeAccess bool) (string, auth.Credential, error) {
	raw, cred, err := s.MintNamed(ctx, identity, name)
	if err != nil {
		return "", auth.Credential{}, err
	}
	_, err = s.pool.Exec(ctx, "UPDATE "+TableName+" SET origin = $1, change_access = $2 WHERE id = $3",
		OriginTokensPage, changeAccess, cred.ID)
	if err != nil {
		return "", auth.Credential{}, errors.Join(err, s.Revoke(context.WithoutCancel(ctx), cred.ID, identity))
	}
	cred.Origin = OriginTokensPage
	return raw, cred, nil
}

// IsAPIToken reports whether a bearer token is an opaque API token rather
// than a Keycloak JWT. A JWT is three non-empty dot-separated segments.
func IsAPIToken(bearer string) bool {
	if bearer == "" {
		return false
	}
	parts := strings.Split(bearer, ".")
	if len(parts) != 3 {
		return true
	}
	for _, p := range parts {
		if p == "" {
			return true
		}
	}
	return false
}

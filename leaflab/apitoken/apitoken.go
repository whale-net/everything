// Package apitoken is the opaque API token store for leaflab-api. Developers
// mint a token in the LeafLab UI and send it as a bearer (dev_ota reads it
// from LEAFLAB_API_TOKEN). The store is a libs/go/auth CredentialStore over
// leaflab_api_token (migration 021): only SHA-256 hashes are persisted, and
// a token's identity is the owner's OIDC sub.
package apitoken

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/auth"
)

// TableName is the leaflab_api_token table created by migration 021.
const TableName = "leaflab_api_token"

// Issuer is the grpcauth.Claims.Issuer stamped on a token-authenticated call,
// so handlers can tell it apart from a Keycloak JWT.
const Issuer = "leaflab-api-token"

// NewStore returns the named-credential store over TableName. It fails at
// construction if the migration has not been applied.
func NewStore(ctx context.Context, pool *pgxpool.Pool) (auth.NamedCredentialStore, error) {
	store, err := auth.NewCredentialStore(ctx, auth.StoreConfig{
		Pool:       pool,
		TableName:  TableName,
		NameColumn: "name",
	})
	if err != nil {
		return nil, err
	}
	named, ok := store.(auth.NamedCredentialStore)
	if !ok {
		return nil, errors.New("apitoken: credential store does not support named credentials")
	}
	return named, nil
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

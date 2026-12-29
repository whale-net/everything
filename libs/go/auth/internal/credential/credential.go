// Package credential holds the types libs/go/auth shares with its authtest
// fakes. libs/go/auth's own tests import authtest, so authtest cannot import
// libs/go/auth; both import this package instead. Everyone else uses the
// aliases in libs/go/auth.
package credential

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Credential is one row of the consuming domain's auth credential table.
// TokenHash is always the hex-encoded SHA-256 hash of the raw bearer token
// (NFR1) — the raw token itself is never persisted and never appears on
// this struct.
type Credential struct {
	ID         uuid.UUID
	Identity   string
	TokenHash  string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time

	// Persona is the persona resolved at Mint time. Empty unless the store
	// was configured with StoreConfig.PersonaColumn (opt-in).
	Persona string

	// Name is the operator-chosen label on the credential. Empty unless the
	// store was configured with StoreConfig.NameColumn (opt-in) — a store
	// without one neither reads nor writes a name.
	Name string

	// Origin is how the credential was created, one of the Origin constants.
	// Empty when unknown: the store has no StoreConfig.OriginColumn, or the
	// row was written by a server that does not record it.
	Origin string
}

// BoundCredential is a credential that works for exactly one URL.
type BoundCredential struct {
	Credential

	// Resource is the canonical URL, filters included, the token works for.
	Resource string

	// ExpiresAt is when the token stops working. Nil never expires.
	ExpiresAt *time.Time
}

// Values of Credential.Origin.
const (
	OriginSignIn    = "sign_in"
	OriginSelfServe = "self_serve"
	OriginNamed     = "named"
)

// ErrInvalid is libs/go/auth's ErrInvalidCredential.
var ErrInvalid = errors.New("auth: invalid or revoked credential")

// ErrNameTaken is libs/go/auth's ErrCredentialNameTaken: a live credential of
// the same identity already holds the name.
var ErrNameTaken = errors.New("auth: credential name is already in use")

// CheckHandMadeMint refuses a hand-made bound mint that lacks a resource, a
// persona, a known origin or an expiry.
func CheckHandMadeMint(resource, persona, origin string, expiresAt time.Time) error {
	if err := CheckBoundMint(resource, persona); err != nil {
		return err
	}
	if origin != OriginNamed && origin != OriginSelfServe {
		return errors.New("auth: a hand-made credential needs origin named or self_serve")
	}
	if expiresAt.IsZero() {
		return errors.New("auth: a hand-made credential requires an expiry")
	}
	return nil
}

// CheckBoundMint refuses a bound mint that lacks a resource or a persona.
func CheckBoundMint(resource, persona string) error {
	if resource == "" {
		return errors.New("auth: MintBound requires a resource")
	}
	if persona == "" {
		return errors.New("auth: MintBound requires a persona on the context (see WithPersona)")
	}
	return nil
}

type personaCtxKey struct{}

// WithPersona returns ctx carrying persona.
func WithPersona(ctx context.Context, persona string) context.Context {
	return context.WithValue(ctx, personaCtxKey{}, persona)
}

// PersonaFromContext returns the persona WithPersona stored, or "".
func PersonaFromContext(ctx context.Context) string {
	p, _ := ctx.Value(personaCtxKey{}).(string)
	return p
}

package credential

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// SignIn is one live sign-in: a user's grant to one client for one URL. It
// lasts across renewals and never carries a token.
type SignIn struct {
	ID       uuid.UUID
	Identity string
	Persona  string

	// Resource is the canonical URL, filters included, its access tokens
	// work for.
	Resource string

	// ClientID is the only OAuth client that may renew it.
	ClientID string

	CreatedAt time.Time

	// LastRenewedAt equals CreatedAt until the first renewal.
	LastRenewedAt time.Time

	// LastUsedAt is the latest use of any of its access tokens. Nil if none
	// has been used.
	LastUsedAt *time.Time

	// LapsesAt is when it ends unless renewed first.
	LapsesAt time.Time
}

// SignInTokens is the pair issued by a sign-in or a renewal. Both tokens are
// raw and are returned exactly once: never log this struct.
type SignInTokens struct {
	AccessToken string

	// AccessTokenLifetime is how long AccessToken works from its issue.
	AccessTokenLifetime time.Duration

	RenewalToken string
}

// Lifetimes of a sign-in and its tokens.
const (
	// AccessTokenLifetime is how long an access token works.
	AccessTokenLifetime = time.Hour

	// SignInLapse is how long a sign-in lives after its last renewal.
	SignInLapse = 30 * 24 * time.Hour

	// ParallelRenewalWindow is how long a replaced renewal token still gets a
	// new pair, so processes sharing it can renew at the same moment.
	ParallelRenewalWindow = time.Minute
)

var (
	// ErrInvalidRenewal is libs/go/auth's ErrInvalidRenewal.
	ErrInvalidRenewal = errors.New("auth: invalid renewal token")

	// ErrRenewalTarget is libs/go/auth's ErrRenewalTarget.
	ErrRenewalTarget = errors.New("auth: renewal names a different resource")
)

// CheckSignInStart refuses a sign-in that lacks a resource, client or persona.
func CheckSignInStart(resource, clientID, persona string) error {
	switch {
	case resource == "":
		return errors.New("auth: a sign-in requires a resource")
	case clientID == "":
		return errors.New("auth: a sign-in requires a client id")
	case persona == "":
		return errors.New("auth: a sign-in requires a persona on the context (see WithPersona)")
	}
	return nil
}

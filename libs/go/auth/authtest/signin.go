package authtest

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/auth/internal/credential"
)

// SignInStore is an in-memory auth.SignInStore that follows the Postgres
// store's rules.
type SignInStore struct {
	creds *BoundCredentialStore // holds the access tokens; its mu guards both
}

// NewSignInStore returns an empty SignInStore whose access tokens are stored
// in, and verified by, creds.
func NewSignInStore(creds *BoundCredentialStore) *SignInStore {
	return &SignInStore{creds: creds}
}

// SetClock replaces time.Now for this store and the BoundCredentialStore it
// was built on.
func (s *SignInStore) SetClock(now func() time.Time) {
	s.creds.mu.Lock()
	defer s.creds.mu.Unlock()
	s.creds.now = now
}

var errSignInNotImplemented = errors.New("authtest: SignInStore is not implemented")

// Start implements auth.SignInStore.
func (s *SignInStore) Start(ctx context.Context, identity, resource, clientID string) (credential.SignInTokens, error) {
	return credential.SignInTokens{}, errSignInNotImplemented
}

// Renew implements auth.SignInStore.
func (s *SignInStore) Renew(ctx context.Context, renewalToken, clientID, resource string) (credential.SignInTokens, error) {
	return credential.SignInTokens{}, errSignInNotImplemented
}

// Revoke implements auth.SignInStore.
func (s *SignInStore) Revoke(ctx context.Context, id uuid.UUID, identity string) error {
	return errSignInNotImplemented
}

// List implements auth.SignInStore.
func (s *SignInStore) List(ctx context.Context, identity string) ([]credential.SignIn, error) {
	return nil, errSignInNotImplemented
}

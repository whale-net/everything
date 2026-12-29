package authtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/auth/internal/credential"
)

// BoundCredentialStore is an in-memory auth.BoundCredentialStore that follows
// the Postgres store's rules.
type BoundCredentialStore struct {
	mu    sync.Mutex
	creds []*credential.BoundCredential // oldest first
	now   func() time.Time

	// RequireExpiry mirrors auth.BoundStoreConfig.RequireExpiry: Verify
	// refuses a credential with no expiry. Set it before use.
	RequireExpiry bool
}

// NewBoundCredentialStore returns an empty BoundCredentialStore.
func NewBoundCredentialStore() *BoundCredentialStore {
	return &BoundCredentialStore{now: time.Now}
}

func hash(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// MintBound implements auth.BoundCredentialStore.
func (s *BoundCredentialStore) MintBound(ctx context.Context, identity, resource string) (string, credential.BoundCredential, error) {
	persona := credential.PersonaFromContext(ctx)
	if err := credential.CheckBoundMint(resource, persona); err != nil {
		return "", credential.BoundCredential{}, err
	}
	rawToken := "bound-" + uuid.NewString()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := &credential.BoundCredential{
		Credential: credential.Credential{
			ID:        uuid.New(),
			Identity:  identity,
			TokenHash: hash(rawToken),
			CreatedAt: s.now(),
			Persona:   persona,
			Origin:    credential.OriginSignIn,
		},
		Resource: resource,
	}
	s.creds = append(s.creds, c)
	return rawToken, *c, nil
}

// MintHandMade implements auth.BoundCredentialStore.
func (s *BoundCredentialStore) MintHandMade(ctx context.Context, identity, resource, name, origin string, expiresAt time.Time) (string, credential.BoundCredential, error) {
	persona := credential.PersonaFromContext(ctx)
	if err := credential.CheckHandMadeMint(resource, persona, origin, expiresAt); err != nil {
		return "", credential.BoundCredential{}, err
	}
	rawToken := "bound-" + uuid.NewString()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if name != "" {
		// Same order as the Postgres mint: close an expired holder of the
		// name, then refuse if a live one remains.
		for _, c := range s.creds {
			if c.Identity != identity || c.Name != name || c.RevokedAt != nil {
				continue
			}
			if c.ExpiresAt != nil && !c.ExpiresAt.After(now) {
				c.RevokedAt = &now
				continue
			}
			return "", credential.BoundCredential{}, credential.ErrNameTaken
		}
	}
	c := &credential.BoundCredential{
		Credential: credential.Credential{
			ID:        uuid.New(),
			Identity:  identity,
			TokenHash: hash(rawToken),
			CreatedAt: now,
			Persona:   persona,
			Name:      name,
			Origin:    origin,
		},
		Resource:  resource,
		ExpiresAt: &expiresAt,
	}
	s.creds = append(s.creds, c)
	return rawToken, *c, nil
}

// Verify implements auth.BoundCredentialStore.
func (s *BoundCredentialStore) Verify(_ context.Context, rawToken, resource string) (string, credential.BoundCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, c := range s.creds {
		if c.TokenHash == hash(rawToken) && c.Resource == resource && c.RevokedAt == nil &&
			s.unexpired(c, now) {
			c.LastUsedAt = &now
			return c.Identity, *c, nil
		}
	}
	return "", credential.BoundCredential{}, credential.ErrInvalid
}

// unexpired reports whether Verify may accept c at now. Callers hold s.mu.
func (s *BoundCredentialStore) unexpired(c *credential.BoundCredential, now time.Time) bool {
	if c.ExpiresAt == nil {
		return !s.RequireExpiry
	}
	return c.ExpiresAt.After(now)
}

// Revoke implements auth.BoundCredentialStore.
func (s *BoundCredentialStore) Revoke(_ context.Context, id uuid.UUID, identity string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.creds {
		if c.ID == id && c.Identity == identity && c.RevokedAt == nil {
			now := s.now()
			c.RevokedAt = &now
		}
	}
	return nil
}

// List implements auth.BoundCredentialStore.
func (s *BoundCredentialStore) List(_ context.Context, identity string) ([]credential.BoundCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []credential.BoundCredential
	for _, c := range slices.Backward(s.creds) {
		if c.Identity == identity {
			out = append(out, *c)
		}
	}
	return out, nil
}

// SetExpiry sets when a stored credential expires; nil means never. The
// auth.BoundCredentialStore interface has no way to do this.
func (s *BoundCredentialStore) SetExpiry(id uuid.UUID, at *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.creds {
		if c.ID == id {
			c.ExpiresAt = at
			return nil
		}
	}
	return fmt.Errorf("authtest: no bound credential %s", id)
}

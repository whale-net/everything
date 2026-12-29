package authtest

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/auth/internal/credential"
)

// SignInStore is an in-memory auth.SignInStore that follows the Postgres
// store's rules.
type SignInStore struct {
	creds   *BoundCredentialStore // holds the access tokens; its mu guards both
	signIns []*signIn             // oldest first
}

type signIn struct {
	credential.SignIn
	ended bool
	pairs []*signInPair // in the order issued
}

type signInPair struct {
	renewalHash string
	access      *credential.BoundCredential
	used        bool // a renewal succeeded with it; being replaced is not use

	// Set together when the renewal token is replaced. replacedBy is the
	// index in pairs of the pair that replaced it.
	replacedAt *time.Time
	replacedBy int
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

// Start implements auth.SignInStore.
func (s *SignInStore) Start(ctx context.Context, identity, resource, clientID string) (credential.SignInTokens, error) {
	persona := credential.PersonaFromContext(ctx)
	if err := credential.CheckSignInStart(resource, clientID, persona); err != nil {
		return credential.SignInTokens{}, err
	}
	s.creds.mu.Lock()
	defer s.creds.mu.Unlock()
	now := s.creds.now()
	si := &signIn{SignIn: credential.SignIn{
		ID:        uuid.New(),
		Identity:  identity,
		Persona:   persona,
		Resource:  resource,
		ClientID:  clientID,
		CreatedAt: now,
	}}
	s.signIns = append(s.signIns, si)
	return s.issueLocked(si, now), nil
}

// Renew implements auth.SignInStore.
func (s *SignInStore) Renew(_ context.Context, renewalToken, clientID, resource string) (credential.SignInTokens, error) {
	s.creds.mu.Lock()
	defer s.creds.mu.Unlock()
	now := s.creds.now()

	si, presented := s.findLocked(hash(renewalToken))
	if si == nil || si.ClientID != clientID || !si.live(now) {
		return credential.SignInTokens{}, credential.ErrInvalidRenewal
	}
	if resource != "" && resource != si.Resource {
		return credential.SignInTokens{}, credential.ErrRenewalTarget
	}

	next := len(si.pairs)
	if presented.replacedAt != nil && now.Sub(*presented.replacedAt) > credential.ParallelRenewalWindow {
		since := si.pairs[presented.replacedBy:]
		if slices.ContainsFunc(since, func(p *signInPair) bool { return p.used || p.access.LastUsedAt != nil }) {
			si.end(now)
			return credential.SignInTokens{}, credential.ErrInvalidRenewal
		}
		for _, p := range since {
			p.revokeAccess(now)
			p.replace(now, next)
		}
	}
	presented.used = true
	presented.replace(now, next)
	return s.issueLocked(si, now), nil
}

// Revoke implements auth.SignInStore.
func (s *SignInStore) Revoke(_ context.Context, id uuid.UUID, identity string) error {
	s.creds.mu.Lock()
	defer s.creds.mu.Unlock()
	now := s.creds.now()
	for _, si := range s.signIns {
		if si.ID == id && si.Identity == identity && si.live(now) {
			si.end(now)
		}
	}
	return nil
}

// List implements auth.SignInStore.
func (s *SignInStore) List(_ context.Context, identity string) ([]credential.SignIn, error) {
	s.creds.mu.Lock()
	defer s.creds.mu.Unlock()
	now := s.creds.now()
	var out []credential.SignIn
	for _, si := range slices.Backward(s.signIns) {
		if si.Identity != identity || !si.live(now) {
			continue
		}
		listed := si.SignIn
		for _, p := range si.pairs {
			if at := p.access.LastUsedAt; at != nil && (listed.LastUsedAt == nil || at.After(*listed.LastUsedAt)) {
				listed.LastUsedAt = at
			}
		}
		out = append(out, listed)
	}
	return out, nil
}

func (s *SignInStore) findLocked(renewalHash string) (*signIn, *signInPair) {
	for _, si := range s.signIns {
		for _, p := range si.pairs {
			if p.renewalHash == renewalHash {
				return si, p
			}
		}
	}
	return nil, nil
}

func (s *SignInStore) issueLocked(si *signIn, now time.Time) credential.SignInTokens {
	tokens := credential.SignInTokens{
		AccessToken:         "access-" + uuid.NewString(),
		AccessTokenLifetime: credential.AccessTokenLifetime,
		RenewalToken:        "renewal-" + uuid.NewString(),
	}
	expiresAt := now.Add(credential.AccessTokenLifetime)
	access := &credential.BoundCredential{
		Credential: credential.Credential{
			ID:        uuid.New(),
			Identity:  si.Identity,
			TokenHash: hash(tokens.AccessToken),
			CreatedAt: now,
			Persona:   si.Persona,
			Origin:    credential.OriginSignIn,
		},
		Resource:  si.Resource,
		ExpiresAt: &expiresAt,
	}
	s.creds.creds = append(s.creds.creds, access)
	si.pairs = append(si.pairs, &signInPair{renewalHash: hash(tokens.RenewalToken), access: access})
	si.LastRenewedAt = now
	si.LapsesAt = now.Add(credential.SignInLapse)
	return tokens
}

func (si *signIn) live(now time.Time) bool {
	return !si.ended && now.Before(si.LapsesAt)
}

func (si *signIn) end(now time.Time) {
	si.ended = true
	for _, p := range si.pairs {
		p.revokeAccess(now)
	}
}

func (p *signInPair) revokeAccess(now time.Time) {
	if p.access.RevokedAt == nil {
		p.access.RevokedAt = &now
	}
}

// replace keeps the first replacement: presenting a token again must not
// extend its window.
func (p *signInPair) replace(now time.Time, by int) {
	if p.replacedAt == nil {
		p.replacedAt, p.replacedBy = &now, by
	}
}

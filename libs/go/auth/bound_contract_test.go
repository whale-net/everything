package auth

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rules every BoundCredentialStore and BoundAuthCodeStore must follow,
// run against the in-memory implementations and against Postgres.

const (
	boundTestResource = "https://mcp.example.com/mcp?personas=spec"
	boundTestPersona  = "operator"
)

func testBoundCredentialContract(t *testing.T, store BoundCredentialStore, setExpiry func(id uuid.UUID, at *time.Time) error) {
	ctx := WithPersona(t.Context(), boundTestPersona)

	mint := func(t *testing.T, identity string) (string, BoundCredential) {
		t.Helper()
		raw, cred, err := store.MintBound(ctx, identity, boundTestResource)
		require.NoError(t, err)
		return raw, cred
	}
	only := func(t *testing.T, identity string) BoundCredential {
		t.Helper()
		creds, err := store.List(ctx, identity)
		require.NoError(t, err)
		require.Len(t, creds, 1)
		return creds[0]
	}

	t.Run("mint records the binding and verify returns it", func(t *testing.T) {
		raw, minted := mint(t, "happy")
		assert.NotEmpty(t, raw)
		assert.Equal(t, hashToken(raw), minted.TokenHash)
		assert.Equal(t, "happy", minted.Identity)
		assert.Equal(t, boundTestPersona, minted.Persona)
		assert.Equal(t, boundTestResource, minted.Resource)
		assert.Equal(t, "sign_in", minted.Origin)
		assert.Empty(t, minted.Name)
		assert.Nil(t, minted.ExpiresAt)
		assert.Nil(t, minted.LastUsedAt)

		identity, verified, err := store.Verify(ctx, raw, boundTestResource)
		require.NoError(t, err)
		assert.Equal(t, "happy", identity)
		assert.Equal(t, minted.ID, verified.ID)
		assert.Equal(t, boundTestPersona, verified.Persona)
		assert.NotNil(t, verified.LastUsedAt)
	})

	t.Run("mint refuses an empty resource or persona", func(t *testing.T) {
		_, _, err := store.MintBound(ctx, "refused", "")
		assert.ErrorContains(t, err, "resource")
		_, _, err = store.MintBound(t.Context(), "refused", boundTestResource)
		assert.ErrorContains(t, err, "persona")
		creds, err := store.List(ctx, "refused")
		require.NoError(t, err)
		assert.Empty(t, creds)
	})

	t.Run("a future expiry is accepted", func(t *testing.T) {
		raw, cred := mint(t, "future")
		at := time.Now().Add(time.Hour)
		require.NoError(t, setExpiry(cred.ID, &at))
		_, verified, err := store.Verify(ctx, raw, boundTestResource)
		require.NoError(t, err)
		require.NotNil(t, verified.ExpiresAt)
		assert.WithinDuration(t, at, *verified.ExpiresAt, time.Millisecond)
	})

	refusals := map[string]struct {
		resource string
		prepare  func(t *testing.T, cred BoundCredential)
	}{
		"other filter":   {resource: "https://mcp.example.com/mcp?personas=design"},
		"wider URL":      {resource: "https://mcp.example.com/mcp"},
		"narrower URL":   {resource: boundTestResource + "&mode=readonly"},
		"different case": {resource: "https://mcp.example.com/mcp?personas=SPEC"},
		"no resource":    {resource: ""},
		"revoked": {resource: boundTestResource, prepare: func(t *testing.T, cred BoundCredential) {
			require.NoError(t, store.Revoke(ctx, cred.ID, cred.Identity))
		}},
		"expired": {resource: boundTestResource, prepare: func(t *testing.T, cred BoundCredential) {
			at := time.Now().Add(-time.Minute)
			require.NoError(t, setExpiry(cred.ID, &at))
		}},
	}
	for name, tc := range refusals {
		t.Run("refused: "+name, func(t *testing.T) {
			raw, cred := mint(t, "refusal "+name)
			if tc.prepare != nil {
				tc.prepare(t, cred)
			}
			identity, got, err := store.Verify(ctx, raw, tc.resource)
			assert.Equal(t, ErrInvalidCredential, err, "every refusal must be the same error")
			assert.Empty(t, identity)
			assert.Zero(t, got)
			assert.Nil(t, only(t, cred.Identity).LastUsedAt, "a refused token must not be stamped as used")
		})
	}
	t.Run("refused: unknown token", func(t *testing.T) {
		_, _, err := store.Verify(ctx, "never issued", boundTestResource)
		assert.Equal(t, ErrInvalidCredential, err)
	})

	t.Run("only the owner can revoke", func(t *testing.T) {
		raw, cred := mint(t, "owner")
		require.NoError(t, store.Revoke(ctx, cred.ID, "someone else"))
		require.NoError(t, store.Revoke(ctx, uuid.New(), "owner"))
		_, _, err := store.Verify(ctx, raw, boundTestResource)
		require.NoError(t, err)

		require.NoError(t, store.Revoke(ctx, cred.ID, "owner"))
		first := only(t, "owner").RevokedAt
		require.NotNil(t, first)
		require.NoError(t, store.Revoke(ctx, cred.ID, "owner"))
		assert.Equal(t, first, only(t, "owner").RevokedAt, "revoking again must not move the time")
	})

	t.Run("list is newest first and per identity", func(t *testing.T) {
		_, older := mint(t, "lister")
		_, newer := mint(t, "lister")
		mint(t, "not the lister")
		creds, err := store.List(ctx, "lister")
		require.NoError(t, err)
		require.Len(t, creds, 2)
		assert.Equal(t, []uuid.UUID{newer.ID, older.ID}, []uuid.UUID{creds[0].ID, creds[1].ID})
	})
}

func boundTestCode(raw string) BoundAuthCode {
	return BoundAuthCode{
		AuthCode: AuthCode{
			Code:                hashToken(raw),
			ClientID:            "client-1",
			RedirectURI:         "https://client.example.com/callback",
			Identity:            "person-1",
			CodeChallenge:       "challenge",
			CodeChallengeMethod: "S256",
			ExpiresAt:           time.Now().Add(time.Minute).Truncate(time.Millisecond),
			Persona:             boundTestPersona,
		},
		Resource: boundTestResource,
	}
}

func testBoundAuthCodeContract(t *testing.T, store BoundAuthCodeStore) {
	ctx := t.Context()

	t.Run("round trips once", func(t *testing.T) {
		want := boundTestCode("once")
		require.NoError(t, store.Save(ctx, want))
		got, err := store.Consume(ctx, "once")
		require.NoError(t, err)
		assert.True(t, want.ExpiresAt.Equal(got.ExpiresAt))
		got.ExpiresAt = want.ExpiresAt
		assert.Equal(t, want, got)

		_, err = store.Consume(ctx, "once")
		assert.ErrorIs(t, err, ErrAuthCodeNotFound)
	})

	t.Run("no persona", func(t *testing.T) {
		code := boundTestCode("no persona")
		code.Persona = ""
		require.NoError(t, store.Save(ctx, code))
		got, err := store.Consume(ctx, "no persona")
		require.NoError(t, err)
		assert.Empty(t, got.Persona)
	})

	t.Run("one of many concurrent redemptions wins", func(t *testing.T) {
		require.NoError(t, store.Save(ctx, boundTestCode("raced")))
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				if _, err := store.Consume(ctx, "raced"); err == nil {
					wins.Add(1)
				} else {
					assert.ErrorIs(t, err, ErrAuthCodeNotFound)
				}
			})
		}
		wg.Wait()
		assert.EqualValues(t, 1, wins.Load())
	})

	t.Run("expired and unknown codes are not found", func(t *testing.T) {
		code := boundTestCode("late")
		code.ExpiresAt = time.Now().Add(-time.Second)
		require.NoError(t, store.Save(ctx, code))
		_, err := store.Consume(ctx, "late")
		assert.ErrorIs(t, err, ErrAuthCodeNotFound)
		_, err = store.Consume(ctx, "never issued")
		assert.ErrorIs(t, err, ErrAuthCodeNotFound)
	})

	t.Run("a code with no resource is refused", func(t *testing.T) {
		code := boundTestCode("unbound")
		code.Resource = ""
		require.Error(t, store.Save(ctx, code))
		_, err := store.Consume(ctx, "unbound")
		assert.ErrorIs(t, err, ErrAuthCodeNotFound)
	})
}

package auth

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rules a hand-made bound credential must follow, run against the authtest
// fake and against Postgres. The store reads its own clock, so "29 days in" and
// "30 days in" are expressed as the expiry that remains at that moment: one
// day left, or already past.

const handMadeTestLifetime = 30 * 24 * time.Hour

func testHandMadeCredentialContract(t *testing.T, store BoundCredentialStore, setExpiry func(id uuid.UUID, at *time.Time) error) {
	ctx := WithPersona(t.Context(), boundTestPersona)

	mintNamed := func(t *testing.T, identity, name string) (string, BoundCredential, error) {
		t.Helper()
		return store.MintHandMade(ctx, identity, boundTestResource, name, OriginSelfServe, time.Now().Add(handMadeTestLifetime))
	}
	mustMintNamed := func(t *testing.T, identity, name string) BoundCredential {
		t.Helper()
		_, cred, err := mintNamed(t, identity, name)
		require.NoError(t, err)
		return cred
	}
	list := func(t *testing.T, identity string) []BoundCredential {
		t.Helper()
		creds, err := store.List(ctx, identity)
		require.NoError(t, err)
		return creds
	}

	t.Run("mint records the binding, origin and expiry", func(t *testing.T) {
		expiresAt := time.Now().Add(handMadeTestLifetime)
		raw, cred, err := store.MintHandMade(ctx, "hand-fields", boundTestResource, "laptop", OriginSelfServe, expiresAt)
		require.NoError(t, err)
		assert.Equal(t, hashToken(raw), cred.TokenHash)
		assert.Equal(t, boundTestResource, cred.Resource)
		assert.Equal(t, boundTestPersona, cred.Persona)
		assert.Equal(t, OriginSelfServe, cred.Origin)
		assert.Equal(t, "laptop", cred.Name)
		require.NotNil(t, cred.ExpiresAt)
		assert.WithinDuration(t, expiresAt, *cred.ExpiresAt, time.Millisecond)
	})

	t.Run("works at 29 days and is refused at 30", func(t *testing.T) {
		raw, cred, err := store.MintHandMade(ctx, "boundary", boundTestResource, "", OriginSelfServe, time.Now().Add(handMadeTestLifetime))
		require.NoError(t, err)

		// 29 days in: one day of the 30-day life remains.
		oneDayLeft := time.Now().Add(24 * time.Hour)
		require.NoError(t, setExpiry(cred.ID, &oneDayLeft))
		identity, _, err := store.Verify(ctx, raw, boundTestResource)
		require.NoError(t, err)
		assert.Equal(t, "boundary", identity)

		// 30 days in: the life is over.
		over := time.Now().Add(-time.Second)
		require.NoError(t, setExpiry(cred.ID, &over))
		identity, got, err := store.Verify(ctx, raw, boundTestResource)
		assert.Equal(t, ErrInvalidCredential, err)
		assert.Empty(t, identity)
		assert.Zero(t, got)
	})

	t.Run("refuses a missing expiry, persona or resource, and an unknown origin", func(t *testing.T) {
		before := list(t, "refused-hand")
		future := time.Now().Add(time.Hour)
		_, _, err := store.MintHandMade(ctx, "refused-hand", boundTestResource, "", OriginSelfServe, time.Time{})
		assert.ErrorContains(t, err, "expiry")
		_, _, err = store.MintHandMade(t.Context(), "refused-hand", boundTestResource, "", OriginSelfServe, future)
		assert.ErrorContains(t, err, "persona")
		_, _, err = store.MintHandMade(ctx, "refused-hand", "", "", OriginSelfServe, future)
		assert.ErrorContains(t, err, "resource")
		_, _, err = store.MintHandMade(ctx, "refused-hand", boundTestResource, "", "sign_in", future)
		assert.ErrorContains(t, err, "origin")
		assert.Equal(t, before, list(t, "refused-hand"), "a refused mint must store nothing")
	})

	t.Run("name is reusable after its holder expires", func(t *testing.T) {
		old := mustMintNamed(t, "reuse-expired", "ci")
		past := time.Now().Add(-time.Second)
		require.NoError(t, setExpiry(old.ID, &past))

		raw, fresh, err := mintNamed(t, "reuse-expired", "ci")
		require.NoError(t, err)
		assert.NotEqual(t, old.ID, fresh.ID)
		_, _, err = store.Verify(ctx, raw, boundTestResource)
		require.NoError(t, err)

		creds := list(t, "reuse-expired")
		require.Len(t, creds, 2)
		live := 0
		for _, c := range creds {
			if c.RevokedAt == nil {
				live++
			}
		}
		assert.Equal(t, 1, live, "the expired holder is closed in the same mint, leaving one live credential")
	})

	t.Run("name is reusable after revocation", func(t *testing.T) {
		old := mustMintNamed(t, "reuse-revoked", "deploy")
		require.NoError(t, store.Revoke(ctx, old.ID, "reuse-revoked"))
		_, _, err := mintNamed(t, "reuse-revoked", "deploy")
		require.NoError(t, err)
	})

	t.Run("name is not reusable while its holder is live", func(t *testing.T) {
		mustMintNamed(t, "live-name", "ops")
		before := list(t, "live-name")
		_, _, err := mintNamed(t, "live-name", "ops")
		assert.ErrorIs(t, err, ErrCredentialNameTaken)
		assert.Equal(t, before, list(t, "live-name"), "a refused name must store nothing")
	})

	t.Run("another identity may use the same name", func(t *testing.T) {
		mustMintNamed(t, "owner-one", "shared-name")
		_, cred, err := mintNamed(t, "owner-two", "shared-name")
		require.NoError(t, err)
		assert.Equal(t, "owner-two", cred.Identity)
	})

	t.Run("two simultaneous creations of one name give one credential", func(t *testing.T) {
		const racers = 2
		var (
			wg    sync.WaitGroup
			mu    sync.Mutex
			wins  int
			taken int
		)
		start := make(chan struct{})
		for range racers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, _, err := mintNamed(t, "racers", "same")
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					wins++
				case errors.Is(err, ErrCredentialNameTaken):
					taken++
				default:
					assert.NoError(t, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		assert.Equal(t, 1, wins)
		assert.Equal(t, racers-1, taken)
		assert.Len(t, list(t, "racers"), 1)
	})

	t.Run("unnamed hand-made credentials never collide", func(t *testing.T) {
		_, _, err := store.MintHandMade(ctx, "unnamed-hand", boundTestResource, "", OriginSelfServe, time.Now().Add(time.Hour))
		require.NoError(t, err)
		_, _, err = store.MintHandMade(ctx, "unnamed-hand", boundTestResource, "", OriginSelfServe, time.Now().Add(time.Hour))
		require.NoError(t, err)
		assert.Len(t, list(t, "unnamed-hand"), 2)
	})
}

// testHandMadeTokenAsRenewal presents a hand-made access token as a renewal
// token. Only SignInStore.Renew reads renewal tokens; it must refuse, issue
// nothing, and leave the credential table as it was.
func testHandMadeTokenAsRenewal(t *testing.T, h signInHarness) {
	ctx := WithPersona(t.Context(), signInTestPersona)
	raw, _, err := h.bound.MintHandMade(ctx, "hand-as-renewal", signInTestResource, "", OriginSelfServe, time.Now().Add(handMadeTestLifetime))
	require.NoError(t, err)
	before, err := h.bound.List(t.Context(), "hand-as-renewal")
	require.NoError(t, err)

	tokens, err := h.signIns.Renew(t.Context(), raw, signInTestClient, "")
	assert.ErrorIs(t, err, ErrInvalidRenewal)
	assert.Empty(t, tokens.AccessToken)
	assert.Empty(t, tokens.RenewalToken)

	after, err := h.bound.List(t.Context(), "hand-as-renewal")
	require.NoError(t, err)
	assert.Equal(t, before, after, "a refused renewal must issue and change nothing")
	signIns, err := h.signIns.List(t.Context(), "hand-as-renewal")
	require.NoError(t, err)
	assert.Empty(t, signIns, "no sign-in is opened by a refused renewal")
}

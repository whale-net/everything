package auth

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rules every SignInStore must follow, run against the authtest fake and
// against Postgres.

const (
	signInTestResource = "https://mcp.example.com/mcp?personas=spec"
	signInTestClient   = "client-1"
	signInTestPersona  = "operator"

	// signInLate is just past the window in which a replaced renewal token
	// still renews unconditionally.
	signInLate = ParallelRenewalWindow + time.Second
)

type signInHarness struct {
	signIns SignInStore
	bound   BoundCredentialStore // verifies the access tokens of signIns
	unbound CredentialStore      // what a server without URL binding uses

	// advance moves the time for signIns and bound.
	advance func(t *testing.T, d time.Duration)
}

func (h signInHarness) start(t *testing.T, identity string) SignInTokens {
	t.Helper()
	tokens, err := h.signIns.Start(WithPersona(t.Context(), signInTestPersona), identity, signInTestResource, signInTestClient)
	require.NoError(t, err)
	return tokens
}

func (h signInHarness) tryRenew(t *testing.T, tokens SignInTokens) (SignInTokens, error) {
	return h.signIns.Renew(t.Context(), tokens.RenewalToken, signInTestClient, "")
}

func (h signInHarness) renew(t *testing.T, tokens SignInTokens) SignInTokens {
	t.Helper()
	next, err := h.tryRenew(t, tokens)
	require.NoError(t, err)
	return next
}

// use presents the access token, which must be accepted. This counts as use.
func (h signInHarness) use(t *testing.T, tokens SignInTokens) BoundCredential {
	t.Helper()
	_, cred, err := h.bound.Verify(t.Context(), tokens.AccessToken, signInTestResource)
	require.NoError(t, err)
	return cred
}

func (h signInHarness) assertAccessRefused(t *testing.T, tokens ...SignInTokens) {
	t.Helper()
	for i, pair := range tokens {
		_, _, err := h.bound.Verify(t.Context(), pair.AccessToken, signInTestResource)
		assert.Equal(t, ErrInvalidCredential, err, "access token of pair %d", i)
	}
}

// assertEnded checks that every token of every given pair is refused.
func (h signInHarness) assertEnded(t *testing.T, tokens ...SignInTokens) {
	t.Helper()
	h.assertAccessRefused(t, tokens...)
	for i, pair := range tokens {
		got, err := h.tryRenew(t, pair)
		assert.Equal(t, ErrInvalidRenewal, err, "renewal token of pair %d", i)
		assert.Zero(t, got)
	}
}

// assertReuseEnds presents old's renewal token late, which must end the sign-in
// and refuse old and every other given pair.
func (h signInHarness) assertReuseEnds(t *testing.T, old SignInTokens, others ...SignInTokens) {
	t.Helper()
	got, err := h.tryRenew(t, old)
	require.Equal(t, ErrInvalidRenewal, err)
	assert.Zero(t, got)
	h.assertEnded(t, append([]SignInTokens{old}, others...)...)
}

func (h signInHarness) list(t *testing.T, identity string) []SignIn {
	t.Helper()
	signIns, err := h.signIns.List(t.Context(), identity)
	require.NoError(t, err)
	return signIns
}

func (h signInHarness) only(t *testing.T, identity string) SignIn {
	t.Helper()
	signIns := h.list(t, identity)
	require.Len(t, signIns, 1)
	return signIns[0]
}

func testSignInContract(t *testing.T, h signInHarness) {
	t.Run("start issues a working pair", func(t *testing.T) {
		tokens := h.start(t, "starter")
		assert.NotEmpty(t, tokens.AccessToken)
		assert.NotEmpty(t, tokens.RenewalToken)
		assert.NotEqual(t, tokens.AccessToken, tokens.RenewalToken)
		assert.Equal(t, time.Hour, tokens.AccessTokenLifetime)
		assert.Nil(t, h.only(t, "starter").LastUsedAt)

		cred := h.use(t, tokens)
		assert.Equal(t, "starter", cred.Identity)
		assert.Equal(t, signInTestPersona, cred.Persona)
		assert.Equal(t, signInTestResource, cred.Resource)
		assert.Equal(t, OriginSignIn, cred.Origin)
		require.NotNil(t, cred.ExpiresAt)
		assert.WithinDuration(t, cred.CreatedAt.Add(time.Hour), *cred.ExpiresAt, time.Millisecond)

		got := h.only(t, "starter")
		assert.NotZero(t, got.ID)
		assert.Equal(t, "starter", got.Identity)
		assert.Equal(t, signInTestPersona, got.Persona)
		assert.Equal(t, signInTestResource, got.Resource)
		assert.Equal(t, signInTestClient, got.ClientID)
		assert.True(t, got.CreatedAt.Equal(got.LastRenewedAt))
		assert.NotNil(t, got.LastUsedAt)
		assert.True(t, got.LapsesAt.Equal(got.LastRenewedAt.Add(30*24*time.Hour)))
	})

	t.Run("start refuses a missing resource, client or persona", func(t *testing.T) {
		ctx := WithPersona(t.Context(), signInTestPersona)
		_, err := h.signIns.Start(ctx, "incomplete", "", signInTestClient)
		assert.ErrorContains(t, err, "resource")
		_, err = h.signIns.Start(ctx, "incomplete", signInTestResource, "")
		assert.ErrorContains(t, err, "client")
		_, err = h.signIns.Start(t.Context(), "incomplete", signInTestResource, signInTestClient)
		assert.ErrorContains(t, err, "persona")
		assert.Empty(t, h.list(t, "incomplete"))
	})

	t.Run("renewal keeps the identity, persona and URL", func(t *testing.T) {
		first := h.start(t, "renewer")
		before := h.only(t, "renewer")
		h.advance(t, time.Minute)

		// The persona is the sign-in's, not the renewing request's.
		second, err := h.signIns.Renew(WithPersona(t.Context(), "admin"), first.RenewalToken, signInTestClient, signInTestResource)
		require.NoError(t, err)
		assert.NotEqual(t, first.AccessToken, second.AccessToken)
		assert.NotEqual(t, first.RenewalToken, second.RenewalToken)
		assert.Equal(t, time.Hour, second.AccessTokenLifetime)
		cred := h.use(t, second)
		assert.Equal(t, "renewer", cred.Identity)
		assert.Equal(t, signInTestPersona, cred.Persona)
		assert.Equal(t, signInTestResource, cred.Resource)

		h.renew(t, second)
		after := h.only(t, "renewer")
		assert.Equal(t, before.ID, after.ID, "a renewed sign-in stays one row")
		assert.True(t, after.LastRenewedAt.After(after.CreatedAt))
	})

	t.Run("an access token works for one hour", func(t *testing.T) {
		first := h.start(t, "hour")
		h.advance(t, 59*time.Minute)
		second := h.renew(t, first)
		h.use(t, first) // renewal leaves the older access token alone
		h.advance(t, 2*time.Minute)
		h.assertAccessRefused(t, first)
		h.use(t, second)

		// Renewing after the access token expired works too.
		h.advance(t, 2*time.Hour)
		h.assertAccessRefused(t, second)
		h.use(t, h.renew(t, second))
	})

	t.Run("late reuse once the new access token was used ends only that sign-in", func(t *testing.T) {
		other := h.start(t, "late access")
		byHand, _, err := h.bound.MintBound(WithPersona(t.Context(), signInTestPersona), "late access", signInTestResource)
		require.NoError(t, err)
		r0 := h.start(t, "late access")
		r1 := h.renew(t, r0)
		h.use(t, r1)
		h.advance(t, signInLate)

		h.assertReuseEnds(t, r0, r1)
		_, _, err = h.bound.Verify(t.Context(), byHand, signInTestResource)
		assert.NoError(t, err, "a credential made by hand must survive")
		h.use(t, other)
		h.renew(t, other)
		h.only(t, "late access")
	})

	t.Run("late reuse once the new renewal token was used ends the sign-in", func(t *testing.T) {
		r0 := h.start(t, "late renewal")
		r1 := h.renew(t, r0)
		r2 := h.renew(t, r1)
		h.advance(t, signInLate)

		h.assertReuseEnds(t, r0, r1, r2)
		assert.Empty(t, h.list(t, "late renewal"))
	})

	t.Run("late reuse with nothing used since issues a new pair", func(t *testing.T) {
		r0 := h.start(t, "lost answer")
		h.use(t, r0) // use before the replacement does not count
		r1 := h.renew(t, r0)
		h.advance(t, signInLate)
		r2 := h.renew(t, r0)
		h.assertAccessRefused(t, r1)
		h.only(t, "lost answer")

		// Again, before the second answer was used either.
		h.advance(t, signInLate)
		r3 := h.renew(t, r0)
		h.assertAccessRefused(t, r1, r2)
		h.use(t, r3)

		// And once more, after it was.
		h.advance(t, signInLate)
		h.assertReuseEnds(t, r0, r1, r2, r3)
	})

	t.Run("a superseded renewal token renews within its window", func(t *testing.T) {
		r0 := h.start(t, "superseded early")
		r1 := h.renew(t, r0)
		h.advance(t, signInLate)
		r2 := h.renew(t, r0)
		h.use(t, r2)
		h.advance(t, ParallelRenewalWindow-time.Second)
		again := h.renew(t, r1)
		h.use(t, again)
		h.use(t, r2)

		// That did not make it current: its window is not extended.
		h.advance(t, 2*time.Second)
		h.assertReuseEnds(t, r1, r0, r2, again)
	})

	t.Run("a superseded renewal token presented late ends a used sign-in", func(t *testing.T) {
		r0 := h.start(t, "superseded late")
		r1 := h.renew(t, r0)
		h.advance(t, signInLate)
		r2 := h.renew(t, r0)
		h.use(t, r2)
		h.advance(t, signInLate)
		h.assertReuseEnds(t, r1, r0, r2)
	})

	t.Run("a superseded renewal token presented late renews an unused sign-in", func(t *testing.T) {
		r0 := h.start(t, "superseded unused")
		r1 := h.renew(t, r0)
		h.advance(t, signInLate)
		r2 := h.renew(t, r0)
		h.advance(t, signInLate)
		r3 := h.renew(t, r1)
		h.assertAccessRefused(t, r1, r2)
		h.use(t, r3)
	})

	t.Run("a replaced token renews for 60 seconds, even if its replacement was used", func(t *testing.T) {
		r0 := h.start(t, "parallel")
		r1 := h.renew(t, r0)
		h.use(t, r1)
		r2 := h.renew(t, r1)
		h.advance(t, 59*time.Second)
		late := h.renew(t, r0)
		for _, pair := range []SignInTokens{r1, r2, late} {
			h.use(t, pair)
		}
		h.renew(t, r2)
		h.renew(t, late)

		// Renewing with it again did not extend the 60 seconds.
		h.advance(t, 2*time.Second)
		h.assertReuseEnds(t, r0, r1, r2, late)
	})

	t.Run("two presentations of a current token at the same moment both renew", func(t *testing.T) {
		current := h.start(t, "simultaneous")
		for range 20 {
			results := renewTogether(t, h, current, 2)
			for _, r := range results {
				require.NoError(t, r.err)
				h.use(t, r.tokens)
			}
			require.NotEqual(t, results[0].tokens, results[1].tokens)
			h.renew(t, results[1].tokens)
			current = h.renew(t, results[0].tokens)
		}
		h.only(t, "simultaneous")
	})

	t.Run("an unknown token is refused", func(t *testing.T) {
		tokens := h.start(t, "unknown")
		for _, raw := range []string{"", "never issued", tokens.AccessToken} {
			_, err := h.signIns.Renew(t.Context(), raw, signInTestClient, "")
			assert.Equal(t, ErrInvalidRenewal, err)
		}
		h.use(t, tokens)
	})

	t.Run("another client is refused without ending the sign-in", func(t *testing.T) {
		r0 := h.start(t, "other client")
		wrong := func(raw, resource string) {
			t.Helper()
			for _, client := range []string{"client-2", ""} {
				got, err := h.signIns.Renew(t.Context(), raw, client, resource)
				assert.Equal(t, ErrInvalidRenewal, err)
				assert.Zero(t, got)
			}
		}
		wrong(r0.RenewalToken, "")
		wrong(r0.RenewalToken, "https://mcp.example.com/mcp")
		r1 := h.renew(t, r0)
		h.use(t, r1)

		// From the right client this would now end the sign-in.
		h.advance(t, signInLate)
		wrong(r0.RenewalToken, "")
		h.use(t, r1)
		h.renew(t, r1)
	})

	t.Run("another URL is refused without changing anything", func(t *testing.T) {
		r0 := h.start(t, "other URL")
		before := h.only(t, "other URL")
		wrong := func(raw string) {
			t.Helper()
			for _, resource := range []string{"https://mcp.example.com/mcp", signInTestResource + "&mode=readonly"} {
				got, err := h.signIns.Renew(t.Context(), raw, signInTestClient, resource)
				assert.Equal(t, ErrRenewalTarget, err)
				assert.Zero(t, got)
			}
		}
		wrong(r0.RenewalToken)
		assert.Equal(t, before, h.only(t, "other URL"))

		r1 := h.renew(t, r0)
		h.use(t, r1)

		// With the right URL this would now end the sign-in.
		h.advance(t, signInLate)
		wrong(r0.RenewalToken)
		h.use(t, r1)
		h.renew(t, r1)
	})

	t.Run("a sign-in lapses 30 days after its last renewal", func(t *testing.T) {
		const day = 24 * time.Hour
		r0 := h.start(t, "lapse")
		h.advance(t, 29*day)
		r1 := h.renew(t, r0)
		h.advance(t, 29*day)
		r2 := h.renew(t, r1)
		h.only(t, "lapse")
		h.advance(t, 30*day+time.Second)
		assert.Empty(t, h.list(t, "lapse"))
		// The current token first: presenting an old one late could end it.
		h.assertEnded(t, r2, r1, r0)
	})

	t.Run("only the owner can revoke", func(t *testing.T) {
		r0 := h.start(t, "revoker")
		id := h.only(t, "revoker").ID
		r1 := h.renew(t, r0)
		require.NoError(t, h.signIns.Revoke(t.Context(), id, "someone else"))
		require.NoError(t, h.signIns.Revoke(t.Context(), uuid.New(), "revoker"))
		h.use(t, r0)
		h.use(t, r1)
		r2 := h.renew(t, r1)

		other := h.start(t, "revoker")
		require.NoError(t, h.signIns.Revoke(t.Context(), id, "revoker"))
		// r0 and r1 are still within the window that would renew them.
		h.assertEnded(t, r0, r1, r2)
		assert.NotEqual(t, id, h.only(t, "revoker").ID)
		h.use(t, other)
		h.renew(t, other)
		require.NoError(t, h.signIns.Revoke(t.Context(), id, "revoker"), "revoking again is a no-op")
	})

	t.Run("a renewal token is not a bearer token", func(t *testing.T) {
		r0 := h.start(t, "bearer")
		r1 := h.renew(t, r0) // r0's is replaced, r1's is current
		for _, raw := range []string{r0.RenewalToken, r1.RenewalToken} {
			_, _, err := h.bound.Verify(t.Context(), raw, signInTestResource)
			assert.Equal(t, ErrInvalidCredential, err)
			_, _, err = h.unbound.Verify(t.Context(), raw)
			assert.Equal(t, ErrInvalidCredential, err)
		}
		// Nor does a server without URL binding accept a bound access token.
		_, _, err := h.unbound.Verify(t.Context(), r1.AccessToken)
		assert.Equal(t, ErrInvalidCredential, err)
	})

	t.Run("list is newest first and per identity", func(t *testing.T) {
		h.start(t, "lister")
		older := h.only(t, "lister")
		h.advance(t, time.Second)
		h.start(t, "lister")
		h.start(t, "not the lister")
		got := h.list(t, "lister")
		require.Len(t, got, 2)
		assert.Equal(t, older.ID, got[1].ID)
	})
}

type renewResult struct {
	tokens SignInTokens
	err    error
}

// renewTogether presents one renewal token from n goroutines at once.
func renewTogether(t *testing.T, h signInHarness, tokens SignInTokens, n int) []renewResult {
	t.Helper()
	results := make([]renewResult, n)
	ready := make(chan struct{})
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			<-ready
			results[i].tokens, results[i].err = h.tryRenew(t, tokens)
		})
	}
	close(ready)
	wg.Wait()
	return results
}

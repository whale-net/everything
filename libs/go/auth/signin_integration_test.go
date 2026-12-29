//go:build integration

// Runs only as //libs/go/auth:auth_integration_test (needs Docker); see
// credential_integration_test.go.
package auth

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
)

// signInSchema is what README.md's schema contract adds to boundSchema.
const signInSchema = `
	CREATE TABLE mcp_sign_in (
		id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
		identity        TEXT        NOT NULL,
		persona         TEXT        NOT NULL CHECK (persona <> ''),
		resource        TEXT        NOT NULL CHECK (resource <> ''),
		client_id       TEXT        NOT NULL CHECK (client_id <> ''),
		created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		last_renewed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		ended_at        TIMESTAMPTZ,
		end_reason      TEXT        CHECK (end_reason IN ('revoked', 'reused')),
		CHECK ((ended_at IS NULL) = (end_reason IS NULL))
	);
	ALTER TABLE mcp_bound_credential
		ADD COLUMN sign_in_id UUID REFERENCES mcp_sign_in(id),
		ADD CONSTRAINT mcp_bound_credential_sign_in_expires
			CHECK (sign_in_id IS NULL OR expires_at IS NOT NULL);
	CREATE TABLE mcp_renewal_token (
		token_hash    TEXT        PRIMARY KEY,
		sign_in_id    UUID        NOT NULL REFERENCES mcp_sign_in(id),
		seq           BIGINT      NOT NULL CHECK (seq > 0),
		credential_id UUID        NOT NULL UNIQUE REFERENCES mcp_bound_credential(id),
		used_at       TIMESTAMPTZ,
		replaced_at   TIMESTAMPTZ,
		replaced_by   BIGINT      CHECK (replaced_by > seq),
		UNIQUE (sign_in_id, seq),
		CHECK ((replaced_at IS NULL) = (replaced_by IS NULL)),
		CHECK (used_at IS NULL OR replaced_at IS NOT NULL)
	);
`

// pgSignIns is a signInHarness on a real database, with control over its row
// locks.
type pgSignIns struct {
	signInHarness
	db *dbtest.Postgres
}

func newPgSignIns(t *testing.T) pgSignIns {
	t.Helper()
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: genericCredentialSchema + boundSchema + signInSchema})
	signIns, err := NewPostgresSignInStore(ctx, SignInStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	bound, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	unbound, err := NewCredentialStore(ctx, StoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	return pgSignIns{db: db, signInHarness: signInHarness{
		signIns: signIns,
		bound:   bound,
		unbound: unbound,
		// The store reads the database's clock, so move the past instead.
		advance: func(t *testing.T, d time.Duration) {
			t.Helper()
			for table, columns := range map[string][]string{
				"mcp_sign_in":          {"created_at", "last_renewed_at", "ended_at"},
				"mcp_renewal_token":    {"used_at", "replaced_at"},
				"mcp_bound_credential": {"created_at", "last_used_at", "expires_at", "revoked_at"},
			} {
				for _, column := range columns {
					_, err := db.Pool.Exec(t.Context(), fmt.Sprintf("UPDATE %s SET %[2]s = %[2]s - $1::interval", table, column), d)
					require.NoError(t, err)
				}
			}
		},
	}}
}

const (
	lockSignIn = "SELECT 1 FROM mcp_sign_in WHERE id = (SELECT sign_in_id FROM mcp_renewal_token WHERE token_hash = $1) FOR UPDATE"
	lockAccess = "SELECT 1 FROM mcp_bound_credential WHERE token_hash = $1 FOR UPDATE"
)

// hold takes the row lock of query, which names a raw token's row, until
// release is called.
func (p pgSignIns) hold(t *testing.T, query, rawToken string) (release func()) {
	t.Helper()
	tx, err := p.db.Pool.Begin(t.Context())
	require.NoError(t, err)
	release = sync.OnceFunc(func() { _ = tx.Rollback(context.Background()) })
	t.Cleanup(release)
	tag, err := tx.Exec(t.Context(), query, hashToken(rawToken))
	require.NoError(t, err)
	require.EqualValues(t, 1, tag.RowsAffected())
	return release
}

// inOrder runs calls so that each is waiting for the lock of query before the
// next one starts, then lets go. Postgres grants a row lock in queue order, so
// they are decided in the order given.
func (p pgSignIns) inOrder(t *testing.T, query, rawToken string, calls ...func()) {
	t.Helper()
	release := p.hold(t, query, rawToken)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer release()
	for i, call := range calls {
		wg.Go(call)
		p.awaitBlocked(t, i+1)
	}
}

// awaitBlocked waits until exactly n connections are waiting for a lock.
func (p pgSignIns) awaitBlocked(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		var blocked int
		require.NoError(t, p.db.Pool.QueryRow(t.Context(),
			"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&blocked))
		if blocked == n {
			return
		}
		require.True(t, time.Now().Before(deadline), "%d connections wait for a lock, want %d", blocked, n)
		time.Sleep(2 * time.Millisecond)
	}
}

// snapshot returns every stored row, to show that a call changed nothing.
func (p pgSignIns) snapshot(t *testing.T) string {
	t.Helper()
	var all string
	for _, table := range []string{"mcp_sign_in", "mcp_renewal_token", "mcp_bound_credential", "mcp_credential"} {
		var rows string
		require.NoError(t, p.db.Pool.QueryRow(t.Context(),
			fmt.Sprintf("SELECT COALESCE(string_agg(t::text, E'\\n' ORDER BY t::text), '') FROM %s t", table)).Scan(&rows))
		all += table + "\n" + rows + "\n"
	}
	return all
}

func (p pgSignIns) accepted(t *testing.T, tokens SignInTokens) bool {
	t.Helper()
	_, _, err := p.bound.Verify(t.Context(), tokens.AccessToken, signInTestResource)
	if err != nil {
		assert.Equal(t, ErrInvalidCredential, err)
	}
	return err == nil
}

func TestPostgresSignInStore_Contract(t *testing.T) {
	testSignInContract(t, newPgSignIns(t).signInHarness)
}

func TestPostgresSignInStore_PreflightNamesTheTable(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: boundSchema})
	_, err := NewPostgresSignInStore(ctx, SignInStoreConfig{Pool: db.Pool})
	assert.ErrorContains(t, err, `"mcp_sign_in"`)

	_, err = db.Pool.Exec(ctx, signInSchema)
	require.NoError(t, err)
	_, err = NewPostgresSignInStore(ctx, SignInStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	_, err = NewPostgresSignInStore(ctx, SignInStoreConfig{Pool: db.Pool, RenewalTokenTableName: "x; DROP TABLE y"})
	assert.ErrorContains(t, err, "identifier")
	_, err = db.Pool.Exec(ctx, "ALTER TABLE mcp_bound_credential DROP COLUMN sign_in_id")
	require.NoError(t, err)
	_, err = NewPostgresSignInStore(ctx, SignInStoreConfig{Pool: db.Pool})
	assert.ErrorContains(t, err, `"mcp_bound_credential"`)
}

func TestPostgresSignInStore_StoresOnlyHashes(t *testing.T) {
	p := newPgSignIns(t)
	r0 := p.start(t, "hashed")
	r1 := p.renew(t, r0)

	stored := p.snapshot(t)
	for _, pair := range []SignInTokens{r0, r1} {
		for _, raw := range []string{pair.AccessToken, pair.RenewalToken} {
			assert.NotContains(t, stored, raw)
			assert.Contains(t, stored, hashToken(raw))
		}
		// A server accepts any live row of these tables as a bearer token.
		var bearers int
		require.NoError(t, p.db.Pool.QueryRow(t.Context(), `
			SELECT (SELECT count(*) FROM mcp_bound_credential WHERE token_hash = $1)
			     + (SELECT count(*) FROM mcp_credential WHERE token_hash = $1)
		`, hashToken(pair.RenewalToken)).Scan(&bearers))
		assert.Zero(t, bearers, "a renewal token must not be stored as a credential")
	}
}

func TestPostgresSignInStore_RefusalsChangeNothing(t *testing.T) {
	p := newPgSignIns(t)
	r0 := p.start(t, "refused")
	r1 := p.renew(t, r0)
	p.use(t, r1)
	p.advance(t, signInLate) // r0 would now end the sign-in

	unchanged := func(name string, want error, raw, client, resource string) {
		t.Helper()
		before := p.snapshot(t)
		_, err := p.signIns.Renew(t.Context(), raw, client, resource)
		assert.Equal(t, want, err, name)
		assert.Equal(t, before, p.snapshot(t), name)
	}
	unchanged("unknown", ErrInvalidRenewal, "never issued", signInTestClient, "")
	for _, raw := range []string{r0.RenewalToken, r1.RenewalToken} {
		unchanged("other client", ErrInvalidRenewal, raw, "client-2", "")
		unchanged("other URL", ErrRenewalTarget, raw, signInTestClient, "https://mcp.example.com/mcp")
	}

	p.advance(t, SignInLapse)
	unchanged("lapsed", ErrInvalidRenewal, r1.RenewalToken, signInTestClient, "")

	ended := p.start(t, "ended")
	require.NoError(t, p.signIns.Revoke(t.Context(), p.only(t, "ended").ID, "ended"))
	unchanged("ended", ErrInvalidRenewal, ended.RenewalToken, signInTestClient, "")
}

func TestPostgresSignInStore_CurrentTokenPresentedTwiceAtOnce(t *testing.T) {
	p := newPgSignIns(t)
	for range 20 {
		current := p.start(t, "at once")
		var got [2]renewResult
		renew := func(i int) func() {
			return func() { got[i].tokens, got[i].err = p.tryRenew(t, current) }
		}
		p.inOrder(t, lockSignIn, current.RenewalToken, renew(0), renew(1))
		for _, r := range got {
			require.NoError(t, r.err)
			p.use(t, r.tokens)
			p.renew(t, r.tokens)
		}
	}
	assert.Len(t, p.list(t, "at once"), 20)
}

func TestPostgresSignInStore_ConcurrentLateRetries(t *testing.T) {
	p := newPgSignIns(t)

	// Free-running rounds let the scheduler pick the overlap; queued rounds
	// make both wait for the same lock.
	for i := range 40 {
		identity := fmt.Sprintf("retries %d", i)
		r0 := p.start(t, identity)
		r1 := p.renew(t, r0)
		p.advance(t, signInLate)

		var got []renewResult
		if i%2 == 0 {
			got = renewTogether(t, p.signInHarness, r0, 2)
		} else {
			got = make([]renewResult, 2)
			p.inOrder(t, lockSignIn, r0.RenewalToken,
				func() { got[0].tokens, got[0].err = p.tryRenew(t, r0) },
				func() { got[1].tokens, got[1].err = p.tryRenew(t, r0) })
		}

		require.NoError(t, got[0].err)
		require.NoError(t, got[1].err)
		p.only(t, identity)
		p.assertAccessRefused(t, r1)
		assert.NotEqual(t, p.accepted(t, got[0].tokens), p.accepted(t, got[1].tokens),
			"exactly one of the two new access tokens must work")
	}
}

// Two processes retry late, and one uses its answer at once. The other either
// finds that use, or supersedes the answer before it is used.
func TestPostgresSignInStore_LateRetryRacesUseOfTheFirstAnswer(t *testing.T) {
	p := newPgSignIns(t)
	var ended int
	const rounds = 40
	for i := range rounds {
		identity := fmt.Sprintf("answer %d", i)
		r0 := p.start(t, identity)
		p.renew(t, r0)
		p.advance(t, signInLate)

		var first, second renewResult
		var used bool
		ready := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-ready
			if first.tokens, first.err = p.tryRenew(t, r0); first.err == nil {
				used = p.accepted(t, first.tokens)
			}
		})
		wg.Go(func() {
			<-ready
			second.tokens, second.err = p.tryRenew(t, r0)
		})
		close(ready)
		wg.Wait()

		require.NoError(t, first.err, "nothing was used before this call was decided")
		if second.err == nil {
			p.only(t, identity)
			assert.NotEqual(t, used, p.accepted(t, second.tokens))
			continue
		}
		ended++
		assert.Equal(t, ErrInvalidRenewal, second.err)
		assert.True(t, used, "the sign-in may end only because the first answer was used")
		assert.Empty(t, p.list(t, identity))
		p.assertEnded(t, r0, first.tokens)
	}
	t.Logf("%d of %d rounds ended the sign-in", ended, rounds)
}

// assertUseOrSupersede checks the outcome of presenting r0 late while pair's
// access token was being presented. Only two are allowed.
func (p pgSignIns) assertUseOrSupersede(t *testing.T, identity string, r0, pair SignInTokens, accepted bool, late renewResult) {
	t.Helper()
	if accepted {
		require.Equal(t, ErrInvalidRenewal, late.err, "an accepted access token counts as use")
		assert.Empty(t, p.list(t, identity))
		p.assertEnded(t, r0, pair)
		return
	}
	require.NoError(t, late.err, "a refused access token is not use")
	p.only(t, identity)
	p.assertAccessRefused(t, pair)
	p.use(t, late.tokens)
}

func TestPostgresSignInStore_VerifyRacesLateReuse(t *testing.T) {
	p := newPgSignIns(t)

	t.Run("free running", func(t *testing.T) {
		var acceptances int
		const rounds = 60
		for i := range rounds {
			identity := fmt.Sprintf("free %d", i)
			r0 := p.start(t, identity)
			r1 := p.renew(t, r0)
			p.advance(t, signInLate)

			var late renewResult
			var accepted bool
			// Verify is one statement and usually wins, so stagger it.
			delay := time.Duration(i%6) * 300 * time.Microsecond
			ready := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				<-ready
				time.Sleep(delay)
				accepted = p.accepted(t, r1)
			})
			wg.Go(func() {
				<-ready
				late.tokens, late.err = p.tryRenew(t, r0)
			})
			close(ready)
			wg.Wait()
			if accepted {
				acceptances++
			}
			p.assertUseOrSupersede(t, identity, r0, r1, accepted, late)
		}
		t.Logf("the access token was accepted in %d of %d rounds", acceptances, rounds)
	})

	// Both orders, with each call waiting for the access row when it decides.
	// pair is the original replacement or the answer to a first late retry.
	for _, retried := range []bool{false, true} {
		for _, verifyFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("retried=%t verifyFirst=%t", retried, verifyFirst), func(t *testing.T) {
				for i := range 5 {
					identity := fmt.Sprintf("%s %d", t.Name(), i)
					r0 := p.start(t, identity)
					pair := p.renew(t, r0)
					p.advance(t, signInLate)
					if retried {
						pair = p.renew(t, r0)
					}

					var late renewResult
					var accepted bool
					verify := func() { accepted = p.accepted(t, pair) }
					renew := func() { late.tokens, late.err = p.tryRenew(t, r0) }
					if verifyFirst {
						p.inOrder(t, lockAccess, pair.AccessToken, verify, renew)
					} else {
						p.inOrder(t, lockAccess, pair.AccessToken, renew, verify)
					}
					assert.Equal(t, verifyFirst, accepted)
					p.assertUseOrSupersede(t, identity, r0, pair, accepted, late)
				}
			})
		}
	}
}

func TestPostgresSignInStore_RevokeRacesRenewal(t *testing.T) {
	p := newPgSignIns(t)
	for _, renewFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("renewFirst=%t", renewFirst), func(t *testing.T) {
			identity := t.Name()
			r0 := p.start(t, identity)
			id := p.only(t, identity).ID
			var got renewResult
			var revokeErr error
			renew := func() { got.tokens, got.err = p.tryRenew(t, r0) }
			revoke := func() { revokeErr = p.signIns.Revoke(t.Context(), id, identity) }
			if renewFirst {
				p.inOrder(t, lockSignIn, r0.RenewalToken, renew, revoke)
				require.NoError(t, got.err)
				p.assertEnded(t, got.tokens)
			} else {
				p.inOrder(t, lockSignIn, r0.RenewalToken, revoke, renew)
				assert.Equal(t, ErrInvalidRenewal, got.err)
			}
			require.NoError(t, revokeErr)
			p.assertEnded(t, r0)
			assert.Empty(t, p.list(t, identity))
		})
	}
}

// A renewal that starts inside the window but gets the lock after it is late.
func TestPostgresSignInStore_ReadsTheClockAfterTheLock(t *testing.T) {
	p := newPgSignIns(t)
	r0 := p.start(t, "waiting")
	r1 := p.renew(t, r0)
	p.use(t, r1)
	const left = 1500 * time.Millisecond
	p.advance(t, ParallelRenewalWindow-left)

	release := p.hold(t, lockSignIn, r0.RenewalToken)
	var got renewResult
	var wg sync.WaitGroup
	wg.Go(func() { got.tokens, got.err = p.tryRenew(t, r0) })
	p.awaitBlocked(t, 1)
	time.Sleep(left)
	release()
	wg.Wait()
	assert.Equal(t, ErrInvalidRenewal, got.err)
	p.assertEnded(t, r0, r1)
}

// A wait past the limit fails in time, is not reported as a bad token, and
// leaves everything as it was.
func TestPostgresSignInStore_BoundsTheWait(t *testing.T) {
	cases := map[string]func(t *testing.T, p pgSignIns, r0, r1 SignInTokens) (release func()){
		"sign-in locked": func(t *testing.T, p pgSignIns, r0, _ SignInTokens) func() {
			return p.hold(t, lockSignIn, r0.RenewalToken)
		},
		"access token locked": func(t *testing.T, p pgSignIns, _, r1 SignInTokens) func() {
			return p.hold(t, lockAccess, r1.AccessToken)
		},
		"no free connection": func(t *testing.T, p pgSignIns, _, _ SignInTokens) func() {
			var held []func()
			for range p.db.Pool.Config().MaxConns {
				conn, err := p.db.Pool.Acquire(t.Context())
				require.NoError(t, err)
				held = append(held, conn.Release)
			}
			release := sync.OnceFunc(func() {
				for _, r := range held {
					r()
				}
			})
			t.Cleanup(release)
			return release
		},
	}
	for name, block := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPgSignIns(t)
			r0 := p.start(t, "blocked")
			r1 := p.renew(t, r0)
			p.advance(t, signInLate)
			before := p.snapshot(t)

			release := block(t, p, r0, r1)
			began := time.Now()
			got, err := p.tryRenew(t, r0)
			took := time.Since(began)
			release()

			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrInvalidRenewal)
			assert.NotErrorIs(t, err, ErrRenewalTarget)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Zero(t, got)
			assert.Greater(t, took, 2*time.Second, "it must wait before giving up")
			assert.Less(t, took, 6500*time.Millisecond, "the limit is five seconds")
			assert.Equal(t, before, p.snapshot(t))
			p.use(t, p.renew(t, r0))
		})
	}
}

// A database failure part-way through a renewal keeps nothing of it.
func TestPostgresSignInStore_DatabaseErrorIsNotABadToken(t *testing.T) {
	p := newPgSignIns(t)
	r0 := p.start(t, "failing")
	before := p.snapshot(t)

	// The insert of the new pair is the last step of a renewal.
	_, err := p.db.Pool.Exec(t.Context(), "ALTER TABLE mcp_renewal_token ADD CONSTRAINT refuse_pairs CHECK (seq < 2)")
	require.NoError(t, err)
	_, err = p.tryRenew(t, r0)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInvalidRenewal)
	assert.ErrorContains(t, err, "refuse_pairs")
	assert.Equal(t, before, p.snapshot(t))

	_, err = p.db.Pool.Exec(t.Context(), "ALTER TABLE mcp_renewal_token DROP CONSTRAINT refuse_pairs")
	require.NoError(t, err)
	p.use(t, p.renew(t, r0))
}

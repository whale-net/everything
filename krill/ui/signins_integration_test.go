//go:build integration

// Sign-in rows on the credentials page over real Postgres: one row per live
// sign-in however often it renews, revocation refusing both tokens at once,
// which sign-ins are absent, and the page with the sign-in schema missing.
// Runs as //krill/ui:credentials_integration_test (needs Docker).
package main

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth"
)

// signInRowMarker opens each credentials-table row on the page.
const signInRowMarker = `data-krill="credential-row"`

// beforeSignInSchema is the last schema with mcp_bound_credential but without
// the sign-in tables or the sign_in_id column (migration 041).
const beforeSignInSchema = 40

// signInSchema is the schema with the sign-in tables (migration 041). Later
// migrations are not applied, so they do not change the rows under test.
const signInSchema = 41

// itSignInStores opens the sign-in and bound stores on pool the way the
// binaries do, so each test drives the real store rather than a fake.
func itSignInStores(t *testing.T, pool *pgxpool.Pool) (auth.SignInStore, auth.BoundCredentialStore) {
	t.Helper()
	signIns, err := auth.NewPostgresSignInStore(t.Context(), auth.SignInStoreConfig{Pool: pool})
	require.NoError(t, err)
	bound, err := auth.NewBoundCredentialStore(t.Context(), auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	return signIns, bound
}

// itQueryString reads one text value, such as a sign-in id by its client.
func itQueryString(t *testing.T, pool *pgxpool.Pool, query string, args ...any) string {
	t.Helper()
	var s string
	require.NoError(t, pool.QueryRow(t.Context(), query, args...).Scan(&s))
	return s
}

// itExec runs one statement that sets up a row's state the store cannot be
// asked to reach, such as a lapse or an expiry in the past.
func itExec(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	_, err := pool.Exec(t.Context(), query, args...)
	require.NoError(t, err)
}

func itSignInIDByClient(t *testing.T, pool *pgxpool.Pool, clientID string) string {
	t.Helper()
	return itQueryString(t, pool, `SELECT id::text FROM mcp_sign_in WHERE client_id = $1`, clientID)
}

func TestSignInsIntegration_RenewedSignInIsOneRowAndAccessTokensAreNotRows(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)
	signIns, _ := itSignInStores(t, pool)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")
	identity := w.identity(t)

	tokens, err := signIns.Start(ctx, identity, itFilteredURL, "client-renewed")
	require.NoError(t, err)
	const renewals = 4
	for i := 0; i < renewals; i++ {
		tokens, err = signIns.Renew(t.Context(), tokens.RenewalToken, "client-renewed", itFilteredURL)
		require.NoError(t, err)
	}

	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_sign_in WHERE ended_at IS NULL`))
	assert.Equal(t, renewals+1, w.count(t, `SELECT count(*) FROM mcp_bound_credential WHERE sign_in_id IS NOT NULL`))

	// The page's own sign_in_id query, against the real schema.
	accessIDs, err := w.app.signIns.AccessTokenIDs(t.Context(), identity)
	require.NoError(t, err)
	assert.Len(t, accessIDs, renewals+1)

	signInID := itSignInIDByClient(t, pool, "client-renewed")
	body := w.page(t)
	assert.Equal(t, 1, strings.Count(body, signInRowMarker), "one row for the sign-in")
	assert.Contains(t, body, ">Sign-in</td>")
	assert.Contains(t, body, signInID)
	assert.Contains(t, body, "credential-expires-at", "a sign-in shows when it lapses")
	for id := range accessIDs {
		assert.NotContains(t, body, id.String(), "access token %s must not be a row", id)
	}
}

func TestSignInsIntegration_RevokeRefusesAccessAndRenewalAtOnce(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)
	signIns, bound := itSignInStores(t, pool)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")
	identity := w.identity(t)

	tokens, err := signIns.Start(ctx, identity, itFilteredURL, "client-revoke")
	require.NoError(t, err)
	tokens, err = signIns.Renew(t.Context(), tokens.RenewalToken, "client-revoke", itFilteredURL)
	require.NoError(t, err)
	_, _, err = bound.Verify(t.Context(), tokens.AccessToken, itFilteredURL)
	require.NoError(t, err, "live before revocation")

	signInID := itSignInIDByClient(t, pool, "client-revoke")
	rec := w.postForm(credentialRevokePath(signInID), nil)
	require.Less(t, rec.Code, 400, rec.Body.String())

	_, _, err = bound.Verify(t.Context(), tokens.AccessToken, itFilteredURL)
	assert.ErrorIs(t, err, auth.ErrInvalidCredential, "access token refused before its hour passes")
	_, err = signIns.Renew(t.Context(), tokens.RenewalToken, "client-revoke", itFilteredURL)
	assert.ErrorIs(t, err, auth.ErrInvalidRenewal, "renewal token refused")
	assert.NotContains(t, w.page(t), signInID)
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_sign_in WHERE end_reason = 'revoked'`))
}

func TestSignInsIntegration_TwoSignInsAtOneURLAreSeparateAndDeadOnesAreAbsent(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)
	signIns, bound := itSignInStores(t, pool)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")
	identity := w.identity(t)

	a, err := signIns.Start(ctx, identity, itFilteredURL, "client-a")
	require.NoError(t, err)
	b, err := signIns.Start(ctx, identity, itFilteredURL, "client-b")
	require.NoError(t, err)

	// Lapsed: not renewed for longer than the lapse.
	_, err = signIns.Start(ctx, identity, itFilteredURL, "client-lapsed")
	require.NoError(t, err)
	itExec(t, pool, `UPDATE mcp_sign_in SET created_at = NOW() - interval '90 days',
		last_renewed_at = NOW() - interval '90 days' WHERE client_id = 'client-lapsed'`)

	// Revoked on the page.
	_, err = signIns.Start(ctx, identity, itFilteredURL, "client-revoked")
	require.NoError(t, err)
	revokedID := itSignInIDByClient(t, pool, "client-revoked")
	require.Less(t, w.postForm(credentialRevokePath(revokedID), nil).Code, 400)

	// Ended by reuse: the first renewal token is presented again after its
	// replacement's access token has been used and its parallel window has passed.
	reused, err := signIns.Start(ctx, identity, itFilteredURL, "client-reused")
	require.NoError(t, err)
	next, err := signIns.Renew(t.Context(), reused.RenewalToken, "client-reused", itFilteredURL)
	require.NoError(t, err)
	_, _, err = bound.Verify(t.Context(), next.AccessToken, itFilteredURL)
	require.NoError(t, err)
	itExec(t, pool, `UPDATE mcp_renewal_token SET replaced_at = replaced_at - interval '2 minutes'
		WHERE seq = 1 AND sign_in_id = (SELECT id FROM mcp_sign_in WHERE client_id = 'client-reused')`)
	_, err = signIns.Renew(t.Context(), reused.RenewalToken, "client-reused", itFilteredURL)
	require.ErrorIs(t, err, auth.ErrInvalidRenewal)
	reusedID := itSignInIDByClient(t, pool, "client-reused")

	// Hand-made credentials: one live, one expired, one revoked.
	_, live, err := bound.MintBound(ctx, identity, itMCPURL+"/mcp")
	require.NoError(t, err)
	itBoundRowLivesAnHour(t, pool, live.ID.String())
	_, expired, err := bound.MintBound(ctx, identity, itMCPURL+"/mcp")
	require.NoError(t, err)
	itExec(t, pool, `UPDATE mcp_bound_credential SET expires_at = NOW() - interval '1 minute' WHERE id = $1`, expired.ID.String())
	_, gone, err := bound.MintBound(ctx, identity, itMCPURL+"/mcp")
	require.NoError(t, err)
	require.Less(t, w.postForm(credentialRevokePath(gone.ID.String()), nil).Code, 400)

	aID := itSignInIDByClient(t, pool, "client-a")
	bID := itSignInIDByClient(t, pool, "client-b")
	body := w.page(t)
	assert.Equal(t, 3, strings.Count(body, signInRowMarker), "two sign-ins and the live hand-made credential")
	for _, id := range []string{aID, bID, live.ID.String()} {
		assert.Contains(t, body, id)
	}
	for _, id := range []string{
		itSignInIDByClient(t, pool, "client-lapsed"), revokedID, reusedID,
		expired.ID.String(), gone.ID.String(),
	} {
		assert.NotContains(t, body, id)
	}

	// Revoking one of the two leaves the other live and working.
	require.Less(t, w.postForm(credentialRevokePath(aID), nil).Code, 400)
	body = w.page(t)
	assert.Equal(t, 2, strings.Count(body, signInRowMarker))
	assert.NotContains(t, body, aID)
	assert.Contains(t, body, bID)
	_, _, err = bound.Verify(t.Context(), a.AccessToken, itFilteredURL)
	assert.ErrorIs(t, err, auth.ErrInvalidCredential)
	_, _, err = bound.Verify(t.Context(), b.AccessToken, itFilteredURL)
	assert.NoError(t, err, "the other sign-in at the same URL keeps working")
	_, err = signIns.Renew(t.Context(), b.RenewalToken, "client-b", itFilteredURL)
	assert.NoError(t, err)
}

// The page's sign-in query and the sign-in store both miss their tables: the
// page still lists the hand-made credentials, and the sign-in store picks its
// table up once migration 041 is applied, without a restart.
func TestSignInsIntegration_PageListsCredentialsWithSignInTablesMissing(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Migrate(beforeSignInSchema))
	w := startCredentialsWorld(t, pool)
	identity := w.identity(t)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")

	bound, err := auth.NewBoundCredentialStore(t.Context(), auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	_, hand, err := bound.MintBound(ctx, identity, itMCPURL+"/mcp")
	require.NoError(t, err)
	itBoundRowLivesAnHour(t, pool, hand.ID.String())
	_, _, err = w.app.credentials.MintNamed(ctx, identity, "ci runner")
	require.NoError(t, err)
	require.Equal(t, 0, w.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_name = 'mcp_sign_in'`))

	ids, err := w.app.signIns.AccessTokenIDs(t.Context(), identity)
	require.NoError(t, err, "a missing sign_in_id column is not an error")
	assert.Empty(t, ids)

	body := w.page(t)
	assert.NotContains(t, body, `data-krill="credentials-alert"`)
	assert.Contains(t, body, ">ci runner</td>")
	assert.Contains(t, body, hand.ID.String())
	assert.Equal(t, 2, strings.Count(body, signInRowMarker))

	require.NoError(t, runner.Migrate(signInSchema))
	signIns, _ := itSignInStores(t, pool)
	_, err = signIns.Start(ctx, identity, itFilteredURL, "client-late")
	require.NoError(t, err)
	body = w.page(t)
	assert.Contains(t, body, itSignInIDByClient(t, pool, "client-late"), "shown without a restart")
	assert.Equal(t, 3, strings.Count(body, signInRowMarker))
}

// A failure of the sign_in_id query other than a missing table or column must
// reach the caller. Here the lock wait is cut short with SQLSTATE 55P03.
func TestSignInsIntegration_AccessTokenQueryFailureIsAnErrorNotNoTokens(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)
	identity := w.identity(t)

	locker, err := pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = locker.Rollback(t.Context()) })
	_, err = locker.Exec(t.Context(), `LOCK TABLE mcp_bound_credential IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	cfg := pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "200"
	impatient, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(impatient.Close)

	lazy := &lazySignIns{pool: impatient}
	ids, err := lazy.AccessTokenIDs(t.Context(), identity)
	require.Error(t, err)
	assert.Nil(t, ids, "no map: a failed read is not an empty one")
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, "55P03", pgErr.Code)
}

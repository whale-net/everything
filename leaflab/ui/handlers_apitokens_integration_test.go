//go:build integration

// Runs the API token page against the real leaflab_api_token table (migration
// 021) so owner scoping is enforced by the store's SQL, not a test fake. See
// handlers_auth_integration_test.go for how to run this package's integration tests.
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// realStoreDevSub is the identity htmxauth gives every request in none-auth mode.
const realStoreDevSub = "dev-user"

// newAPITokensRealMux is newAPITokensTestMux over a real Postgres-backed store.
func newAPITokensRealMux(t *testing.T, store *apitoken.Store) *http.ServeMux {
	t.Helper()
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "test-secret",
		SessionName:   "leaflab-ui-apitokens-integration",
	})
	require.NoError(t, err)
	app := &App{config: &Config{AuthMode: "none"}, auth: authn, apiTokens: store, changeAccess: store}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return mux
}

// TestAPITokens_RealStore_MintVerifyRevoke covers the full path on Postgres:
// the minted raw token verifies to the caller's sub, and a revoke makes it stop.
func TestAPITokens_RealStore_MintVerifyRevoke(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)
	mux := newAPITokensRealMux(t, store)

	req := httptest.NewRequest(http.MethodPost, "/tokens", strings.NewReader(url.Values{"name": {"ws"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	creds, err := store.List(ctx, realStoreDevSub)
	require.NoError(t, err)
	require.Len(t, creds, 1)
	raw := extractShownToken(t, rec.Body.String())
	identity, cred, err := store.Verify(ctx, raw)
	require.NoError(t, err)
	assert.Equal(t, apitoken.OriginTokensPage, cred.Origin, "a /tokens token may write")
	assert.Equal(t, realStoreDevSub, identity, "token maps to the caller's sub")

	rev := httptest.NewRequest(http.MethodPost, "/tokens/"+creds[0].ID.String()+"/revoke", nil)
	revRec := httptest.NewRecorder()
	mux.ServeHTTP(revRec, rev)
	require.Equal(t, http.StatusSeeOther, revRec.Code)

	_, _, err = store.Verify(ctx, raw)
	assert.Error(t, err, "revoked token no longer verifies")
}

// TestAPITokens_RealStore_CannotRevokeAnotherUsersToken is the ownership
// check: a token minted for another sub survives the caller's revoke request.
func TestAPITokens_RealStore_CannotRevokeAnotherUsersToken(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)

	otherRaw, otherCred, err := store.MintNamed(ctx, "someone-else", "their-ci")
	require.NoError(t, err)

	mux := newAPITokensRealMux(t, store)
	rev := httptest.NewRequest(http.MethodPost, "/tokens/"+otherCred.ID.String()+"/revoke", nil)
	revRec := httptest.NewRecorder()
	mux.ServeHTTP(revRec, rev)
	require.Equal(t, http.StatusSeeOther, revRec.Code)

	identity, _, err := store.Verify(ctx, otherRaw)
	require.NoError(t, err, "another user's token must stay live")
	assert.Equal(t, "someone-else", identity)
}

// TestAPITokens_RealStore_NotebookTokenIsNotWriteCapable checks a plain named
// mint (the /notebooks path) does not get the tokens-page origin.
func TestAPITokens_RealStore_NotebookTokenIsNotWriteCapable(t *testing.T) {
	ctx := context.Background()
	store, err := apitoken.NewStore(ctx, newLeafLabTestPool(t))
	require.NoError(t, err)

	raw, _, err := store.MintNamed(ctx, realStoreDevSub, "nb")
	require.NoError(t, err)
	_, cred, err := store.Verify(ctx, raw)
	require.NoError(t, err)
	assert.Equal(t, apitoken.OriginNamed, cred.Origin)
}

// extractShownToken pulls the raw token from the data-leaflab="api-token-value"
// element of a mint response.
func extractShownToken(t *testing.T, body string) string {
	t.Helper()
	const marker = `data-leaflab="api-token-value">`
	i := strings.Index(body, marker)
	require.NotEqual(t, -1, i, "mint response shows the token")
	rest := body[i+len(marker):]
	j := strings.Index(rest, "<")
	require.NotEqual(t, -1, j)
	return strings.TrimSpace(rest[:j])
}

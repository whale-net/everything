//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
)

// seedCredential mints a credential and gives it origin ("" stores NULL).
func seedCredential(t *testing.T, pool *pgxpool.Pool, store *apitoken.Store, identity, name, origin string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	_, cred, err := store.MintNamed(ctx, identity, name)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE leaflab_api_token SET origin = NULLIF($1, '') WHERE id = $2", origin, cred.ID)
	require.NoError(t, err)
	return cred.ID
}

func requireChangeAccess(t *testing.T, store *apitoken.Store, id uuid.UUID, want bool) {
	t.Helper()
	got, err := store.HasChangeAccess(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// The database itself refuses change access on a notebook, self-serve or
// originless credential.
func TestChangeAccess_RealStore_OnlyAgentAndTokensPageCanHoldIt(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)

	for _, origin := range []string{"", apitoken.OriginNamed, apitoken.OriginSelfServe} {
		id := seedCredential(t, pool, store, "owner", "cred-"+origin, origin)
		requireChangeAccess(t, store, id, false)
		_, err := pool.Exec(ctx, "UPDATE leaflab_api_token SET change_access = TRUE WHERE id = $1", id)
		assert.ErrorContains(t, err, "leaflab_api_token_change_access_origin", "origin %q", origin)
		assert.ErrorIs(t, store.GrantChangeAccess(ctx, id, "owner"), apitoken.ErrChangeAccessNotGrantable)
		requireChangeAccess(t, store, id, false)
	}
}

func TestChangeAccess_RealStore_GrantWithdrawScopedToOwner(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)

	agent := seedCredential(t, pool, store, "owner", "agent", apitoken.OriginSignIn)
	other := seedCredential(t, pool, store, "owner", "other-agent", apitoken.OriginSignIn)
	requireChangeAccess(t, store, agent, false)

	assert.ErrorIs(t, store.GrantChangeAccess(ctx, agent, "intruder"), apitoken.ErrChangeAccessNotGrantable)
	require.NoError(t, store.GrantChangeAccess(ctx, agent, "owner"))
	requireChangeAccess(t, store, agent, true)
	requireChangeAccess(t, store, other, false)

	listed, err := store.ListWithChangeAccess(ctx, "owner")
	require.NoError(t, err)
	got := map[uuid.UUID]bool{}
	for _, c := range listed {
		got[c.ID] = c.HasChangeAccess
	}
	assert.Equal(t, map[uuid.UUID]bool{agent: true, other: false}, got)

	require.NoError(t, store.WithdrawChangeAccess(ctx, agent, "intruder"))
	requireChangeAccess(t, store, agent, true)
	require.NoError(t, store.WithdrawChangeAccess(ctx, agent, "owner"))
	requireChangeAccess(t, store, agent, false)

	// A revoked credential reports no access and cannot be granted again.
	require.NoError(t, store.GrantChangeAccess(ctx, other, "owner"))
	require.NoError(t, store.Revoke(ctx, other, "owner"))
	requireChangeAccess(t, store, other, false)
	assert.ErrorIs(t, store.GrantChangeAccess(ctx, other, "owner"), apitoken.ErrChangeAccessNotGrantable)
}

// The /tokens checkbox is what reaches the database.
func TestChangeAccess_RealStore_TokensPageCheckbox(t *testing.T) {
	ctx := context.Background()
	store, err := apitoken.NewStore(ctx, newLeafLabTestPool(t))
	require.NoError(t, err)
	mux := newAPITokensRealMux(t, store)

	for _, form := range []url.Values{{"name": {"plain"}}, {"name": {"writer"}, "change_access": {"1"}}} {
		req := httptest.NewRequest(http.MethodPost, "/tokens", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}

	listed, err := store.ListWithChangeAccess(ctx, realStoreDevSub)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, c := range listed {
		got[c.Name] = c.HasChangeAccess
	}
	assert.Equal(t, map[string]bool{"plain": false, "writer": true}, got)
}

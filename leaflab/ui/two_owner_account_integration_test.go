//go:build integration

// Two-owner checks for the account group (NFR dc293be4, 28336ebb, 7b8eb3b6):
// credential pages, credential actions, sign-in user record, and
// GET /api/v1/export on a real Postgres. Web routes run as the none-mode
// dev user (owner B); owner A is seeded directly into the store because a web
// session cannot switch identity. See handlers_apitokens_integration_test.go.
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const accountOwnerA = "account-owner-a"

// accountTwoOwnerEnv is the real-store web stack: store, mux and pool.
type accountTwoOwnerEnv struct {
	pool  *pgxpool.Pool
	store *apitoken.Store
	app   *App
	mux   *http.ServeMux
}

func newAccountTwoOwnerEnv(t *testing.T) *accountTwoOwnerEnv {
	t.Helper()
	pool := newLeafLabTestPool(t)
	store, err := apitoken.NewStore(context.Background(), pool)
	require.NoError(t, err)
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "account-two-owner-secret",
		SessionName:   "leaflab-ui-account-two-owner",
	})
	require.NoError(t, err)
	app := &App{
		config:       &Config{AuthMode: "none"},
		auth:         authn,
		pool:         pool,
		apiTokens:    store,
		changeAccess: store,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return &accountTwoOwnerEnv{pool: pool, store: store, app: app, mux: mux}
}

// seedAccountCredential mints a credential for identity with the given origin
// and returns its raw value and id.
func seedAccountCredential(t *testing.T, env *accountTwoOwnerEnv, identity, name, origin string) (string, uuid.UUID) {
	t.Helper()
	raw, cred, err := env.store.MintNamed(context.Background(), identity, name)
	require.NoError(t, err)
	_, err = env.pool.Exec(context.Background(), "UPDATE leaflab_api_token SET origin = NULLIF($1, '') WHERE id = $2", origin, cred.ID)
	require.NoError(t, err)
	return raw, cred.ID
}

func postAccountForm(t *testing.T, env *accountTwoOwnerEnv, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	return rec
}

func getAccountPage(t *testing.T, env *accountTwoOwnerEnv, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// Each credential page lists only the caller's live credentials of its kind.
func TestAccountTwoOwner_CredentialPagesShowOnlyCallerCredentials(t *testing.T) {
	env := newAccountTwoOwnerEnv(t)
	seedAccountCredential(t, env, accountOwnerA, "a-tokens-page", apitoken.OriginTokensPage)
	seedAccountCredential(t, env, accountOwnerA, "a-agent", apitoken.OriginSignIn)
	seedAccountCredential(t, env, accountOwnerA, "a-notebook", apitoken.OriginNamed)
	seedAccountCredential(t, env, realStoreDevSub, "b-tokens-page", apitoken.OriginTokensPage)
	seedAccountCredential(t, env, realStoreDevSub, "b-agent", apitoken.OriginSignIn)
	seedAccountCredential(t, env, realStoreDevSub, "b-notebook", apitoken.OriginNamed)

	for path, own := range map[string]string{"/tokens": "b-tokens-page", "/agents": "b-agent", "/notebooks": "b-notebook"} {
		rec := getAccountPage(t, env, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), own, path)
		for _, foreign := range []string{"a-tokens-page", "a-agent", "a-notebook"} {
			assert.NotContains(t, rec.Body.String(), foreign, path)
		}
	}
}

// Owner B's form posts against owner A's credential ids change nothing.
func TestAccountTwoOwner_ForeignCredentialActionsChangeNothing(t *testing.T) {
	ctx := context.Background()
	env := newAccountTwoOwnerEnv(t)

	tokRaw, tokCred, err := env.store.MintTokensPage(ctx, accountOwnerA, "a-tok", true)
	require.NoError(t, err)
	tokID := tokCred.ID
	agentRaw, agentID := seedAccountCredential(t, env, accountOwnerA, "a-agent", apitoken.OriginSignIn)
	nbRaw, nbID := seedAccountCredential(t, env, accountOwnerA, "a-nb", apitoken.OriginNamed)
	require.NoError(t, env.store.GrantChangeAccess(ctx, agentID, accountOwnerA))

	postAccountForm(t, env, "/tokens/"+tokID.String()+"/revoke")
	postAccountForm(t, env, "/tokens/"+tokID.String()+"/change-access/withdraw")
	postAccountForm(t, env, "/agents/"+agentID.String()+"/revoke")
	postAccountForm(t, env, "/agents/"+agentID.String()+"/change-access/withdraw")
	postAccountForm(t, env, "/notebooks/"+nbID.String()+"/revoke")

	for name, raw := range map[string]string{"token": tokRaw, "agent": agentRaw, "notebook": nbRaw} {
		_, _, err := env.store.Verify(ctx, raw)
		assert.NoError(t, err, "owner A's %s still verifies after owner B's posts", name)
	}
	ok, err := env.store.HasChangeAccess(ctx, tokID)
	require.NoError(t, err)
	assert.True(t, ok, "owner A's token keeps change access")
	ok, err = env.store.HasChangeAccess(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, ok, "owner A's agent keeps change access")

	// A grant from owner B on an agent of A's that has no change access stays withdrawn.
	_, ungrantedID := seedAccountCredential(t, env, accountOwnerA, "a-agent-2", apitoken.OriginSignIn)
	postAccountForm(t, env, "/agents/"+ungrantedID.String()+"/change-access/grant")
	ok, err = env.store.HasChangeAccess(ctx, ungrantedID)
	require.NoError(t, err)
	assert.False(t, ok, "owner B cannot grant change access on owner A's agent")

	// Positive control: the same route works on owner B's own credential.
	bRaw, bID := seedAccountCredential(t, env, realStoreDevSub, "b-tok", apitoken.OriginTokensPage)
	rec := postAccountForm(t, env, "/tokens/"+bID.String()+"/revoke")
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	_, _, err = env.store.Verify(ctx, bRaw)
	assert.Error(t, err, "owner B's own revoked token stops verifying")
}

// A sign-in creates the leaflab_user row; only the first user ever is admin.
func TestAccountTwoOwner_SignInCreatesUserAndOnlyFirstIsAdmin(t *testing.T) {
	ctx := context.Background()
	env := newAccountTwoOwnerEnv(t)

	require.NoError(t, env.app.upsertLeafLabUser(ctx, &htmxauth.UserInfo{Sub: accountOwnerA, PreferredUsername: "a"}))
	require.NoError(t, env.app.upsertLeafLabUser(ctx, &htmxauth.UserInfo{Sub: realStoreDevSub, PreferredUsername: "b"}))
	require.NoError(t, env.app.upsertLeafLabUser(ctx, &htmxauth.UserInfo{Sub: accountOwnerA, PreferredUsername: "a"}))

	rows, err := env.pool.Query(ctx, `
		SELECT u.oidc_sub, r.role
		FROM leaflab_user u
		JOIN leaflab_user_role r ON r.leaflab_user_id = u.leaflab_user_id AND r.valid_to IS NULL`)
	require.NoError(t, err)
	defer rows.Close()
	admins := map[string]bool{}
	for rows.Next() {
		var sub, role string
		require.NoError(t, rows.Scan(&sub, &role))
		if role == adminRole {
			admins[sub] = true
		}
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]bool{accountOwnerA: true}, admins, "only the first sign-in is admin")

	var users int
	require.NoError(t, env.pool.QueryRow(ctx, `SELECT count(*) FROM leaflab_user`).Scan(&users))
	assert.Equal(t, 2, users, "each distinct sign-in has one user row")
}

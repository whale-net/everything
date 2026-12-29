//go:build integration

// Runs only as //libs/go/auth:auth_integration_test (needs Docker); see
// credential_integration_test.go.
package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
	"github.com/whale-net/everything/libs/go/dbtest"
)

const renewalPgSchema = genericCredentialSchema + authCodeSchema + oauthClientSchema + boundSchema + `
	ALTER TABLE mcp_credential ADD COLUMN persona TEXT;
	ALTER TABLE mcp_credential ADD COLUMN origin TEXT;
	ALTER TABLE mcp_auth_code ADD COLUMN persona TEXT;
` + signInSchema

const (
	renewalPgRedirect = "https://client.example.com/callback"
	renewalPgResource = "https://mcp.example.com/mcp?personas=spec"
	// The RFC 7636 appendix B pair.
	renewalPgVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	renewalPgChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
)

// renewalPgCaller is an operator signed in as person-1.
type renewalPgCaller struct{}

func (renewalPgCaller) ResolveCaller(*http.Request) (string, bool)        { return "person-1", true }
func (renewalPgCaller) ResolveCallerPersona(*http.Request) (string, bool) { return "operator", true }

// renewalPg is a Provider on a real database with renewable bound sign-ins.
type renewalPg struct {
	db       *dbtest.Postgres
	srv      *httptest.Server
	bound    BoundCredentialStore
	client   *http.Client
	clientID string
}

func setupRenewalPg(t *testing.T) renewalPg {
	t.Helper()
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: renewalPgSchema})
	bound, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	codes, err := NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	signIns, err := NewPostgresSignInStore(ctx, SignInStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p, _, err := NewPostgresProvider(ctx, PostgresProviderConfig{
		Pool: db.Pool, Issuer: srv.URL, Resource: "https://mcp.example.com",
		Resolver:    renewalPgCaller{},
		Credentials: StoreConfig{PersonaColumn: "persona", OriginColumn: "origin"},
		Binding: &ResourceBinding{
			Classify: func(r string) (ResourceKind, string) {
				if r == renewalPgResource {
					return ResourceBound, r
				}
				return ResourceInvalid, ""
			},
			Credentials: bound,
			AuthCodes:   codes,
			SignIns:     signIns,
		},
	})
	require.NoError(t, err)
	p.Mount(mux)

	reg, err := p.cfg.Clients.Register(ctx, oauthex.ClientRegistrationMetadata{RedirectURIs: []string{renewalPgRedirect}})
	require.NoError(t, err)
	return renewalPg{
		db:       db,
		srv:      srv,
		bound:    bound,
		client:   &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		clientID: reg.ClientID,
	}
}

// exchangeForm signs in through /authorize and returns the /token form that
// redeems the code.
func (r renewalPg) exchangeForm(t *testing.T) url.Values {
	t.Helper()
	page, err := r.client.Get(r.srv.URL + "/authorize?" + url.Values{
		"response_type": {"code"}, "client_id": {r.clientID}, "redirect_uri": {renewalPgRedirect},
		"code_challenge": {renewalPgChallenge}, "code_challenge_method": {"S256"}, "resource": {renewalPgResource},
	}.Encode())
	require.NoError(t, err)
	resp, err := authtest.Decide(r.client, page, "approve")
	require.NoError(t, err)
	defer resp.Body.Close()
	_, query, _ := strings.Cut(resp.Header.Get("Location"), "?")
	q, err := url.ParseQuery(query)
	require.NoError(t, err)
	require.NotEmpty(t, q.Get("code"))
	return url.Values{
		"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "code_verifier": {renewalPgVerifier},
		"client_id": {r.clientID}, "redirect_uri": {renewalPgRedirect}, "resource": {renewalPgResource},
	}
}

// post sends a /token form and decodes the answer.
func (r renewalPg) post(t *testing.T, form url.Values) (status int, body map[string]any) {
	t.Helper()
	resp, err := r.client.PostForm(r.srv.URL+"/token", form)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return resp.StatusCode, body
}

// exchange signs in and returns the access and renewal tokens.
func (r renewalPg) exchange(t *testing.T) (access, renewal string) {
	t.Helper()
	status, body := r.post(t, r.exchangeForm(t))
	require.Equal(t, http.StatusOK, status)
	access, _ = body["access_token"].(string)
	renewal, _ = body["refresh_token"].(string)
	require.NotEmpty(t, access)
	require.NotEmpty(t, renewal)
	return access, renewal
}

// renew presents renewal and requires a new pair.
func (r renewalPg) renew(t *testing.T, renewal string) (access, next string) {
	t.Helper()
	status, body := r.post(t, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {renewal}, "client_id": {r.clientID},
		"resource": {renewalPgResource},
	})
	require.Equal(t, http.StatusOK, status, "renewal body: %v", body)
	access, _ = body["access_token"].(string)
	next, _ = body["refresh_token"].(string)
	require.NotEmpty(t, access)
	require.NotEmpty(t, next)
	return access, next
}

// TestPostgresRenewal_ExchangeRenewAndExpiry checks the whole sign-in on real
// tables: the exchange, renewal before expiry, renewal after expiry, and that
// every new token carries the same user, URL and role.
func TestPostgresRenewal_ExchangeRenewAndExpiry(t *testing.T) {
	r := setupRenewalPg(t)
	ctx := t.Context()

	assertCarries := func(t *testing.T, access string) {
		t.Helper()
		identity, cred, err := r.bound.Verify(ctx, access, renewalPgResource)
		require.NoError(t, err)
		assert.Equal(t, "person-1", identity)
		assert.Equal(t, "operator", cred.Persona)
		assert.Equal(t, renewalPgResource, cred.Resource)
		assert.Equal(t, "sign_in", cred.Origin)
	}

	status, body := r.post(t, r.exchangeForm(t))
	require.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, 3600, body["expires_in"])
	access1, _ := body["access_token"].(string)
	renewal1, _ := body["refresh_token"].(string)
	require.NotEmpty(t, renewal1)
	assertCarries(t, access1)

	access2, renewal2 := r.renew(t, renewal1)
	assertCarries(t, access2)

	_, err := r.db.Pool.Exec(ctx,
		"UPDATE mcp_bound_credential SET expires_at = NOW() - INTERVAL '1 second' WHERE token_hash = $1", hashToken(access2))
	require.NoError(t, err)
	_, _, err = r.bound.Verify(ctx, access2, renewalPgResource)
	require.Error(t, err, "the access token is past its hour")

	access3, _ := r.renew(t, renewal2)
	assertCarries(t, access3)
}

// The store waits at most five seconds for a lock. Over HTTP that is a 5xx, never
// invalid_grant, and the sign-in still renews once the lock clears.
func TestPostgresRenewal_SlowDatabaseIsA5xxWithinTheBound(t *testing.T) {
	const limit = 6500 * time.Millisecond

	t.Run("exchange", func(t *testing.T) {
		r := setupRenewalPg(t)
		form := r.exchangeForm(t)

		tx, err := r.db.Pool.Begin(t.Context())
		require.NoError(t, err)
		_, err = tx.Exec(t.Context(), "LOCK TABLE mcp_bound_credential IN ACCESS EXCLUSIVE MODE")
		require.NoError(t, err)

		began := time.Now()
		status, body := r.post(t, form)
		took := time.Since(began)
		require.NoError(t, tx.Rollback(context.Background()))

		assert.Equal(t, http.StatusInternalServerError, status)
		assert.Equal(t, "server_error", body["error"])
		assert.Less(t, took, limit, "the exchange must answer within the store's bound")
		_, renewal := r.exchange(t)
		assert.NotEmpty(t, renewal, "a new code redeems once the lock clears")
	})

	t.Run("renewal", func(t *testing.T) {
		r := setupRenewalPg(t)
		_, renewal := r.exchange(t)

		tx, err := r.db.Pool.Begin(t.Context())
		require.NoError(t, err)
		_, err = tx.Exec(t.Context(), lockSignIn, hashToken(renewal))
		require.NoError(t, err)

		began := time.Now()
		status, body := r.post(t, url.Values{
			"grant_type": {"refresh_token"}, "refresh_token": {renewal}, "client_id": {r.clientID},
			"resource": {renewalPgResource},
		})
		took := time.Since(began)
		require.NoError(t, tx.Rollback(context.Background()))

		assert.Equal(t, http.StatusInternalServerError, status)
		assert.Equal(t, "server_error", body["error"])
		assert.Less(t, took, limit, "the renewal must answer within the store's bound")
		access, _ := r.renew(t, renewal)
		_, _, err = r.bound.Verify(t.Context(), access, renewalPgResource)
		assert.NoError(t, err, "the token still renews after the outage")
	})
}

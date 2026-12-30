//go:build integration

// Runs only as //krill/ui:credentials_integration_test (needs Docker).
package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/migrate/schema"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/migrate"
)

// beforeBoundCredentials is the last schema without mcp_bound_credential and
// mcp_credential.origin.
const beforeBoundCredentials = 39

const (
	itUIURL       = "https://krill-ui.test"
	itMCPURL      = "https://krill-mcp.test"
	itRedirectURI = "https://client.test/callback"
	itFilteredURL = itMCPURL + "/mcp?mode=readonly&personas=spec"
)

// credentialsWorld is krill-ui's sign-in provider, JSON credential API and
// credentials page, wired as NewApp wires them, on a real database.
type credentialsWorld struct {
	app  *App
	pool *pgxpool.Pool
	mux  *http.ServeMux
}

func newCredentialsDB(t *testing.T) (*pgxpool.Pool, *migrate.Runner) {
	t.Helper()
	db := dbtest.NewPostgres(t.Context(), t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db.Pool, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
}

func startCredentialsWorld(t *testing.T, pool *pgxpool.Pool) credentialsWorld {
	t.Helper()
	ctx := t.Context()
	authn, err := htmxauth.NewAuthenticator(ctx, htmxauth.Config{
		Mode: htmxauth.AuthModeNone, SessionSecret: "test-secret", SessionName: "krill_ui_session",
	})
	require.NoError(t, err)
	app := &App{auth: authn, devAuth: true}
	provider, credentials, err := setupMCPAuth(ctx, pool, config{UIPublicURL: itUIURL, MCPPublicURL: itMCPURL}, app.mcpCallerResolver())
	require.NoError(t, err)
	app.credentials = credentials
	app.boundCredentials = newBoundCredentials(ctx, pool)
	app.signIns = newSignIns(ctx, pool)
	urls, err := mcpurl.New(itMCPURL)
	require.NoError(t, err)
	app.mcpURLs = urls

	mux := http.NewServeMux()
	provider.Mount(mux)
	require.NoError(t, provider.MountSelfServe(mux))
	app.mountShellPages(mux)
	return credentialsWorld{app: app, pool: pool, mux: mux}
}

func (w credentialsWorld) serve(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, r)
	return rec
}

func (w credentialsWorld) postForm(path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, itUIURL+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return w.serve(r)
}

func (w credentialsWorld) page(t *testing.T) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, credentialsPath, nil)
	r.Header.Set("HX-Request", "true")
	rec := w.serve(r)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func (w credentialsWorld) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	require.NoError(t, w.pool.QueryRow(t.Context(), query).Scan(&n))
	return n
}

func (w credentialsWorld) identity(t *testing.T) string {
	t.Helper()
	identity, ok := w.app.operatorEncodedIdentity(httptest.NewRequest(http.MethodGet, "/", nil))
	require.True(t, ok)
	return identity
}

var consentTokenValue = regexp.MustCompile(`name="consent_token" value="([^"]+)"`)

// signInRefusal starts a sign-in for resource and returns the error /authorize
// redirected with. krill refuses every sign-in that names no URL or the base address.
func (w credentialsWorld) signInRefusal(t *testing.T, resource string) string {
	t.Helper()
	reg := httptest.NewRequest(http.MethodPost, itUIURL+"/register",
		strings.NewReader(`{"client_name":"test client","redirect_uris":["`+itRedirectURI+`"]}`))
	reg.Header.Set("Content-Type", "application/json")
	rec := w.serve(reg)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var client struct {
		ID string `json:"client_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &client))
	sum := sha256.Sum256([]byte(strings.Repeat("v", 43)))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {client.ID},
		"redirect_uri":          {itRedirectURI},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	if resource != "" {
		q.Set("resource", resource)
	}
	rec = w.serve(httptest.NewRequest(http.MethodGet, itUIURL+"/authorize?"+q.Encode(), nil))
	require.Equal(t, http.StatusFound, rec.Code, rec.Body.String())
	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	return loc.Query().Get("error")
}

// signIn runs a client's whole sign-in for resource and returns the token.
func (w credentialsWorld) signIn(t *testing.T, resource string) string {
	t.Helper()
	reg := httptest.NewRequest(http.MethodPost, itUIURL+"/register",
		strings.NewReader(`{"client_name":"test client","redirect_uris":["`+itRedirectURI+`"]}`))
	reg.Header.Set("Content-Type", "application/json")
	rec := w.serve(reg)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var client struct {
		ID string `json:"client_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &client))

	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {client.ID},
		"redirect_uri":          {itRedirectURI},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"resource":              {resource},
	}
	rec = w.serve(httptest.NewRequest(http.MethodGet, itUIURL+"/authorize?"+q.Encode(), nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	token := consentTokenValue.FindStringSubmatch(rec.Body.String())
	require.NotNil(t, token, "consent page carries its token")
	q.Set("consent_token", token[1])
	q.Set("decision", "approve")
	rec = w.postForm("/authorize", q, rec.Result().Cookies()...)
	require.Equal(t, http.StatusFound, rec.Code, rec.Body.String())
	back, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)

	rec = w.postForm("/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {back.Query().Get("code")},
		"code_verifier": {verifier},
		"client_id":     {client.ID},
		"redirect_uri":  {itRedirectURI},
		"resource":      {resource},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &issued))
	return issued.AccessToken
}

// Every way of minting lands in the right table with its origin. A store-named
// credential is unbound; the sign-in, the page and the self-serve API create
// only URL-bound credentials.
func TestCredentials_EveryWayOfMintingIsRecorded(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")

	assert.Equal(t, "invalid_target", w.signInRefusal(t, itMCPURL), "a sign-in to the base address is refused")
	token := w.signIn(t, itFilteredURL)
	bound, err := auth.NewBoundCredentialStore(t.Context(), auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	_, cred, err := bound.Verify(t.Context(), token, itFilteredURL)
	require.NoError(t, err)
	assert.Equal(t, auth.OriginSignIn, cred.Origin)
	_, _, err = w.app.credentials.MintNamed(ctx, w.identity(t), "ci runner")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, w.postForm(credentialsMintPath, url.Values{
		"name": {"page runner"}, "tools": {"some"}, "tool_set": {"spec"}, "readonly": {"1"},
	}).Code)
	require.Equal(t, http.StatusCreated, w.postForm("/credentials", url.Values{"resource": {itFilteredURL}}).Code)

	assert.Zero(t, w.count(t, `SELECT count(*) FROM mcp_credential WHERE origin = 'sign_in'`))
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_credential WHERE origin = 'named' AND name = 'ci runner'`))
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_bound_credential WHERE origin = 'named' AND name = 'page runner' AND resource = '`+itFilteredURL+`'`))
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_bound_credential WHERE origin = 'self_serve' AND name IS NULL AND resource = '`+itFilteredURL+`'`))
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_bound_credential WHERE origin = 'sign_in' AND resource = '`+itFilteredURL+`'`))
	assert.Equal(t, 3, w.count(t, `SELECT count(*) FROM mcp_bound_credential`))
	assert.Zero(t, w.count(t, `SELECT count(*) FROM mcp_bound_auth_code`))

	body := w.page(t)
	for _, name := range []string{"Sign-in", "ci runner", "page runner", "Unnamed"} {
		assert.Contains(t, body, ">"+name+"</td>")
	}
	assert.Equal(t, 1, strings.Count(body, `data-krill="credential-unbound"`))
}

// A sign-in naming a filtered /mcp URL issues a token bound to that URL and
// stored only in the bound table.
func TestCredentials_SignInToFilteredURLIsBound(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)

	token := w.signIn(t, itFilteredURL)
	_, _, err := w.app.credentials.Verify(t.Context(), token)
	require.ErrorIs(t, err, auth.ErrInvalidCredential, "the plain store refuses a bound token")
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM mcp_bound_credential`))
	assert.Zero(t, w.count(t, `SELECT count(*) FROM mcp_credential`))
	bound, err := auth.NewBoundCredentialStore(t.Context(), auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	_, _, err = bound.Verify(t.Context(), token, itMCPURL+"/mcp?mode=readonly&personas=spec")
	require.NoError(t, err)
	_, _, err = bound.Verify(t.Context(), token, itMCPURL+"/mcp")
	assert.ErrorIs(t, err, auth.ErrInvalidCredential, "a bound token is refused at another URL")
}

func TestCredentials_RevokingABoundRowRefusesItsTokenAtOnce(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Up())
	w := startCredentialsWorld(t, pool)
	bound, err := auth.NewBoundCredentialStore(t.Context(), auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")
	mine, cred, err := bound.MintBound(ctx, w.identity(t), itFilteredURL)
	require.NoError(t, err)
	itBoundRowLivesAnHour(t, pool, cred.ID.String())
	theirs, foreign, err := bound.MintBound(ctx, "someone else", itMCPURL+"/mcp")
	require.NoError(t, err)
	itBoundRowLivesAnHour(t, pool, foreign.ID.String())

	body := w.page(t)
	assert.Contains(t, body, strings.ReplaceAll(itFilteredURL, "&", "&amp;"))
	assert.NotContains(t, body, foreign.ID.String())

	w.postForm(credentialRevokePath(cred.ID.String()), nil)
	w.postForm(credentialRevokePath(foreign.ID.String()), nil)

	_, _, err = bound.Verify(t.Context(), mine, itFilteredURL)
	assert.ErrorIs(t, err, auth.ErrInvalidCredential)
	_, _, err = bound.Verify(t.Context(), theirs, itMCPURL+"/mcp")
	assert.NoError(t, err, "another user's credential is untouched")
	assert.NotContains(t, w.page(t), cred.ID.String())
}

// A replica that starts before the migration must keep sign-in and the page
// working, and must show bound rows once the table exists. With no bound table,
// a URL-bound creation fails cleanly and never yields an unbound token.
func TestCredentials_StartingBeforeTheMigration(t *testing.T) {
	pool, runner := newCredentialsDB(t)
	require.NoError(t, runner.Migrate(beforeBoundCredentials))
	w := startCredentialsWorld(t, pool)
	ctx := auth.WithPersona(t.Context(), "swarm_operator")

	assert.Equal(t, "invalid_target", w.signInRefusal(t, itMCPURL))
	plainBefore := w.count(t, `SELECT count(*) FROM mcp_credential`)

	page := w.postForm(credentialsMintPath, url.Values{"name": {"ci runner"}, "tools": {"all"}})
	require.Equal(t, http.StatusOK, page.Code)
	assert.NotContains(t, page.Body.String(), "credentials-new-token-value", "no token is shown")
	assert.Contains(t, page.Body.String(), "Could not create the credential.")
	api := w.postForm("/credentials", url.Values{"resource": {itFilteredURL}})
	assert.NotEqual(t, http.StatusCreated, api.Code)
	assert.NotContains(t, api.Body.String(), `"token"`)
	assert.Equal(t, plainBefore, w.count(t, `SELECT count(*) FROM mcp_credential`), "the refused creations store nothing")

	_, _, err := w.app.credentials.MintNamed(ctx, w.identity(t), "ci runner")
	require.NoError(t, err)
	body := w.page(t)
	assert.Contains(t, body, ">ci runner</td>")
	assert.NotContains(t, body, `data-krill="credentials-alert"`)

	require.NoError(t, runner.Up())
	bound, err := auth.NewBoundCredentialStore(t.Context(), auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	_, cred, err := bound.MintBound(ctx, w.identity(t), itMCPURL+"/mcp")
	require.NoError(t, err)
	itBoundRowLivesAnHour(t, pool, cred.ID.String())

	w.signIn(t, itFilteredURL)
	assert.Contains(t, w.page(t), cred.ID.String(), "shown without a restart")
	w.postForm(credentialRevokePath(cred.ID.String()), nil)
	assert.NotContains(t, w.page(t), cred.ID.String())
}

// itBoundRowLivesAnHour gives a bound row an expiry; /mcp refuses bound rows with none.
func itBoundRowLivesAnHour(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	itExec(t, pool, `UPDATE mcp_bound_credential SET expires_at = NOW() + interval '1 hour' WHERE id = $1`, id)
}

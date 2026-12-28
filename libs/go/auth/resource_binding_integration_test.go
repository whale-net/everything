//go:build integration

// Runs only as //libs/go/auth:auth_integration_test (needs Docker); see
// credential_integration_test.go.
package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
	"github.com/whale-net/everything/libs/go/dbtest"
)

// bindingReplicaCaller is a signed-in operator.
type bindingReplicaCaller struct{}

func (bindingReplicaCaller) ResolveCaller(*http.Request) (string, bool) { return "person-1", true }
func (bindingReplicaCaller) ResolveCallerPersona(*http.Request) (string, bool) {
	return "operator", true
}

// Two replicas share one database during a rollout, one with Binding set and
// one without. Neither may turn a bound sign-in into an unbound token.
func TestBindingRollout_ReplicasShareOneDatabase(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: genericCredentialSchema + authCodeSchema + oauthClientSchema + boundSchema + `
		ALTER TABLE mcp_credential ADD COLUMN persona TEXT;
		ALTER TABLE mcp_credential ADD COLUMN origin TEXT;
		ALTER TABLE mcp_auth_code ADD COLUMN persona TEXT;
	`})
	boundCreds, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	boundCodes, err := NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	const resource = "https://mcp.example.com/mcp?personas=spec"
	replica := func(binding *ResourceBinding) (*httptest.Server, *Provider, CredentialStore) {
		mux := http.NewServeMux()
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		p, creds, err := NewPostgresProvider(ctx, PostgresProviderConfig{
			Pool: db.Pool, Issuer: srv.URL, Resource: "https://mcp.example.com",
			Resolver:    bindingReplicaCaller{},
			Credentials: StoreConfig{PersonaColumn: "persona", OriginColumn: "origin"},
			Binding:     binding,
		})
		require.NoError(t, err)
		p.Mount(mux)
		return srv, p, creds
	}
	binding := &ResourceBinding{
		Classify: func(r string) (ResourceKind, string) {
			if r == resource {
				return ResourceBound, r
			}
			return ResourceInvalid, ""
		},
		Credentials: boundCreds,
		AuthCodes:   boundCodes,
	}
	newSrv, newProvider, creds := replica(binding)
	oldSrv, oldProvider, _ := replica(nil)
	assert.Same(t, binding, newProvider.cfg.Binding)
	assert.Nil(t, oldProvider.cfg.Binding)

	const redirectURI = "https://client.example.com/callback"
	client, err := newProvider.cfg.Clients.Register(ctx, oauthex.ClientRegistrationMetadata{RedirectURIs: []string{redirectURI}})
	require.NoError(t, err)
	// The RFC 7636 appendix B example pair.
	const verifier, challenge = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	signIn := func(srv *httptest.Server) string {
		page, err := browser.Get(srv.URL + "/authorize?" + url.Values{
			"response_type": {"code"}, "client_id": {client.ClientID}, "redirect_uri": {redirectURI},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {resource},
		}.Encode())
		require.NoError(t, err)
		resp, err := authtest.Decide(browser, page, "approve")
		require.NoError(t, err)
		defer resp.Body.Close()
		_, query, _ := strings.Cut(resp.Header.Get("Location"), "?")
		q, err := url.ParseQuery(query)
		require.NoError(t, err)
		require.NotEmpty(t, q.Get("code"))
		return q.Get("code")
	}
	exchange := func(srv *httptest.Server, code string) map[string]string {
		resp, err := browser.PostForm(srv.URL+"/token", url.Values{
			"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
			"client_id": {client.ClientID}, "redirect_uri": {redirectURI}, "resource": {resource},
		})
		require.NoError(t, err)
		defer resp.Body.Close()
		var body map[string]string
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		return body
	}

	boundCode := signIn(newSrv)
	assert.Equal(t, "invalid_grant", exchange(oldSrv, boundCode)["error"], "the old replica cannot redeem a bound code")
	token := exchange(newSrv, boundCode)["access_token"]
	require.NotEmpty(t, token)
	_, cred, err := boundCreds.Verify(ctx, token, resource)
	require.NoError(t, err)
	assert.Equal(t, "operator", cred.Persona)
	_, _, err = creds.Verify(ctx, token)
	assert.Equal(t, ErrInvalidCredential, err)

	assert.Equal(t, "invalid_target", exchange(newSrv, signIn(oldSrv))["error"])
	unbound, err := creds.List(ctx, "person-1")
	require.NoError(t, err)
	assert.Empty(t, unbound)

	require.NotEmpty(t, exchange(oldSrv, signIn(oldSrv))["access_token"])
	unbound, err = creds.List(ctx, "person-1")
	require.NoError(t, err)
	require.Len(t, unbound, 1)
	assert.Equal(t, "sign_in", unbound[0].Origin)
}

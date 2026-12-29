//go:build integration

// Hand-made credentials over real Postgres: the Credentials page and the
// self-serve POST /credentials mint only URL-bound credentials that last 30
// days, a refused creation stores nothing, and an unbound credential made
// before this change still works on its original mount. Reuses the URL-bound
// world (ubWorld) from mcp_url_sign_in_integration_test.go. Runs as
// //krill/ui:handmade_credential_integration_test (needs Docker).
package main

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/libs/go/auth"
)

// hmNewToken reads the one-time token from the success alert.
var hmNewToken = regexp.MustCompile(`(?s)value="([^"]+)"\s+aria-label="New credential token"`)

// hmWorld is the URL-bound world with the page's /mcp resolver set as NewApp
// sets it, since the shared world predates the create blade.
func hmWorld(t *testing.T) ubWorld {
	t.Helper()
	w := startURLBoundWorld(t, ubDB(t))
	urls, err := mcpurl.New(w.mcp)
	require.NoError(t, err)
	w.app.mcpURLs = urls
	return w
}

// hmCounts returns the rows in each credential table.
func hmCounts(t *testing.T, w ubWorld) (plain, bound int) {
	t.Helper()
	return ubCount(t, w.pool, `SELECT count(*) FROM mcp_credential`),
		ubCount(t, w.pool, `SELECT count(*) FROM mcp_bound_credential`)
}

// hmIdentity is the identity the dev-mode page and API attribute writes to.
func hmIdentity(t *testing.T, w ubWorld) string {
	t.Helper()
	identity, ok := w.app.operatorEncodedIdentity(httptest.NewRequest(http.MethodGet, "/", nil))
	require.True(t, ok)
	return identity
}

// mintOnPage posts the create blade's form. It returns the response body and
// the token the success alert shows, empty when the creation was refused.
func (w ubWorld) mintOnPage(t *testing.T, form url.Values) (body, token string) {
	t.Helper()
	resp, body := w.postForm(t, w.ui+credentialsMintPath, form)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	if m := hmNewToken.FindStringSubmatch(body); m != nil {
		return body, m[1]
	}
	return body, ""
}

// mintOnAPI posts the self-serve credential API with resource and returns the
// status, the error code of a refusal, and the token of a success.
func (w ubWorld) mintOnAPI(t *testing.T, form url.Values) (status int, errCode, token string) {
	t.Helper()
	resp, body := w.postForm(t, w.ui+"/credentials", form)
	var msg struct {
		Error string `json:"error"`
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &msg), body)
	return resp.StatusCode, msg.Error, msg.Token
}

// apiStatus is the status the API answers a bearer token with.
func (w ubWorld) apiStatus(t *testing.T, token string) int {
	t.Helper()
	resp, _ := w.get(t, w.api+"/products", map[string]string{"Authorization": "Bearer " + token})
	return resp.StatusCode
}

// The page refuses a choice that names no URL, keeping the typed name and
// storing nothing; the API refuses any resource but one /mcp URL.
func TestHandMadeRefusedCreationsStoreNothing(t *testing.T) {
	w := hmWorld(t)
	_, existing := w.mintOnPage(t, url.Values{"name": {"existing"}, "tools": {"all"}})
	require.NotEmpty(t, existing)
	plain, bound := hmCounts(t, w)
	require.Equal(t, 1, bound)

	for _, tc := range []struct {
		name string
		form url.Values
		want string
	}{
		{"no choice", url.Values{"name": {"ci-runner"}}, "Choose which tools this credential can use."},
		{"all tools unpicked", url.Values{"name": {"ci-runner"}, "tools": {"some"}}, "Choose at least one tool set, or All tools."},
		{"unknown tool set", url.Values{"name": {"ci-runner"}, "tools": {"some"}, "tool_set": {"admin"}}, "Choose tool sets from spec, design, work and ops."},
		{"unknown choice", url.Values{"name": {"ci-runner"}, "tools": {"mcp"}}, "Choose which tools this credential can use."},
		{"no name", url.Values{"tools": {"all"}}, "Enter a name for this credential."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, token := w.mintOnPage(t, tc.form)
			assert.Empty(t, token, "a refused creation shows no token")
			assert.Contains(t, body, tc.want)
			assert.NotContains(t, body, "credentials-new-token-value")
			if tc.form.Get("name") != "" {
				assert.Contains(t, body, "ci-runner", "the typed name is kept")
			}
		})
	}

	for _, tc := range []struct {
		name  string
		form  url.Values
		query string
		code  string
	}{
		{"no resource", url.Values{}, "", "resource_missing"},
		{"the base address", url.Values{"resource": {w.mcp}}, "", "resource_not_bound"},
		{"an original mount", url.Values{"resource": {w.mcp + "/mcp/spec"}}, "", "resource_not_bound"},
		{"an unknown filter", url.Values{"resource": {w.mcp + "/mcp?personas=admin"}}, "", "resource_not_bound"},
		{"a foreign host", url.Values{"resource": {"https://evil.test/mcp?mode=readonly"}}, "", "resource_not_bound"},
		{"two resources", url.Values{"resource": {w.mcp + "/mcp", w.mcp + "/mcp?mode=readonly"}}, "", "resource_repeated"},
		{"resource in the query", url.Values{}, "?resource=" + url.QueryEscape(w.mcp+"/mcp"), "resource_in_query"},
	} {
		t.Run("api "+tc.name, func(t *testing.T) {
			resp, body := w.postForm(t, w.ui+"/credentials"+tc.query, tc.form)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
			assert.Contains(t, body, `"error":"`+tc.code+`"`)
			assert.NotContains(t, body, `"token"`)
		})
	}

	gotPlain, gotBound := hmCounts(t, w)
	assert.Equal(t, plain, gotPlain, "plain credential rows are unchanged")
	assert.Equal(t, bound, gotBound, "bound credential rows are unchanged")
}

// A credential created on the page or through the API lists tools at its own
// URL, and is refused at every other filter, at the original mounts and on the API.
func TestHandMadeCreatedCredentialWorksOnlyAtItsURL(t *testing.T) {
	w := hmWorld(t)
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"

	// A submitted URL string is never read: only the tool choice names the URL.
	body, token := w.mintOnPage(t, url.Values{
		"name":     {"work reader"},
		"tools":    {"some"},
		"tool_set": {"work"},
		"readonly": {"1"},
		"url":      {w.mcp + "/mcp/spec"},
	})
	require.NotEmpty(t, token, body)
	assert.Contains(t, body, html.EscapeString(canonical), "the alert shows the URL")
	assert.Contains(t, body, `data-krill="credentials-new-token-expires"`, "the alert shows the expiry")

	names, status := w.toolNames(t, canonical, token)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, names, "get_task")
	assert.NotContains(t, names, "claim_task", "read-only mode lists no write tool")

	for _, target := range []string{
		w.mcp + "/mcp",
		w.mcp + "/mcp?personas=work",
		w.mcp + "/mcp?personas=spec&mode=readonly",
		w.mcp + "/mcp/spec",
		w.mcp + "/mcp/design",
		w.mcp + "/mcp/work",
		w.mcp + "/mcp/ops",
	} {
		_, status := w.toolNames(t, target, token)
		assert.Equal(t, http.StatusUnauthorized, status, "page credential at %s", target)
	}
	assert.Equal(t, http.StatusUnauthorized, w.apiStatus(t, token), "the API refuses an MCP credential")

	// The same URL minted through the self-serve API works at that URL alone.
	status, code, apiToken := w.mintOnAPI(t, url.Values{"resource": {canonical}})
	require.Equal(t, http.StatusCreated, status, code)
	_, toolStatus := w.toolNames(t, canonical, apiToken)
	assert.Equal(t, http.StatusOK, toolStatus, "API credential lists tools at its URL")
	_, toolStatus = w.toolNames(t, w.mcp+"/mcp?personas=work", apiToken)
	assert.Equal(t, http.StatusUnauthorized, toolStatus)

	assert.Equal(t, 2, ubCount(t, w.pool, `SELECT count(*) FROM mcp_bound_credential WHERE resource = $1`, canonical))
	plain, _ := hmCounts(t, w)
	assert.Zero(t, plain, "no hand-made credential is unbound")

	_, page := w.get(t, w.ui+credentialsPath, map[string]string{"HX-Request": "true"})
	assert.Contains(t, page, html.EscapeString(canonical), "the list shows the URL")
	assert.Contains(t, page, `data-krill="credential-expires-at"`, "the list shows the expiry")
}

// A credential is refused 30 days after creation, drops off the list, and its
// name is free again. A credential with no recorded expiry is refused too.
func TestHandMadeCredentialExpiresAfterThirtyDays(t *testing.T) {
	w := hmWorld(t)
	ctx := t.Context()
	all := w.mcp + "/mcp"

	_, token := w.mintOnPage(t, url.Values{"name": {"nightly"}, "tools": {"all"}})
	require.NotEmpty(t, token)
	_, status := w.toolNames(t, all, token)
	require.Equal(t, http.StatusOK, status)

	var id string
	require.NoError(t, w.pool.QueryRow(ctx, `SELECT id::text FROM mcp_bound_credential WHERE name = 'nightly'`).Scan(&id))
	var lifetimeSeconds int64
	require.NoError(t, w.pool.QueryRow(ctx,
		`SELECT EXTRACT(EPOCH FROM (expires_at - created_at))::bigint FROM mcp_bound_credential WHERE id = $1`, id,
	).Scan(&lifetimeSeconds))
	assert.Equal(t, int64(30*24*60*60), lifetimeSeconds, "expires 30 days after creation")

	// Move the stored timestamps so the credential was created 31 days ago.
	_, err := w.pool.Exec(ctx,
		`UPDATE mcp_bound_credential SET created_at = created_at - INTERVAL '31 days', expires_at = expires_at - INTERVAL '31 days' WHERE id = $1`, id)
	require.NoError(t, err)

	_, status = w.toolNames(t, all, token)
	assert.Equal(t, http.StatusUnauthorized, status, "refused past 30 days")
	assert.Equal(t, http.StatusUnauthorized, w.apiStatus(t, token))
	_, page := w.get(t, w.ui+credentialsPath, map[string]string{"HX-Request": "true"})
	assert.NotContains(t, page, id, "an expired credential is not listed")

	body, reused := w.mintOnPage(t, url.Values{"name": {"nightly"}, "tools": {"all"}})
	require.NotEmpty(t, reused, "the expired credential's name is free: "+body)
	assert.NotContains(t, body, "already named")
	_, status = w.toolNames(t, all, reused)
	assert.Equal(t, http.StatusOK, status, "the new credential works")

	_, page = w.get(t, w.ui+credentialsPath, map[string]string{"HX-Request": "true"})
	assert.Contains(t, page, "nightly")
	assert.NotContains(t, page, id, "still only the new row")

	// A bound credential with no recorded expiry is refused.
	_, err = w.pool.Exec(ctx, `UPDATE mcp_bound_credential SET expires_at = NULL WHERE name = 'nightly' AND revoked_at IS NULL`)
	require.NoError(t, err)
	_, status = w.toolNames(t, all, reused)
	assert.Equal(t, http.StatusUnauthorized, status, "no recorded expiry is refused")
}

// A credential minted before this change, unbound, keeps working on its
// original mount, and the page still lists it.
func TestHandMadeExistingUnboundCredentialStillWorksOnItsMount(t *testing.T) {
	w := hmWorld(t)
	ctx := t.Context()
	plain, err := auth.NewCredentialStore(ctx, auth.StoreConfig{Pool: w.pool, PersonaColumn: "persona"})
	require.NoError(t, err)
	raw, _, err := plain.Mint(auth.WithPersona(ctx, "swarm_operator"), hmIdentity(t, w))
	require.NoError(t, err)

	for target, tool := range map[string]string{
		w.mcp + "/mcp/spec": "get_product_slice",
		w.mcp + "/mcp/work": "claim_task",
	} {
		names, status := w.toolNames(t, target, raw)
		require.Equal(t, http.StatusOK, status, target)
		assert.Contains(t, names, tool, target)
	}

	signed := w.signIn(t, "")
	names, status := w.toolNames(t, w.mcp+"/mcp/design", signed.token)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, names, "get_scope")

	plainCount, boundCount := hmCounts(t, w)
	assert.Equal(t, 2, plainCount, "the unbound credential and the unbound sign-in are the plain rows")
	assert.Zero(t, boundCount, "no unbound sign-in makes a bound row")

	_, page := w.get(t, w.ui+credentialsPath, map[string]string{"HX-Request": "true"})
	assert.Contains(t, page, `data-krill="credential-unbound"`)

	// Creating a hand-made credential now still names a URL and stays bound.
	_, token := w.mintOnPage(t, url.Values{"name": {"after"}, "tools": {"all"}})
	require.NotEmpty(t, token)
	plainCount, _ = hmCounts(t, w)
	assert.Equal(t, 2, plainCount, "no new unbound row is made")
}

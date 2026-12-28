package auth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// consentFixture is a signed-in caller and a valid authorize request.
func consentFixture(t *testing.T, redirectURI, clientName string) (*authTestServer, url.Values) {
	t.Helper()
	ts := newAuthTestServer(t, nil)
	ts.resolver.identity, ts.resolver.ok = "person-1", true
	client, err := ts.clients.Register(t.Context(), oauthex.ClientRegistrationMetadata{
		RedirectURIs: []string{redirectURI},
		ClientName:   clientName,
	})
	require.NoError(t, err)
	_, challenge := genPKCEPair(t)
	return ts, url.Values{
		"response_type":         {"code"},
		"client_id":             {client.ClientID},
		"redirect_uri":          {redirectURI},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"st"},
	}
}

func (ts *authTestServer) issuedCodes(t *testing.T) int {
	t.Helper()
	mem, ok := ts.provider.cfg.AuthCodes.(*memoryAuthCodeStore)
	require.True(t, ok)
	return len(mem.codes)
}

func (ts *authTestServer) postAuthorize(t *testing.T, form url.Values, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.srv.URL+"/authorize", strings.NewReader(form.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := ts.client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(b)
}

// A signed-in user following an attacker's link gets a page, never a code.
func TestConsent_CraftedLinkIssuesNothing(t *testing.T) {
	ts, params := consentFixture(t, "https://attacker.example.com/cb", "Claude Code")

	resp := ts.doAuthorize(t, params)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"))
	assert.Zero(t, ts.issuedCodes(t))
	body := readBody(t, resp)
	assert.Contains(t, body, "attacker.example.com", "the real destination must be visible")
	assert.Contains(t, body, "An app calling itself")
	assert.Contains(t, body, "alert-warning")
}

// decision=approve in the link itself must not count as consent.
func TestConsent_GetCannotApprove(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb", "App")
	page := ts.doAuthorize(t, params)
	form, err := authtest.ConsentForm(page)
	require.NoError(t, err)
	form.Set("decision", "approve")

	req, err := http.NewRequest(http.MethodGet, ts.authorizeURL(form), nil)
	require.NoError(t, err)
	req.AddCookie(page.Cookies()[0])
	resp, err := ts.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Zero(t, ts.issuedCodes(t))
}

func TestConsent_ForgedPostIssuesNothing(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb", "App")
	page := ts.doAuthorize(t, params)
	cookie := page.Cookies()[0]
	other := strings.Repeat("ab", 32)

	cases := map[string]struct {
		token    string
		decision string
		cookies  []*http.Cookie
	}{
		"no token, no cookie":     {"", "approve", nil},
		"token without cookie":    {cookie.Value, "approve", nil},
		"cookie without token":    {"", "approve", []*http.Cookie{cookie}},
		"mismatched token":        {other, "approve", []*http.Cookie{cookie}},
		"empty cookie and token":  {"", "approve", []*http.Cookie{{Name: cookie.Name, Value: ""}}},
		"valid token, no choice":  {cookie.Value, "", []*http.Cookie{cookie}},
		"valid token, bad choice": {cookie.Value, "yes", []*http.Cookie{cookie}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			form := url.Values{"consent_token": {tc.token}, "decision": {tc.decision}}
			for k, v := range params {
				form[k] = v
			}
			resp := ts.postAuthorize(t, form, tc.cookies...)
			assert.Equal(t, http.StatusForbidden, resp.StatusCode)
			assert.Empty(t, resp.Header.Get("Location"))
			assert.Zero(t, ts.issuedCodes(t))
			_, err := authtest.ConsentForm(resp)
			assert.NoError(t, err, "the user must get a usable page, not a dead end")
		})
	}
}

func TestConsent_DenyReturnsAccessDenied(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb", "App")

	resp, err := authtest.Decide(ts.client, ts.doAuthorize(t, params), "deny")
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "access_denied", loc.Query().Get("error"))
	assert.Equal(t, "st", loc.Query().Get("state"))
	assert.Zero(t, ts.issuedCodes(t))
}

// An approved form is still validated: the redirect cannot be swapped.
func TestConsent_ApprovedPostRevalidates(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb", "App")
	page := ts.doAuthorize(t, params)
	form, err := authtest.ConsentForm(page)
	require.NoError(t, err)
	form.Set("decision", "approve")
	form.Set("redirect_uri", "https://attacker.example.com/cb")

	resp := ts.postAuthorize(t, form, page.Cookies()...)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"))
	assert.Zero(t, ts.issuedCodes(t))
}

func TestConsent_SessionEndedWhilePageOpen_ReturnsToSignIn(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb", "App")
	ts.provider.cfg.SignInURL = "https://app.example.com/login"
	page := ts.doAuthorize(t, params)
	ts.resolver.ok = false

	resp, err := authtest.Decide(ts.client, page, "approve")
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	next, err := url.Parse(loc.Query().Get("next"))
	require.NoError(t, err)
	assert.Equal(t, "/authorize", next.Path)
	assert.Equal(t, params, next.Query(), "the original request returns, without the consent fields")
}

func TestConsent_ParallelTabsShareOneToken(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb", "App")
	first := ts.doAuthorize(t, params)

	req, err := http.NewRequest(http.MethodGet, ts.authorizeURL(params), nil)
	require.NoError(t, err)
	req.AddCookie(first.Cookies()[0])
	second, err := ts.client.Do(req)
	require.NoError(t, err)
	defer second.Body.Close()
	assert.Empty(t, second.Cookies(), "a second tab must not replace the first tab's token")

	resp, err := authtest.Decide(ts.client, first, "approve")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusFound, resp.StatusCode)
}

func TestConsent_PageHeadersAndCookie(t *testing.T) {
	ts, params := consentFixture(t, "http://127.0.0.1:5000/cb", "App")
	resp := ts.doAuthorize(t, params)

	csp := resp.Header.Get("Content-Security-Policy")
	assert.Contains(t, csp, "default-src 'none'")
	assert.Contains(t, csp, "frame-ancestors 'none'")
	assert.NotContains(t, csp, "script-src")
	assert.Equal(t, "DENY", resp.Header.Get("X-Frame-Options"))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	body := readBody(t, resp)
	assert.NotContains(t, body, "<script")
	assert.Contains(t, body, "This computer")

	// On https the cookie carries the __Host- prefix and its required flags.
	ts.provider.cfg.Issuer = "https://app.example.com"
	rec := httptest.NewRecorder()
	ts.provider.handleAuthorize(rec, httptest.NewRequest(http.MethodGet, "/authorize?"+params.Encode(), nil))
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	c := cookies[0]
	assert.Equal(t, "__Host-mcp_consent", c.Name)
	assert.True(t, c.Secure && c.HttpOnly)
	assert.Equal(t, "/", c.Path)
	assert.Empty(t, c.Domain)
	assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
}

func TestConsent_HostileClientNameIsInert(t *testing.T) {
	ts, params := consentFixture(t, "https://client.example.com/cb",
		"<script>x</script>\u202e"+strings.Repeat("A", 500))
	body := readBody(t, ts.doAuthorize(t, params))
	assert.NotContains(t, body, "<script")
	assert.NotContains(t, body, "\u202e")
	assert.NotContains(t, body, strings.Repeat("A", 100))
}

func TestDescribeRedirect(t *testing.T) {
	cases := map[string]struct {
		dest  string
		local bool
	}{
		"http://localhost:1234/cb":         {"localhost:1234", true},
		"http://[::1]:9/cb":                {"[::1]:9", true},
		"https://client.example.com/cb":    {"client.example.com", false},
		"https://claude.ai@evil.example/x": {"evil.example", false},
		"https://localhost.evil.example/x": {"localhost.evil.example", false},
		"https://\u0441laude.ai/cb":        {`\u0441laude.ai`, false},
		"cursor://anysphere.mcp/cb":        {"cursor://", false},
	}
	for uri, want := range cases {
		dest, local := describeRedirect(uri)
		assert.Equal(t, want.dest, dest, uri)
		assert.Equal(t, want.local, local, uri)
	}
}

package auth

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// resourceQueryCases are POST URL queries that name a resource, or might.
var resourceQueryCases = map[string]struct {
	query     string
	malformed bool
}{
	"bound":              {query: "resource=" + url.QueryEscape(bindingBoundURL)},
	"unbound":            {query: "resource=" + url.QueryEscape(bindingUnboundURL)},
	"invalid":            {query: "resource=" + url.QueryEscape(bindingInvalidURL)},
	"repeated":           {query: "resource=" + url.QueryEscape(bindingBoundURL) + "&resource=" + url.QueryEscape(bindingBoundURL)},
	"empty":              {query: "resource="},
	"no equals sign":     {query: "resource"},
	"after another key":  {query: "x=1&resource=" + url.QueryEscape(bindingBoundURL)},
	"encoded key":        {query: "%72esourc%65=" + url.QueryEscape(bindingBoundURL)},
	"bad escape":         {query: "resource=%zz", malformed: true},
	"semicolon":          {query: "resource=" + url.QueryEscape(bindingBoundURL) + ";x", malformed: true},
	"bad escape, no key": {query: "x=%zz", malformed: true},
}

// resourceQueryBodies are the resources the form body names alongside. Against
// the "bound" query they are absent, equal, and different.
var resourceQueryBodies = map[string][]string{
	"none in body": nil, "bound in body": {bindingBoundURL}, "unbound in body": {bindingUnboundURL},
}

func forEachResourceQuery(t *testing.T, run func(t *testing.T, query string, malformed bool, body []string)) {
	for name, tc := range resourceQueryCases {
		for bodyName, body := range resourceQueryBodies {
			t.Run(name+", "+bodyName, func(t *testing.T) { run(t, tc.query, tc.malformed, body) })
		}
	}
}

func postWithQuery(t *testing.T, f *bindingFixture, path, query string, form url.Values, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.srv.URL+path+"?"+query, strings.NewReader(form.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := f.client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// approvedConsent opens the consent page and returns its form, approved.
func approvedConsent(t *testing.T, f *bindingFixture, resources ...string) (url.Values, []*http.Cookie) {
	t.Helper()
	page := f.doAuthorize(t, f.authorizeParams(resources...))
	form, err := authtest.ConsentForm(page)
	require.NoError(t, err)
	form.Set("decision", "approve")
	return form, page.Cookies()
}

func assertNothingStored(t *testing.T, f *bindingFixture) {
	t.Helper()
	unboundCodes, boundCodes := f.codes(t)
	assert.Zero(t, unboundCodes, "unbound codes")
	assert.Zero(t, boundCodes, "bound codes")
	unboundTokens, boundTokens := f.tokens(t)
	assert.Zero(t, unboundTokens, "unbound tokens")
	assert.Empty(t, boundTokens, "bound tokens")
}

func TestResourceQueryAuthorize_Refused(t *testing.T) {
	forEachResourceQuery(t, func(t *testing.T, query string, _ bool, body []string) {
		f := newBindingFixture(t, nil)
		form, cookies := approvedConsent(t, f, body...)
		assertAuthorizeRefused(t, f, postWithQuery(t, f, "/authorize", query, form, cookies...), "invalid_target")
		assertNothingStored(t, f)
	})
}

// The refusal must outlast a new sign-in, or the user would come back to a
// request that no longer names a resource.
func TestResourceQueryAuthorize_RefusedAfterSessionEnded(t *testing.T) {
	forEachResourceQuery(t, func(t *testing.T, query string, _ bool, body []string) {
		f := newBindingFixture(t, func(cfg *ProviderConfig) { cfg.SignInURL = "https://login.example.com/in" })
		form, cookies := approvedConsent(t, f, body...)

		f.resolver.ok = false
		resp := postWithQuery(t, f, "/authorize", query, form, cookies...)
		require.Equal(t, http.StatusFound, resp.StatusCode)
		signIn, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		require.Equal(t, "login.example.com", signIn.Host)
		assertNothingStored(t, f)

		f.resolver.ok = true
		returned, err := f.client.Get(signIn.Query().Get(f.provider.cfg.SignInReturnParam))
		require.NoError(t, err)
		defer returned.Body.Close()
		assertAuthorizeRefused(t, f, returned, "invalid_target")
		assertNothingStored(t, f)
	})
}

func TestResourceQueryAuthorize_NeverRedirectsToUnvalidatedURI(t *testing.T) {
	spoiled := map[string]func(form url.Values){
		"unregistered redirect": func(form url.Values) { form.Set("redirect_uri", "https://other.example.com/cb") },
		"no redirect":           func(form url.Values) { form.Del("redirect_uri") },
		"unknown client":        func(form url.Values) { form.Set("client_id", "someone-else") },
	}
	for name, spoil := range spoiled {
		t.Run(name, func(t *testing.T) {
			forEachResourceQuery(t, func(t *testing.T, query string, _ bool, body []string) {
				f := newBindingFixture(t, nil)
				form, cookies := approvedConsent(t, f, body...)
				spoil(form)
				resp := postWithQuery(t, f, "/authorize", query, form, cookies...)
				assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
				assert.Empty(t, resp.Header.Get("Location"))
				assertNothingStored(t, f)
			})
		})
	}
}

// The code is granted for whatever the body names, so an exchange is refused
// for its query alone. Retrying without the query must not yield a token.
func TestResourceQueryToken_RefusedAndCodeUsedUp(t *testing.T) {
	forEachResourceQuery(t, func(t *testing.T, query string, _ bool, body []string) {
		f := newBindingFixture(t, nil)
		code := f.signIn(t, body...)

		resp := postWithQuery(t, f, "/token", query, f.tokenForm(code, body...))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Equal(t, map[string]any{"error": "invalid_target"}, decodeJSONBody(t, resp))
		assertNothingStored(t, f)

		retry := f.doToken(t, f.tokenForm(code, body...))
		assert.Equal(t, http.StatusBadRequest, retry.StatusCode)
		assert.Equal(t, map[string]any{"error": "invalid_grant"}, decodeJSONBody(t, retry))
		assertNothingStored(t, f)
	})
}

func TestResourceQueryToken_BadCodeStaysInvalidGrant(t *testing.T) {
	spoiled := map[string]func(form url.Values){
		"unknown code":   func(form url.Values) { form.Set("code", "never-issued") },
		"wrong verifier": func(form url.Values) { form.Set("code_verifier", "wrong") },
		"wrong client":   func(form url.Values) { form.Set("client_id", "someone-else") },
		"wrong redirect": func(form url.Values) { form.Set("redirect_uri", "https://other.example.com/cb") },
	}
	for name, spoil := range spoiled {
		t.Run(name, func(t *testing.T) {
			forEachResourceQuery(t, func(t *testing.T, query string, _ bool, body []string) {
				f := newBindingFixture(t, nil)
				form := f.tokenForm(f.signIn(t, body...), body...)
				spoil(form)
				resp := postWithQuery(t, f, "/token", query, form)
				assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
				assert.Equal(t, "{\"error\":\"invalid_grant\"}\n", readRawBody(t, resp))
				unbound, bound := f.tokens(t)
				assert.Zero(t, unbound)
				assert.Empty(t, bound)
			})
		})
	}
}

// Only a resource is refused: other query parameters are still ignored.
func TestResourceQuery_OtherParametersAreIgnored(t *testing.T) {
	f := newBindingFixture(t, nil)
	form, cookies := approvedConsent(t, f, bindingBoundURL)
	const query = "x=1&Resource=y&resources=z"
	code := bindingLocation(t, postWithQuery(t, f, "/authorize", query, form, cookies...)).Get("code")
	require.NotEmpty(t, code)
	resp := postWithQuery(t, f, "/token", query, f.tokenForm(code))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	unbound, bound := f.tokens(t)
	assert.Zero(t, unbound)
	assert.Len(t, bound, 1)
}

// Without Binding a well-formed query is ignored, and a malformed one is a
// malformed request that leaves the code usable.
func TestResourceQuery_BindingNilIsUnchanged(t *testing.T) {
	forEachResourceQuery(t, func(t *testing.T, query string, malformed bool, body []string) {
		f := newBindingFixture(t, func(cfg *ProviderConfig) { cfg.Binding = nil })
		form, cookies := approvedConsent(t, f, body...)
		resp := postWithQuery(t, f, "/authorize", query, form, cookies...)
		var code string
		if malformed {
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Equal(t, "auth: invalid form\n", readRawBody(t, resp))
			assertNothingStored(t, f)
			code = f.signIn(t, body...)
		} else {
			code = bindingLocation(t, resp).Get("code")
			require.NotEmpty(t, code)
		}

		resp = postWithQuery(t, f, "/token", query, f.tokenForm(code, body...))
		if malformed {
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Equal(t, map[string]any{"error": "invalid_request"}, decodeJSONBody(t, resp))
			assertUnboundOnly(t, f, 1, 0)
			resp = f.doToken(t, f.tokenForm(code, body...))
		}
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assertUnboundOnly(t, f, 0, 1)
	})
}

func assertUnboundOnly(t *testing.T, f *bindingFixture, codes, tokens int) {
	t.Helper()
	unboundCodes, boundCodes := f.codes(t)
	assert.Equal(t, codes, unboundCodes)
	assert.Zero(t, boundCodes)
	unboundTokens, boundTokens := f.tokens(t)
	assert.Equal(t, tokens, unboundTokens)
	assert.Empty(t, boundTokens)
}

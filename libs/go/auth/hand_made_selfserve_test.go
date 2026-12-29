package auth

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// handMadeSelfServeFixture is POST /credentials with HandMadeLifetime set. It
// owns both credential stores so a test can compare their rows before and
// after a refused request.
type handMadeSelfServeFixture struct {
	srv      *httptest.Server
	resolver *personaResolver
	generic  *selfServeFakeStore
	bound    *authtest.BoundCredentialStore
}

func newHandMadeSelfServeFixture(t *testing.T) *handMadeSelfServeFixture {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	f := &handMadeSelfServeFixture{
		srv: srv,
		resolver: &personaResolver{
			stubResolver: stubResolver{identity: "person-1", ok: true}, persona: "operator", personaOK: true,
		},
		generic: newSelfServeFakeStore(),
		bound:   authtest.NewBoundCredentialStore(),
	}
	p, err := NewProvider(ProviderConfig{
		Issuer:      srv.URL,
		Resource:    srv.URL + testResourcePath,
		Resolver:    f.resolver,
		Credentials: f.generic,
		Binding: &ResourceBinding{
			Classify:         bindingTestClassify,
			Credentials:      f.bound,
			AuthCodes:        NewMemoryBoundAuthCodeStore(),
			HandMadeLifetime: handMadeTestLifetime,
		},
	})
	require.NoError(t, err)
	require.NoError(t, p.MountSelfServe(mux))
	return f
}

// seed gives the caller one row in each table, so "unchanged" means something.
func (f *handMadeSelfServeFixture) seed(t *testing.T) {
	t.Helper()
	_, _, err := f.generic.Mint(t.Context(), "person-1")
	require.NoError(t, err)
	_, _, err = f.bound.MintBound(WithPersona(t.Context(), "operator"), "person-1", bindingBoundURL)
	require.NoError(t, err)
}

// rows returns both tables' rows for the caller.
func (f *handMadeSelfServeFixture) rows(t *testing.T) ([]Credential, []BoundCredential) {
	t.Helper()
	generic, err := f.generic.List(t.Context(), "person-1")
	require.NoError(t, err)
	bound, err := f.bound.List(t.Context(), "person-1")
	require.NoError(t, err)
	return generic, bound
}

func (f *handMadeSelfServeFixture) post(t *testing.T, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.srv.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.srv.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func handMadeResponseBytes(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return b
}

func TestHandMadeSelfServe_RefusalsStoreNothing(t *testing.T) {
	bound := url.QueryEscape(bindingBoundURL)
	cases := map[string]struct {
		setup  func(f *handMadeSelfServeFixture)
		path   string
		body   string
		status int
		code   string
	}{
		"no resource":        {path: selfServeCredentialsPath, body: "", status: http.StatusBadRequest, code: "resource_missing"},
		"empty resource":     {path: selfServeCredentialsPath, body: "resource=", status: http.StatusBadRequest, code: "resource_missing"},
		"repeated resource":  {path: selfServeCredentialsPath, body: "resource=" + bound + "&resource=" + bound, status: http.StatusBadRequest, code: "resource_repeated"},
		"resource in query":  {path: selfServeCredentialsPath + "?resource=" + bound, body: "resource=" + bound, status: http.StatusBadRequest, code: "resource_in_query"},
		"unparseable query":  {path: selfServeCredentialsPath + "?%zz", body: "resource=" + bound, status: http.StatusBadRequest, code: "resource_in_query"},
		"malformed body":     {path: selfServeCredentialsPath, body: "resource=%zz", status: http.StatusBadRequest, code: "invalid_body"},
		"unbound /mcp/spec":  {path: selfServeCredentialsPath, body: "resource=" + url.QueryEscape(bindingUnboundURL), status: http.StatusBadRequest, code: "resource_not_bound"},
		"invalid filter":     {path: selfServeCredentialsPath, body: "resource=" + url.QueryEscape(bindingInvalidURL), status: http.StatusBadRequest, code: "resource_not_bound"},
		"server base URL":    {path: selfServeCredentialsPath, body: "resource=" + url.QueryEscape("__BASE__"), status: http.StatusBadRequest, code: "resource_not_bound"},
		"original mount URL": {path: selfServeCredentialsPath, body: "resource=" + url.QueryEscape("__MOUNT__"), status: http.StatusBadRequest, code: "resource_not_bound"},
		"no persona": {
			setup:  func(f *handMadeSelfServeFixture) { f.resolver.personaOK = false },
			path:   selfServeCredentialsPath,
			body:   "resource=" + bound,
			status: http.StatusForbidden,
			code:   "access_denied",
		},
		"unresolved caller": {
			setup:  func(f *handMadeSelfServeFixture) { f.resolver.ok = false },
			path:   selfServeCredentialsPath,
			body:   "resource=" + bound,
			status: http.StatusUnauthorized,
			code:   "unauthenticated",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newHandMadeSelfServeFixture(t)
			f.seed(t)
			if tc.setup != nil {
				tc.setup(f)
			}
			body := strings.NewReplacer("__BASE__", f.srv.URL, "__MOUNT__", f.srv.URL+testResourcePath).Replace(tc.body)
			genericBefore, boundBefore := f.rows(t)

			resp := f.post(t, tc.path, body)
			raw := handMadeResponseBytes(t, resp)

			require.Equal(t, tc.status, resp.StatusCode, string(raw))
			var got struct {
				Error string `json:"error"`
			}
			require.NoError(t, json.Unmarshal(raw, &got), string(raw))
			assert.Equal(t, tc.code, got.Error)
			assert.NotContains(t, string(raw), "token", "a refusal must not carry a token")

			genericAfter, boundAfter := f.rows(t)
			assert.Equal(t, genericBefore, genericAfter, "the unbound table must not change")
			assert.Equal(t, boundBefore, boundAfter, "the bound table must not change")
		})
	}
}

func TestHandMadeSelfServe_SuccessStoresOneBoundCredentialWithExpiry(t *testing.T) {
	f := newHandMadeSelfServeFixture(t)
	before := time.Now()

	resp := f.post(t, selfServeCredentialsPath, "resource="+url.QueryEscape(bindingBoundSpelling))
	raw := handMadeResponseBytes(t, resp)
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(raw))

	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	token, ok := got["token"].(string)
	require.True(t, ok, "the response carries the token once")
	assert.NotEmpty(t, token)
	assert.Equal(t, bindingBoundURL, got["resource"], "the URL is returned in its canonical spelling")
	assert.NotContains(t, got, "refresh_token", "a hand-made credential has no renewal token")

	expiresAt, err := time.Parse(time.RFC3339, got["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, before.Add(handMadeTestLifetime), expiresAt, time.Minute)

	generic, bound := f.rows(t)
	assert.Empty(t, generic, "a hand-made creation writes only the bound table")
	require.Len(t, bound, 1)
	assert.Equal(t, OriginSelfServe, bound[0].Origin)
	assert.Empty(t, bound[0].Name, "self-serve creation takes no name")

	identity, _, err := f.bound.Verify(t.Context(), token, bindingBoundURL)
	require.NoError(t, err)
	assert.Equal(t, "person-1", identity)
}

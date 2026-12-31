package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRequireBoundFixture(t *testing.T) *bindingFixture {
	return newBindingFixture(t, func(cfg *ProviderConfig) { cfg.Binding.RequireBound = true })
}

func TestRequireBound_AuthorizeRefusesAnUnboundSignIn(t *testing.T) {
	for name, resources := range map[string][]string{
		"absent": nil, "empty": {""}, "unbound address": {bindingUnboundURL}, "invalid": {bindingInvalidURL},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRequireBoundFixture(t)
			assertAuthorizeRefused(t, f, f.doAuthorize(t, f.authorizeParams(resources...)), "invalid_target")
		})
	}
}

func TestRequireBound_BoundSignInIsUnchanged(t *testing.T) {
	for name, exchange := range map[string][]string{"no resource": nil, "empty": {""}, "same URL": {bindingBoundSpelling}} {
		t.Run(name, func(t *testing.T) {
			f := newRequireBoundFixture(t)
			resp := f.doToken(t, f.tokenForm(f.signIn(t, bindingBoundSpelling), exchange...))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			unbound, bound := f.tokens(t)
			assert.Zero(t, unbound)
			require.Len(t, bound, 1)
			assert.Equal(t, bindingBoundURL, bound[0].Resource)
		})
	}
}

func TestRequireBound_BoundCodeIsNotExchangedForAnUnboundAddress(t *testing.T) {
	f := newRequireBoundFixture(t)
	resp := f.doToken(t, f.tokenForm(f.signIn(t, bindingBoundURL), bindingUnboundURL))
	assertRequireBoundTokenRefused(t, f, resp)
}

// The code was issued before the setting was turned on.
func TestRequireBound_EarlierUnboundCodeIssuesNoToken(t *testing.T) {
	for name, exchange := range map[string][]string{
		"no resource": nil, "unbound address": {bindingUnboundURL}, "bound URL": {bindingBoundURL},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBindingFixture(t, nil)
			code := f.signIn(t)
			f.provider.cfg.Binding.RequireBound = true
			assertRequireBoundTokenRefused(t, f, f.doToken(t, f.tokenForm(code, exchange...)))
		})
	}
}

func assertRequireBoundTokenRefused(t *testing.T, f *bindingFixture, resp *http.Response) {
	t.Helper()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	var body map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, map[string]string{"error": "invalid_target"}, body)
	unbound, bound := f.tokens(t)
	assert.Zero(t, unbound)
	assert.Empty(t, bound)
}

func TestRequireBound_SelfServeMintsNothing(t *testing.T) {
	f := newRequireBoundFixture(t)
	mux := http.NewServeMux()
	require.NoError(t, f.provider.MountSelfServe(mux))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/credentials", nil))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.JSONEq(t, `{"error":"invalid_target"}`, w.Body.String())
	unbound, bound := f.tokens(t)
	assert.Zero(t, unbound)
	assert.Empty(t, bound)

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/credentials", nil))
	assert.Equal(t, http.StatusOK, w.Code, "listing still works")
}

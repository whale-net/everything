package auth

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// bindingTestClassify is a made-up domain: /mcp is bound with its query
// parameters sorted, /mcp/spec is unbound, everything else is invalid.
func bindingTestClassify(resource string) (ResourceKind, string) {
	u, err := url.Parse(resource)
	if err != nil || u.Scheme != "https" || u.Host != "mcp.example.com" || strings.Contains(u.RawQuery, "bogus") {
		return ResourceInvalid, ""
	}
	switch u.Path {
	case "/mcp":
		u.RawQuery = u.Query().Encode()
		return ResourceBound, u.String()
	case "/mcp/spec":
		return ResourceUnbound, ""
	}
	return ResourceInvalid, ""
}

const (
	bindingBoundSpelling = "https://mcp.example.com/mcp?personas=spec&mode=readonly"
	bindingBoundURL      = "https://mcp.example.com/mcp?mode=readonly&personas=spec"
	bindingWiderURL      = "https://mcp.example.com/mcp"
	bindingUnboundURL    = "https://mcp.example.com/mcp/spec"
	bindingInvalidURL    = "https://mcp.example.com/mcp?bogus=1"
	bindingRedirectURI   = "https://client.example.com/callback"
)

// bindingFixture is a Provider with Binding set, a signed-in operator and a
// registered client.
type bindingFixture struct {
	*authTestServer
	resolver   *personaResolver
	bound      *authtest.BoundCredentialStore
	boundCodes *memoryBoundAuthCodeStore
	clientID   string
	verifier   string
	challenge  string
}

func newBindingFixture(t *testing.T, mutate func(cfg *ProviderConfig)) *bindingFixture {
	t.Helper()
	f := &bindingFixture{
		resolver: &personaResolver{
			stubResolver: stubResolver{identity: "person-1", ok: true}, persona: "operator", personaOK: true,
		},
		bound:      authtest.NewBoundCredentialStore(),
		boundCodes: NewMemoryBoundAuthCodeStore().(*memoryBoundAuthCodeStore),
	}
	f.authTestServer = newAuthTestServer(t, func(cfg *ProviderConfig) {
		cfg.Resolver = f.resolver
		cfg.Binding = &ResourceBinding{Classify: bindingTestClassify, Credentials: f.bound, AuthCodes: f.boundCodes}
		if mutate != nil {
			mutate(cfg)
		}
	})
	f.clientID = f.registerClient(t, bindingRedirectURI).ClientID
	f.verifier, f.challenge = genPKCEPair(t)
	return f
}

func (f *bindingFixture) authorizeParams(resources ...string) url.Values {
	v := url.Values{
		"response_type":         {"code"},
		"client_id":             {f.clientID},
		"redirect_uri":          {bindingRedirectURI},
		"code_challenge":        {f.challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"st"},
	}
	if len(resources) > 0 {
		v["resource"] = resources
	}
	return v
}

func (f *bindingFixture) tokenForm(code string, resources ...string) url.Values {
	v := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {f.verifier},
		"client_id":     {f.clientID},
		"redirect_uri":  {bindingRedirectURI},
	}
	if len(resources) > 0 {
		v["resource"] = resources
	}
	return v
}

// signIn approves a sign-in for resources and returns the code.
func (f *bindingFixture) signIn(t *testing.T, resources ...string) string {
	t.Helper()
	resp := f.approveAuthorize(t, f.authorizeParams(resources...))
	q := bindingLocation(t, resp)
	require.Empty(t, q.Get("error"))
	require.NotEmpty(t, q.Get("code"))
	return q.Get("code")
}

func (f *bindingFixture) codes(t *testing.T) (unbound, bound int) {
	t.Helper()
	return f.issuedCodes(t), len(f.boundCodes.codes)
}

func (f *bindingFixture) tokens(t *testing.T) (unbound int, bound []BoundCredential) {
	t.Helper()
	bound, err := f.bound.List(t.Context(), "person-1")
	require.NoError(t, err)
	return len(f.creds.byToken), bound
}

func bindingLocation(t *testing.T, resp *http.Response) url.Values {
	t.Helper()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "client.example.com", loc.Host)
	return loc.Query()
}

func assertAuthorizeRefused(t *testing.T, f *bindingFixture, resp *http.Response, code string) {
	t.Helper()
	q := bindingLocation(t, resp)
	assert.Equal(t, code, q.Get("error"))
	assert.Equal(t, "st", q.Get("state"))
	assert.Empty(t, q.Get("code"))
	unbound, bound := f.codes(t)
	assert.Zero(t, unbound)
	assert.Zero(t, bound)
}

// ── config ───────────────────────────────────────────────────────────────

func TestResourceBinding_HalfFilledIsRejected(t *testing.T) {
	full := ResourceBinding{
		Classify:    bindingTestClassify,
		Credentials: authtest.NewBoundCredentialStore(),
		AuthCodes:   NewMemoryBoundAuthCodeStore(),
	}
	cases := map[string]func(b *ResourceBinding){
		"":            func(*ResourceBinding) {},
		"Classify":    func(b *ResourceBinding) { b.Classify = nil },
		"Credentials": func(b *ResourceBinding) { b.Credentials = nil },
		"AuthCodes":   func(b *ResourceBinding) { b.AuthCodes = nil },
	}
	for missing, mutate := range cases {
		b := full
		mutate(&b)
		cfg := validProviderConfig()
		cfg.Binding = &b
		p, err := NewProvider(cfg)
		if missing == "" {
			assert.NoError(t, err)
			continue
		}
		assert.ErrorContains(t, err, missing)
		assert.Nil(t, p)
	}
}

// A classifier's unset, unknown or incomplete answer must not grant access.
func TestResourceBinding_UnclearAnswerIsInvalid(t *testing.T) {
	answers := map[string]ResourceKind{"zero": 0, "unknown": 99, "bound without a URL": ResourceBound}
	for name, answer := range answers {
		b := &ResourceBinding{Classify: func(string) (ResourceKind, string) { return answer, "" }}
		kind, _ := b.resolve([]string{"x"})
		assert.Equal(t, ResourceInvalid, kind, name)
	}
}

// ── /authorize ───────────────────────────────────────────────────────────

func TestBindingAuthorize_InvalidTargetBeforeConsent(t *testing.T) {
	cases := map[string][]string{
		"other server":        {"https://other.example.com/mcp"},
		"invalid filter":      {bindingInvalidURL},
		"not a URL":           {"nonsense"},
		"two bound":           {bindingBoundURL, bindingWiderURL},
		"same one twice":      {bindingBoundURL, bindingBoundURL},
		"unbound then bound":  {bindingUnboundURL, bindingBoundURL},
		"empty then bound":    {"", bindingBoundURL},
		"two unbound entries": {bindingUnboundURL, bindingUnboundURL},
	}
	for name, resources := range cases {
		t.Run("GET "+name, func(t *testing.T) {
			f := newBindingFixture(t, nil)
			assertAuthorizeRefused(t, f, f.doAuthorize(t, f.authorizeParams(resources...)), "invalid_target")
		})
		// The page was shown for a good resource and the form then changed.
		t.Run("POST "+name, func(t *testing.T) {
			f := newBindingFixture(t, nil)
			page := f.doAuthorize(t, f.authorizeParams(bindingBoundURL))
			form, err := authtest.ConsentForm(page)
			require.NoError(t, err)
			form.Set("decision", "approve")
			form["resource"] = resources
			assertAuthorizeRefused(t, f, f.postAuthorize(t, form, page.Cookies()...), "invalid_target")
		})
	}
}

// A form changed to another served URL binds to the URL it names, never wider.
func TestBindingAuthorize_ChangedFormBindsToWhatItNames(t *testing.T) {
	f := newBindingFixture(t, nil)
	page := f.doAuthorize(t, f.authorizeParams(bindingWiderURL))
	form, err := authtest.ConsentForm(page)
	require.NoError(t, err)
	form.Set("decision", "approve")
	form.Set("resource", bindingBoundSpelling)

	code := bindingLocation(t, f.postAuthorize(t, form, page.Cookies()...)).Get("code")
	saved, err := f.boundCodes.Consume(t.Context(), code)
	require.NoError(t, err)
	assert.Equal(t, bindingBoundURL, saved.Resource)
}

func TestBindingAuthorize_InvalidResourceNeverRedirectsToUnregisteredURI(t *testing.T) {
	f := newBindingFixture(t, nil)
	params := f.authorizeParams(bindingInvalidURL)
	params.Set("redirect_uri", "https://attacker.example.com/cb")
	resp := f.doAuthorize(t, params)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"))
}

func TestBindingAuthorize_BoundCodeGoesOnlyToTheBoundStore(t *testing.T) {
	f := newBindingFixture(t, nil)
	code := f.signIn(t, bindingBoundSpelling)

	unbound, bound := f.codes(t)
	assert.Zero(t, unbound)
	assert.Equal(t, 1, bound)
	saved, err := f.boundCodes.Consume(t.Context(), code)
	require.NoError(t, err)
	assert.Equal(t, bindingBoundURL, saved.Resource, "the canonical spelling is saved")
	assert.Equal(t, "person-1", saved.Identity)
	assert.Equal(t, "operator", saved.Persona)
}

func TestBindingAuthorize_UnboundUsesTheOriginalStore(t *testing.T) {
	for name, resources := range map[string][]string{
		"absent": nil, "empty": {""}, "unbound address": {bindingUnboundURL},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBindingFixture(t, nil)
			f.signIn(t, resources...)
			unbound, bound := f.codes(t)
			assert.Equal(t, 1, unbound)
			assert.Zero(t, bound)
		})
	}
}

// Go drops query pairs it cannot parse, which would hide a requested binding.
func TestBindingAuthorize_UnparseableQueryIsNotTakenAsUnbound(t *testing.T) {
	for _, suffix := range []string{"&resource=" + bindingWiderURL + ";x", "&resource=%zz"} {
		f := newBindingFixture(t, nil)
		resp, err := f.client.Get(f.authorizeURL(f.authorizeParams()) + suffix)
		require.NoError(t, err)
		defer resp.Body.Close()
		assertAuthorizeRefused(t, f, resp, "invalid_request")
	}
}

func TestBindingAuthorize_BoundNeedsAPersona(t *testing.T) {
	f := newBindingFixture(t, nil)
	f.resolver.persona = ""
	assertAuthorizeRefused(t, f, f.doAuthorize(t, f.authorizeParams(bindingBoundURL)), "access_denied")

	f.signIn(t, bindingUnboundURL) // unbound sign-ins do not
}

func TestBindingAuthorize_StoreFailureIssuesNoCode(t *testing.T) {
	f := newBindingFixture(t, func(cfg *ProviderConfig) {
		cfg.Binding.AuthCodes = failingBoundAuthCodes{}
	})
	q := bindingLocation(t, f.approveAuthorize(t, f.authorizeParams(bindingBoundURL)))
	assert.Equal(t, "server_error", q.Get("error"))
	assert.Empty(t, q.Get("code"))
	assert.Zero(t, f.issuedCodes(t), "a failed bound save must not fall back to an unbound code")
}

type failingBoundAuthCodes struct{}

func (failingBoundAuthCodes) Save(context.Context, BoundAuthCode) error { return errors.New("down") }
func (failingBoundAuthCodes) Consume(context.Context, string) (BoundAuthCode, error) {
	return BoundAuthCode{}, errors.New("down")
}

// ── consent page ─────────────────────────────────────────────────────────

func TestBindingConsent_ShowsTheURLBeingGranted(t *testing.T) {
	f := newBindingFixture(t, nil)
	service := func(resources ...string) string {
		resp := f.doAuthorize(t, f.authorizeParams(resources...))
		assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "default-src 'none'")
		m := regexp.MustCompile(`<dt>Service</dt><dd[^>]*>([^<]*)</dd>`).FindStringSubmatch(readBody(t, resp))
		require.Len(t, m, 2)
		return m[1]
	}

	bound := service(bindingBoundSpelling)
	assert.Equal(t, bindingBoundURL, html.UnescapeString(bound))
	assert.Contains(t, bound, "&amp;")
	assert.Equal(t, f.provider.cfg.Resource, html.UnescapeString(service()))
	assert.Equal(t, f.provider.cfg.Resource, html.UnescapeString(service(bindingUnboundURL)))
}

func TestBindingConsent_EscapesTheURL(t *testing.T) {
	f := newBindingFixture(t, func(cfg *ProviderConfig) {
		cfg.Binding.Classify = func(r string) (ResourceKind, string) { return ResourceBound, r }
	})
	body := readBody(t, f.doAuthorize(t, f.authorizeParams(`https://x/"><script>alert(1)</script>`)))
	assert.NotContains(t, body, "<script")
	assert.Contains(t, body, "&lt;script&gt;")
}

// ── /token ───────────────────────────────────────────────────────────────

func TestBindingToken_Exchange(t *testing.T) {
	const minted = "" // the wanted error when a token is issued
	cases := map[string]struct {
		signIn   []string
		exchange []string
		wantErr  string
	}{
		"bound, none named":       {[]string{bindingBoundSpelling}, nil, minted},
		"bound, empty named":      {[]string{bindingBoundSpelling}, []string{""}, minted},
		"bound, same spelling":    {[]string{bindingBoundSpelling}, []string{bindingBoundSpelling}, minted},
		"bound, other spelling":   {[]string{bindingBoundSpelling}, []string{bindingBoundURL}, minted},
		"bound, wider":            {[]string{bindingBoundSpelling}, []string{bindingWiderURL}, "invalid_target"},
		"bound, narrower":         {[]string{bindingWiderURL}, []string{bindingBoundURL}, "invalid_target"},
		"bound, unbound named":    {[]string{bindingBoundSpelling}, []string{bindingUnboundURL}, "invalid_target"},
		"bound, invalid named":    {[]string{bindingBoundSpelling}, []string{bindingInvalidURL}, "invalid_target"},
		"bound, repeated":         {[]string{bindingBoundSpelling}, []string{bindingBoundURL, bindingBoundURL}, "invalid_target"},
		"bound, empties repeated": {[]string{bindingBoundSpelling}, []string{"", ""}, "invalid_target"},
		"unbound, none named":     {nil, nil, minted},
		"unbound, unbound named":  {[]string{bindingUnboundURL}, []string{bindingUnboundURL}, minted},
		"unbound, bound named":    {[]string{bindingUnboundURL}, []string{bindingBoundURL}, "invalid_target"},
		"unbound, invalid named":  {nil, []string{bindingInvalidURL}, "invalid_target"},
		"unbound, repeated":       {nil, []string{bindingUnboundURL, bindingUnboundURL}, "invalid_target"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newBindingFixture(t, nil)
			code := f.signIn(t, tc.signIn...)
			resp := f.doToken(t, f.tokenForm(code, tc.exchange...))
			body := decodeJSONBody(t, resp)
			unbound, bound := f.tokens(t)

			if tc.wantErr != minted {
				assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
				assert.Equal(t, map[string]any{"error": tc.wantErr}, body)
				assert.Zero(t, unbound)
				assert.Empty(t, bound)
				again := f.doToken(t, f.tokenForm(code))
				assert.Equal(t, "invalid_grant", decodeJSONBody(t, again)["error"], "a refused exchange uses the code up")
				return
			}

			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Len(t, body, 2, "only access_token and token_type")
			assert.Equal(t, "Bearer", body["token_type"])
			raw := body["access_token"].(string)
			if kind, _ := f.provider.cfg.Binding.resolve(tc.signIn); kind == ResourceUnbound {
				assert.Equal(t, 1, unbound)
				assert.Empty(t, bound)
				_, _, err := f.creds.Verify(t.Context(), raw)
				assert.NoError(t, err)
				return
			}
			assert.Zero(t, unbound)
			require.Len(t, bound, 1)
			identity, cred, err := f.bound.Verify(t.Context(), raw, bindingBoundURL)
			require.NoError(t, err)
			assert.Equal(t, "person-1", identity)
			assert.Equal(t, "operator", cred.Persona)
			_, _, err = f.bound.Verify(t.Context(), raw, bindingWiderURL)
			assert.Equal(t, ErrInvalidCredential, err)
			_, _, err = f.creds.Verify(t.Context(), raw)
			assert.Equal(t, ErrInvalidCredential, err)
		})
	}
}

// Bad codes get one identical answer, whatever resource the request names.
func TestBindingToken_BadCodesStayInvalidGrant(t *testing.T) {
	cases := map[string]func(t *testing.T, f *bindingFixture, form url.Values){
		"unknown":        func(_ *testing.T, _ *bindingFixture, form url.Values) { form.Set("code", "never-issued") },
		"wrong verifier": func(_ *testing.T, _ *bindingFixture, form url.Values) { form.Set("code_verifier", "wrong") },
		"wrong redirect": func(_ *testing.T, _ *bindingFixture, form url.Values) {
			form.Set("redirect_uri", "https://x.example/cb")
		},
		"wrong client": func(_ *testing.T, _ *bindingFixture, form url.Values) { form.Set("client_id", "someone-else") },
		"replayed": func(t *testing.T, f *bindingFixture, form url.Values) {
			first := url.Values{}
			for k, v := range form {
				first[k] = v
			}
			first.Del("resource")
			require.Equal(t, http.StatusOK, f.doToken(t, first).StatusCode)
		},
		"expired": func(_ *testing.T, f *bindingFixture, _ url.Values) {
			for hash, code := range f.boundCodes.codes {
				code.ExpiresAt = time.Now().Add(-time.Second)
				f.boundCodes.codes[hash] = code
			}
		},
	}
	for name, spoil := range cases {
		for _, resource := range []string{"", bindingBoundURL, bindingWiderURL, bindingInvalidURL} {
			t.Run(name+" "+resource, func(t *testing.T) {
				f := newBindingFixture(t, nil)
				form := f.tokenForm(f.signIn(t, bindingBoundURL), resource)
				spoil(t, f, form)
				resp := f.doToken(t, form)
				assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
				assert.Equal(t, "{\"error\":\"invalid_grant\"}\n", readRawBody(t, resp))
			})
		}
	}
}

func TestBindingToken_UnboundSignInSurvivesBoundStoreOutage(t *testing.T) {
	f := newBindingFixture(t, func(cfg *ProviderConfig) { cfg.Binding.AuthCodes = failingBoundAuthCodes{} })
	resp := f.doToken(t, f.tokenForm(f.signIn(t)))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// ── a replica without Binding sharing the stores ─────────────────────────

func TestBinding_ReplicaWithoutBinding(t *testing.T) {
	f := newBindingFixture(t, nil)
	old := newAuthTestServer(t, func(cfg *ProviderConfig) {
		cfg.Resolver = f.resolver
		cfg.Clients = f.clients
		cfg.AuthCodes = f.provider.cfg.AuthCodes
		cfg.Credentials = f.creds
	})

	t.Run("cannot redeem a bound code", func(t *testing.T) {
		form := f.tokenForm(f.signIn(t, bindingBoundURL), bindingBoundURL)
		resp := old.doToken(t, form)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Equal(t, "invalid_grant", decodeJSONBody(t, resp)["error"])
		assert.Empty(t, f.creds.byToken)
		assert.Equal(t, http.StatusOK, f.doToken(t, form).StatusCode, "the code still works where binding is on")
	})

	t.Run("its code for a bound URL is not exchanged for an unbound token", func(t *testing.T) {
		code := bindingLocation(t, old.approveAuthorize(t, f.authorizeParams(bindingBoundURL))).Get("code")
		resp := f.doToken(t, f.tokenForm(code, bindingBoundURL))
		assert.Equal(t, "invalid_target", decodeJSONBody(t, resp)["error"])
		assert.Empty(t, f.creds.byToken)
	})
}

// ── Binding nil ──────────────────────────────────────────────────────────

func TestBindingNil_ResourceIsIgnored(t *testing.T) {
	hidden := regexp.MustCompile(`<input type="hidden"[^>]*>\n?`)
	type outcome struct {
		page, tokenBody, metadata string
		tokenHeaders              http.Header
	}
	run := func(t *testing.T, resources ...string) outcome {
		f := newBindingFixture(t, func(cfg *ProviderConfig) {
			cfg.Binding = nil
			cfg.Resource = "https://mcp.example.com/fixed"
		})
		resp := f.doAuthorize(t, f.authorizeParams(resources...))
		require.Equal(t, http.StatusOK, resp.StatusCode)
		o := outcome{page: hidden.ReplaceAllString(readBody(t, resp), "")}
		assert.Contains(t, o.page, "https://mcp.example.com/fixed")

		tok := f.doToken(t, f.tokenForm(f.signIn(t, resources...), resources...))
		require.Equal(t, http.StatusOK, tok.StatusCode)
		o.tokenBody = regexp.MustCompile(`raw-token-[0-9a-f-]+`).ReplaceAllString(readRawBody(t, tok), "TOKEN")
		o.tokenHeaders = tok.Header.Clone()
		o.tokenHeaders.Del("Date")
		unbound, bound := f.tokens(t)
		assert.Equal(t, 1, unbound)
		assert.Empty(t, bound)
		assert.Empty(t, f.boundCodes.codes)

		meta, err := f.client.Get(f.srv.URL + "/.well-known/oauth-protected-resource")
		require.NoError(t, err)
		defer meta.Body.Close()
		o.metadata = strings.ReplaceAll(readBody(t, meta), f.srv.URL, "ISSUER")
		return o
	}

	want := run(t)
	assert.Equal(t, "{\"access_token\":\"TOKEN\",\"token_type\":\"Bearer\"}\n", want.tokenBody)
	for name, resources := range map[string][]string{
		"bound": {bindingBoundURL}, "unbound": {bindingUnboundURL},
		"invalid": {bindingInvalidURL}, "repeated": {bindingBoundURL, bindingInvalidURL},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, want, run(t, resources...)) })
	}

	t.Run("unparseable query", func(t *testing.T) {
		f := newBindingFixture(t, func(cfg *ProviderConfig) { cfg.Binding = nil })
		resp, err := f.client.Get(f.authorizeURL(f.authorizeParams()) + "&resource=%zz")
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})
}

// ── self-serve ───────────────────────────────────────────────────────────

// bindingSelfServe mounts the self-serve API over one unbound and one bound
// credential of person-1, the bound one newer.
func bindingSelfServe(t *testing.T, withBinding bool) (do func(method, path string) *httptest.ResponseRecorder, resolver *stubResolver, unbound Credential, bound BoundCredential, boundStore *authtest.BoundCredentialStore) {
	t.Helper()
	creds := newSelfServeFakeStore()
	_, unbound, err := creds.Mint(t.Context(), "person-1")
	require.NoError(t, err)
	boundStore = authtest.NewBoundCredentialStore()
	_, bound, err = boundStore.MintBound(WithPersona(t.Context(), "operator"), "person-1", bindingBoundURL)
	require.NoError(t, err)

	resolver = &stubResolver{identity: "person-1", ok: true}
	cfg := validProviderConfig()
	cfg.Resolver, cfg.Credentials = resolver, creds
	if withBinding {
		cfg.Binding = &ResourceBinding{Classify: bindingTestClassify, Credentials: boundStore, AuthCodes: NewMemoryBoundAuthCodeStore()}
	}
	p, err := NewProvider(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, p.MountSelfServe(mux))
	return func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}, resolver, unbound, bound, boundStore
}

func bindingListed(t *testing.T, w *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		Credentials []map[string]any `json:"credentials"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Credentials
}

func TestBindingSelfServe_ListAndRevoke(t *testing.T) {
	do, resolver, unbound, bound, store := bindingSelfServe(t, true)

	rows := bindingListed(t, do(http.MethodGet, "/credentials"))
	require.Len(t, rows, 2)
	assert.Equal(t, bound.ID.String(), rows[0]["id"], "newest first")
	assert.Equal(t, bindingBoundURL, rows[0]["resource"])
	assert.Equal(t, unbound.ID.String(), rows[1]["id"])
	assert.NotContains(t, rows[1], "resource")

	liveBound := func() bool {
		creds, err := store.List(t.Context(), "person-1")
		require.NoError(t, err)
		require.Len(t, creds, 1)
		return creds[0].RevokedAt == nil
	}
	resolver.identity = "person-2"
	assert.Empty(t, bindingListed(t, do(http.MethodGet, "/credentials")))
	assert.Equal(t, http.StatusNoContent, do(http.MethodDelete, "/credentials/"+bound.ID.String()).Code)
	assert.True(t, liveBound(), "another user cannot revoke it")

	resolver.identity = "person-1"
	assert.Equal(t, http.StatusNoContent, do(http.MethodDelete, "/credentials/"+bound.ID.String()).Code)
	assert.False(t, liveBound())
	rows = bindingListed(t, do(http.MethodGet, "/credentials"))
	assert.Contains(t, rows[0], "revoked_at")
	assert.NotContains(t, rows[1], "revoked_at")

	assert.Equal(t, http.StatusNoContent, do(http.MethodDelete, "/credentials/"+unbound.ID.String()).Code)
	assert.Contains(t, bindingListed(t, do(http.MethodGet, "/credentials"))[1], "revoked_at")
}

func TestBindingSelfServe_MintStaysUnbound(t *testing.T) {
	do, _, _, _, store := bindingSelfServe(t, true)
	w := do(http.MethodPost, "/credentials?resource="+url.QueryEscape(bindingBoundURL))
	require.Equal(t, http.StatusCreated, w.Code)
	assert.NotContains(t, w.Body.String(), "resource")
	creds, err := store.List(t.Context(), "person-1")
	require.NoError(t, err)
	assert.Len(t, creds, 1, "only the one that was there before")
}

func TestBindingSelfServe_NilBindingListsOnlyUnbound(t *testing.T) {
	do, _, unbound, _, _ := bindingSelfServe(t, false)
	rows := bindingListed(t, do(http.MethodGet, "/credentials"))
	assert.Equal(t, []map[string]any{{"id": unbound.ID.String(), "created_at": "0001-01-01T00:00:00Z"}}, rows)
}

// failingBoundCredentials fails every read and revoke.
type failingBoundCredentials struct{ BoundCredentialStore }

func (failingBoundCredentials) List(context.Context, string) ([]BoundCredential, error) {
	return nil, errors.New("down")
}
func (failingBoundCredentials) Revoke(context.Context, uuid.UUID, string) error {
	return errors.New("down")
}

func TestBindingSelfServe_BoundStoreFailureIsReported(t *testing.T) {
	cfg := validProviderConfig()
	cfg.Resolver = &stubResolver{identity: "person-1", ok: true}
	cfg.Binding = &ResourceBinding{Classify: bindingTestClassify, Credentials: failingBoundCredentials{}, AuthCodes: NewMemoryBoundAuthCodeStore()}
	p, err := NewProvider(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, p.MountSelfServe(mux))
	for method, path := range map[string]string{
		http.MethodGet: "/credentials", http.MethodDelete: "/credentials/" + uuid.NewString(),
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		assert.Equal(t, http.StatusInternalServerError, w.Code, method)
	}
}

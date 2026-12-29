package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// renewalClock is the one clock the fake sign-in and bound stores share. The
// handler reads it from its own goroutine, so the test moves it under a lock.
type renewalClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *renewalClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *renewalClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// renewalOutage fails Start or Renew on demand and otherwise delegates.
type renewalOutage struct {
	SignInStore
	failStart atomic.Bool
	failRenew atomic.Bool
}

func (o *renewalOutage) Start(ctx context.Context, identity, resource, clientID string) (SignInTokens, error) {
	if o.failStart.Load() {
		return SignInTokens{}, errors.New("database unavailable")
	}
	return o.SignInStore.Start(ctx, identity, resource, clientID)
}

func (o *renewalOutage) Renew(ctx context.Context, renewalToken, clientID, resource string) (SignInTokens, error) {
	if o.failRenew.Load() {
		return SignInTokens{}, errors.New("database unavailable")
	}
	return o.SignInStore.Renew(ctx, renewalToken, clientID, resource)
}

type renewalOpts struct {
	noSignIns bool
	wrap      func(SignInStore) SignInStore
}

// renewalFixture is a Provider with a renewable bound sign-in backed by the
// fake SignInStore, a signed-in operator and a registered client.
type renewalFixture struct {
	*authTestServer
	bound     *authtest.BoundCredentialStore
	fake      *authtest.SignInStore
	clock     *renewalClock
	clientID  string
	verifier  string
	challenge string
}

const (
	renewalIdentity    = "person-1"
	renewalPersona     = "operator"
	renewalOtherClient = "client-that-is-not-the-owner"
)

func newRenewalFixture(t *testing.T, opts renewalOpts) *renewalFixture {
	t.Helper()
	f := &renewalFixture{
		bound: authtest.NewBoundCredentialStore(),
		clock: &renewalClock{t: time.Now()},
	}
	f.fake = authtest.NewSignInStore(f.bound)
	f.fake.SetClock(f.clock.Now)

	var signIns SignInStore
	if !opts.noSignIns {
		signIns = f.fake
		if opts.wrap != nil {
			signIns = opts.wrap(signIns)
		}
	}
	resolver := &personaResolver{
		stubResolver: stubResolver{identity: renewalIdentity, ok: true},
		persona:      renewalPersona,
		personaOK:    true,
	}
	f.authTestServer = newAuthTestServer(t, func(cfg *ProviderConfig) {
		cfg.Resolver = resolver
		cfg.Binding = &ResourceBinding{
			Classify:    bindingTestClassify,
			Credentials: f.bound,
			AuthCodes:   NewMemoryBoundAuthCodeStore(),
			SignIns:     signIns,
		}
	})
	f.clientID = f.registerClient(t, bindingRedirectURI).ClientID
	f.verifier, f.challenge = genPKCEPair(t)
	return f
}

// boundCode approves a sign-in for bindingBoundSpelling and returns its code.
func (f *renewalFixture) boundCode(t *testing.T) string {
	t.Helper()
	resp := f.approveAuthorize(t, url.Values{
		"response_type":         {"code"},
		"client_id":             {f.clientID},
		"redirect_uri":          {bindingRedirectURI},
		"code_challenge":        {f.challenge},
		"code_challenge_method": {"S256"},
		"resource":              {bindingBoundSpelling},
	})
	q := bindingLocation(t, resp)
	require.Empty(t, q.Get("error"))
	require.NotEmpty(t, q.Get("code"))
	return q.Get("code")
}

// exchangeForm is the /token form that redeems a fresh bound code.
func (f *renewalFixture) exchangeForm(t *testing.T) url.Values {
	t.Helper()
	return url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {f.boundCode(t)},
		"code_verifier": {f.verifier},
		"client_id":     {f.clientID},
		"redirect_uri":  {bindingRedirectURI},
		"resource":      {bindingBoundSpelling},
	}
}

// exchange redeems a fresh code and returns the access and renewal tokens.
func (f *renewalFixture) exchange(t *testing.T) (access, renewal string) {
	t.Helper()
	resp := f.doToken(t, f.exchangeForm(t))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body := decodeJSONBody(t, resp)
	access, _ = body["access_token"].(string)
	renewal, _ = body["refresh_token"].(string)
	require.NotEmpty(t, access)
	require.NotEmpty(t, renewal)
	return access, renewal
}

// renewalForm is a refresh_token request. Each resource is a separate parameter.
func renewalForm(clientID, refresh string, resources ...string) url.Values {
	v := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {clientID},
	}
	if len(resources) > 0 {
		v["resource"] = resources
	}
	return v
}

// renewOK renews and asserts the success shape, returning the new pair.
func (f *renewalFixture) renewOK(t *testing.T, renewal string) (access, next string) {
	t.Helper()
	resp := f.doToken(t, renewalForm(f.clientID, renewal, bindingBoundSpelling))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	body := decodeJSONBody(t, resp)
	assert.Equal(t, "Bearer", body["token_type"])
	assert.EqualValues(t, 3600, body["expires_in"])
	access, _ = body["access_token"].(string)
	next, _ = body["refresh_token"].(string)
	require.NotEmpty(t, access)
	require.NotEmpty(t, next)
	return access, next
}

// verifyAt reports the Verify result for a token at the bound URL.
func (f *renewalFixture) verifyAt(t *testing.T, access string) (string, BoundCredential, error) {
	t.Helper()
	return f.bound.Verify(t.Context(), access, bindingBoundURL)
}

// signInID returns the live sign-in of the test user.
func (f *renewalFixture) signInID(t *testing.T) uuid.UUID {
	t.Helper()
	live, err := f.fake.List(t.Context(), renewalIdentity)
	require.NoError(t, err)
	require.Len(t, live, 1)
	return live[0].ID
}

// ── exchange and renewal ─────────────────────────────────────────────────

func TestRenewal_ExchangeAnswersLifetimeAndRenewalToken(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{})
	resp := f.doToken(t, f.exchangeForm(t))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Equal(t, "no-cache", resp.Header.Get("Pragma"))

	body := decodeJSONBody(t, resp)
	assert.Equal(t, "Bearer", body["token_type"])
	assert.EqualValues(t, 3600, body["expires_in"])
	assert.NotEmpty(t, body["refresh_token"])
	assert.Len(t, body, 4, "access_token, token_type, expires_in and refresh_token only")

	access, _ := body["access_token"].(string)
	identity, cred, err := f.verifyAt(t, access)
	require.NoError(t, err)
	assert.Equal(t, renewalIdentity, identity)
	assert.Equal(t, renewalPersona, cred.Persona)
}

func TestRenewal_RenewBeforeExpiryKeepsUserURLAndRole(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{})
	access, renewal := f.exchange(t)

	f.clock.Add(10 * time.Minute)
	newAccess, next := f.renewOK(t, renewal)
	assert.NotEqual(t, access, newAccess)
	assert.NotEqual(t, renewal, next)

	identity, cred, err := f.verifyAt(t, newAccess)
	require.NoError(t, err)
	assert.Equal(t, renewalIdentity, identity)
	assert.Equal(t, renewalPersona, cred.Persona)
	assert.Equal(t, bindingBoundURL, cred.Resource)
}

func TestRenewal_RenewAfterAccessExpiryIssuesWorkingToken(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{})
	access, renewal := f.exchange(t)

	f.clock.Add(time.Hour + time.Second)
	_, _, err := f.verifyAt(t, access)
	require.Error(t, err, "the access token is past its hour")

	newAccess, _ := f.renewOK(t, renewal)
	identity, cred, err := f.verifyAt(t, newAccess)
	require.NoError(t, err)
	assert.Equal(t, renewalIdentity, identity)
	assert.Equal(t, renewalPersona, cred.Persona)
	assert.Equal(t, bindingBoundURL, cred.Resource)
}

// A client discards its sign-in on invalid_grant, so every refusal must be
// the same bytes whatever the cause.
func TestRenewal_EveryInvalidGrantIsTheSameBody(t *testing.T) {
	cases := map[string]func(t *testing.T, f *renewalFixture, renewal string) url.Values{
		"unknown token": func(_ *testing.T, f *renewalFixture, _ string) url.Values {
			return renewalForm(f.clientID, "renewal-never-issued")
		},
		"another client's": func(_ *testing.T, _ *renewalFixture, renewal string) url.Values {
			return renewalForm(renewalOtherClient, renewal)
		},
		"lapsed after 30 days": func(_ *testing.T, f *renewalFixture, renewal string) url.Values {
			f.clock.Add(SignInLapse)
			return renewalForm(f.clientID, renewal)
		},
		"revoked": func(t *testing.T, f *renewalFixture, renewal string) url.Values {
			require.NoError(t, f.fake.Revoke(t.Context(), f.signInID(t), renewalIdentity))
			return renewalForm(f.clientID, renewal)
		},
		"ended by reuse": func(t *testing.T, f *renewalFixture, renewal string) url.Values {
			access, _ := f.renewOK(t, renewal)
			_, _, _ = f.verifyAt(t, access)
			f.clock.Add(61 * time.Second)
			return renewalForm(f.clientID, renewal)
		},
	}

	var first string
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRenewalFixture(t, renewalOpts{})
			_, renewal := f.exchange(t)
			resp := f.doToken(t, setup(t, f, renewal))
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
			raw := readRawBody(t, resp)
			assert.Contains(t, raw, `"invalid_grant"`)
			if first == "" {
				first = raw
				return
			}
			assert.Equal(t, first, raw, "every invalid_grant cause must render the same bytes")
		})
	}
}

func TestRenewal_OtherURLIsInvalidTargetAndTokenStillRenews(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{})
	_, renewal := f.exchange(t)
	before, err := f.bound.List(t.Context(), renewalIdentity)
	require.NoError(t, err)

	refusals := map[string]url.Values{
		"wider URL":     renewalForm(f.clientID, renewal, bindingWiderURL),
		"unbound URL":   renewalForm(f.clientID, renewal, bindingUnboundURL),
		"invalid URL":   renewalForm(f.clientID, renewal, bindingInvalidURL),
		"two resources": renewalForm(f.clientID, renewal, bindingBoundURL, bindingBoundURL),
		"empty + bound": renewalForm(f.clientID, renewal, "", bindingBoundURL),
	}
	for name, form := range refusals {
		t.Run(name, func(t *testing.T) {
			resp := f.doToken(t, form)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
			assert.Contains(t, readRawBody(t, resp), `"invalid_target"`)
		})
	}

	// A resource in the URL query is refused even though the body is clean.
	resp, err := f.client.PostForm(f.srv.URL+"/token?resource="+url.QueryEscape(bindingBoundURL),
		renewalForm(f.clientID, renewal, bindingBoundSpelling))
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, readRawBody(t, resp), `"invalid_target"`)

	after, err := f.bound.List(t.Context(), renewalIdentity)
	require.NoError(t, err)
	assert.Len(t, after, len(before), "a refused renewal issues nothing")

	f.renewOK(t, renewal)
}

func TestRenewal_MissingFieldsAreInvalidRequest(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{})
	_, renewal := f.exchange(t)
	for name, form := range map[string]url.Values{
		"no refresh_token": {"grant_type": {"refresh_token"}, "client_id": {f.clientID}},
		"no client_id":     {"grant_type": {"refresh_token"}, "refresh_token": {renewal}},
	} {
		t.Run(name, func(t *testing.T) {
			resp := f.doToken(t, form)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, readRawBody(t, resp), `"invalid_request"`)
		})
	}
}

// A 5xx is what a client needs to keep its sign-in; invalid_grant would end it.
func TestRenewal_StoreErrorIs5xxAndTokenStillRenews(t *testing.T) {
	outage := &renewalOutage{}
	f := newRenewalFixture(t, renewalOpts{wrap: func(s SignInStore) SignInStore {
		outage.SignInStore = s
		return outage
	}})

	outage.failStart.Store(true)
	resp := f.doToken(t, f.exchangeForm(t))
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Contains(t, readRawBody(t, resp), `"server_error"`)
	outage.failStart.Store(false)

	_, renewal := f.exchange(t)
	outage.failRenew.Store(true)
	resp = f.doToken(t, renewalForm(f.clientID, renewal, bindingBoundSpelling))
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Contains(t, readRawBody(t, resp), `"server_error"`)
	outage.failRenew.Store(false)

	access, _ := f.renewOK(t, renewal)
	identity, _, err := f.verifyAt(t, access)
	require.NoError(t, err)
	assert.Equal(t, renewalIdentity, identity)
}

// Tokens are never written to a log, whichever answer a request gets.
func TestRenewal_TokensNeverReachTheLogs(t *testing.T) {
	var buf bytes.Buffer
	prevSlog := slog.Default()
	prevLog := log.Writer()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	log.SetOutput(&buf)
	t.Cleanup(func() {
		slog.SetDefault(prevSlog)
		log.SetOutput(prevLog)
	})

	f := newRenewalFixture(t, renewalOpts{})
	access, renewal := f.exchange(t)
	newAccess, next := f.renewOK(t, renewal)
	_ = f.doToken(t, renewalForm(f.clientID, renewal, bindingBoundSpelling))
	_ = f.doToken(t, renewalForm(f.clientID, "renewal-never-issued"))

	logged := buf.String()
	for _, secret := range []string{access, renewal, newAccess, next, f.verifier} {
		assert.NotContains(t, logged, secret)
	}
}

// Every /token answer, success or refusal, is no-store.
func TestRenewal_EveryTokenAnswerIsNoStore(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{})
	resp := f.doToken(t, f.exchangeForm(t))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	resp = f.doToken(t, url.Values{"grant_type": {"client_credentials"}})
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	resp = f.doToken(t, renewalForm(f.clientID, "renewal-never-issued"))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
}

// ── renewal off ──────────────────────────────────────────────────────────

func TestRenewal_OffWithoutSignIns(t *testing.T) {
	f := newRenewalFixture(t, renewalOpts{noSignIns: true})

	resp := f.doToken(t, renewalForm(f.clientID, "renewal-anything"))
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, readRawBody(t, resp), `"unsupported_grant_type"`)

	resp = f.doToken(t, f.exchangeForm(t))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body := decodeJSONBody(t, resp)
	assert.Len(t, body, 2, "a bound token without renewal is access_token and token_type only")
	assert.NotContains(t, body, "expires_in")
	assert.NotContains(t, body, "refresh_token")
}

func TestRenewal_MetadataAndRegistrationMatchTheGrants(t *testing.T) {
	cases := map[string]struct {
		opts renewalOpts
		want []string
	}{
		"renewal on":  {renewalOpts{}, []string{"authorization_code", "refresh_token"}},
		"renewal off": {renewalOpts{noSignIns: true}, []string{"authorization_code"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRenewalFixture(t, tc.opts)

			resp, err := f.client.Get(f.srv.URL + authServerMetadataPath)
			require.NoError(t, err)
			t.Cleanup(func() { _ = resp.Body.Close() })
			var meta struct {
				GrantTypes []string `json:"grant_types_supported"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&meta))
			assert.Equal(t, tc.want, meta.GrantTypes)

			payload, err := json.Marshal(map[string]any{
				"redirect_uris": []string{bindingRedirectURI},
				"client_name":   "Renewal Test Client",
				"grant_types":   []string{"authorization_code", "refresh_token"},
			})
			require.NoError(t, err)
			reg, err := f.client.Post(f.srv.URL+registerPath, "application/json", bytes.NewReader(payload))
			require.NoError(t, err)
			t.Cleanup(func() { _ = reg.Body.Close() })
			require.Equal(t, http.StatusCreated, reg.StatusCode)
			var registered struct {
				GrantTypes []string `json:"grant_types"`
			}
			require.NoError(t, json.NewDecoder(reg.Body).Decode(&registered))
			assert.Equal(t, tc.want, registered.GrantTypes)
		})
	}
}

// ── list and revoke with SignIns set ─────────────────────────────────────

func TestRenewal_ListShowsASignInOnceAndRevokeEndsIt(t *testing.T) {
	ctx := WithPersona(t.Context(), renewalPersona)
	bound := authtest.NewBoundCredentialStore()
	fake := authtest.NewSignInStore(bound)
	creds := newSelfServeFakeStore()
	_, unbound, err := creds.Mint(t.Context(), renewalIdentity)
	require.NoError(t, err)

	handMade, handMadeCred, err := bound.MintBound(ctx, renewalIdentity, bindingBoundURL)
	require.NoError(t, err)

	first, err := fake.Start(ctx, renewalIdentity, bindingBoundURL, "client-a")
	require.NoError(t, err)
	second, err := fake.Renew(t.Context(), first.RenewalToken, "client-a", "")
	require.NoError(t, err)
	third, err := fake.Renew(t.Context(), second.RenewalToken, "client-a", "")
	require.NoError(t, err)
	_, _, err = bound.Verify(t.Context(), third.AccessToken, bindingBoundURL)
	require.NoError(t, err)

	resolver := &stubResolver{identity: renewalIdentity, ok: true}
	cfg := validProviderConfig()
	cfg.Resolver, cfg.Credentials = resolver, creds
	cfg.Binding = &ResourceBinding{
		Classify: bindingTestClassify, Credentials: bound, AuthCodes: NewMemoryBoundAuthCodeStore(), SignIns: fake,
	}
	p, err := NewProvider(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, p.MountSelfServe(mux))
	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}

	rows := bindingListed(t, do(http.MethodGet, "/credentials"))
	require.Len(t, rows, 3, "the unbound credential, the hand-made one and one sign-in")

	byID := map[string]map[string]any{}
	for _, row := range rows {
		byID[row["id"].(string)] = row
	}
	require.Contains(t, byID, unbound.ID.String())
	require.Contains(t, byID, handMadeCred.ID.String())

	live, err := fake.List(t.Context(), renewalIdentity)
	require.NoError(t, err)
	require.Len(t, live, 1)
	signIn := live[0]
	row, ok := byID[signIn.ID.String()]
	require.True(t, ok, "the sign-in is listed under its own id")
	assert.Contains(t, row, "lapses_at")
	assert.Equal(t, bindingBoundURL, row["resource"])

	for id, r := range byID {
		if id == signIn.ID.String() || id == unbound.ID.String() {
			continue
		}
		assert.NotContains(t, r, "lapses_at")
	}
	accessIDs, err := bound.List(t.Context(), renewalIdentity)
	require.NoError(t, err)
	for _, c := range accessIDs {
		if isSignInAccessToken(c) {
			assert.NotContains(t, byID, c.ID.String(), "access tokens are never listed")
		}
	}

	assert.Equal(t, http.StatusNoContent, do(http.MethodDelete, "/credentials/"+signIn.ID.String()).Code)
	rows = bindingListed(t, do(http.MethodGet, "/credentials"))
	require.Len(t, rows, 2, "the hand-made and unbound credentials stay")

	_, _, err = bound.Verify(t.Context(), third.AccessToken, bindingBoundURL)
	assert.Error(t, err, "revoking the sign-in refuses its access token")
	_, _, err = bound.Verify(t.Context(), handMade, bindingBoundURL)
	assert.NoError(t, err, "a hand-made credential is unaffected")
}

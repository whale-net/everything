package htmxauth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestAuthModeNone(t *testing.T) {
	// Create authenticator in no-auth mode
	config := Config{
		Mode:          AuthModeNone,
		SessionSecret: "test-secret",
	}

	auth, err := NewAuthenticator(nil, config)
	require.NoError(t, err)

	// Test that RequireAuth provides a default user
	called := false
	handler := auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		user := GetUser(r.Context())
		assert.NotNil(t, user)
		assert.Equal(t, "dev-user", user.Sub)
		assert.Equal(t, "developer", user.PreferredUsername)
	}))

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	assert.True(t, called)
}

func TestAuthModeNone_RolesIsAllRoles(t *testing.T) {
	// In AuthModeNone the dev user must carry AllRoles (non-nil) so consuming
	// apps can treat them as holding every role.
	config := Config{
		Mode:          AuthModeNone,
		SessionSecret: "test-secret",
	}
	auth, err := NewAuthenticator(nil, config)
	require.NoError(t, err)

	var capturedUser *UserInfo
	handler := auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedUser = GetUser(r.Context())
	}))

	req := httptest.NewRequest("GET", "/", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	require.NotNil(t, capturedUser)
	// Must be non-nil (not absent)
	assert.NotNil(t, capturedUser.Roles, "AuthModeNone: Roles must be non-nil (all-roles sentinel)")
	// Must be exactly AllRoles
	assert.Equal(t, AllRoles, capturedUser.Roles)
}

func TestHandleLoginNoAuth(t *testing.T) {
	config := Config{
		Mode:          AuthModeNone,
		SessionSecret: "test-secret",
	}

	auth, err := NewAuthenticator(nil, config)
	require.NoError(t, err)

	req := httptest.NewRequest("GET", "/auth/login", nil)
	w := httptest.NewRecorder()

	auth.HandleLogin(w, req)

	// Should redirect to home
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

func TestHandleLogoutNoAuth(t *testing.T) {
	config := Config{
		Mode:          AuthModeNone,
		SessionSecret: "test-secret",
	}

	auth, err := NewAuthenticator(nil, config)
	require.NoError(t, err)

	req := httptest.NewRequest("GET", "/auth/logout", nil)
	w := httptest.NewRecorder()

	auth.HandleLogout(w, req)

	// Should redirect to home
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

// ── HandleLogout: RP-initiated logout (issue #763) ─────────────────────────────

// When the OIDC provider advertises an end_session_endpoint, HandleLogout
// must clear the local session AND redirect to the provider's RP-initiated
// logout endpoint (client_id + post_logout_redirect_uri) — not just redirect
// home — so the upstream SSO session ends too.
func TestHandleLogout_OIDC_RPInitiatedLogout_RedirectsToEndSessionEndpoint(t *testing.T) {
	config := Config{
		Mode:            AuthModeOIDC,
		SessionSecret:   "test-secret-that-is-at-least-32-bytes-long",
		OIDCClientID:    "app-registry-ui",
		OIDCRedirectURL: "https://app-registry.example.com/auth/callback",
	}
	auth := &Authenticator{
		config:             config,
		sessions:           NewSessionManager(config.SessionSecret, "test_session"),
		endSessionEndpoint: "https://keycloak.example.com/realms/r/protocol/openid-connect/logout",
	}

	req := httptest.NewRequest("GET", "/auth/logout", nil)
	w := httptest.NewRecorder()

	auth.HandleLogout(w, req)

	require.Equal(t, http.StatusSeeOther, w.Code)
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "keycloak.example.com", loc.Host)
	assert.Equal(t, "/realms/r/protocol/openid-connect/logout", loc.Path)
	assert.Equal(t, "app-registry-ui", loc.Query().Get("client_id"))
	assert.Equal(t, "https://app-registry.example.com/", loc.Query().Get("post_logout_redirect_uri"))
}

// A provider that does not advertise end_session_endpoint (empty string,
// the zero value before/without discovery) must degrade to the old
// local-only redirect — never send the browser to an empty URL.
func TestHandleLogout_OIDC_NoEndSessionEndpoint_FallsBackLocalOnly(t *testing.T) {
	config := Config{
		Mode:          AuthModeOIDC,
		SessionSecret: "test-secret-that-is-at-least-32-bytes-long",
	}
	auth := &Authenticator{
		config:   config,
		sessions: NewSessionManager(config.SessionSecret, "test_session"),
		// endSessionEndpoint intentionally left unset.
	}

	req := httptest.NewRequest("GET", "/auth/logout", nil)
	w := httptest.NewRecorder()

	auth.HandleLogout(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

// An explicit OIDCPostLogoutRedirectURL must win over the derived
// OIDCRedirectURL origin — the escape hatch for when the derived value
// isn't a registered post-logout redirect URI with the provider.
func TestHandleLogout_OIDC_ExplicitPostLogoutRedirectURL_Wins(t *testing.T) {
	config := Config{
		Mode:                      AuthModeOIDC,
		SessionSecret:             "test-secret-that-is-at-least-32-bytes-long",
		OIDCClientID:              "app-registry-ui",
		OIDCRedirectURL:           "https://app-registry.example.com/auth/callback",
		OIDCPostLogoutRedirectURL: "https://app-registry.example.com/logged-out",
	}
	auth := &Authenticator{
		config:             config,
		sessions:           NewSessionManager(config.SessionSecret, "test_session"),
		endSessionEndpoint: "https://keycloak.example.com/realms/r/protocol/openid-connect/logout",
	}

	req := httptest.NewRequest("GET", "/auth/logout", nil)
	w := httptest.NewRecorder()

	auth.HandleLogout(w, req)

	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "https://app-registry.example.com/logged-out", loc.Query().Get("post_logout_redirect_uri"))
}

// ── parseRealmRoles tests ─────────────────────────────────────────────────────

// Case 1: realm_access absent → nil (not empty slice)
func TestParseRealmRoles_Absent(t *testing.T) {
	claims := map[string]interface{}{
		"sub":   "user123",
		"email": "user@example.com",
	}
	roles, err := parseRealmRoles(claims)
	require.NoError(t, err)
	// CRITICAL: absent must be nil, never collapsed to []
	assert.Nil(t, roles, "absent realm_access must produce nil Roles, not an empty slice")
}

// Case 2: realm_access present with empty roles array → non-nil empty slice
func TestParseRealmRoles_PresentEmpty(t *testing.T) {
	claims := map[string]interface{}{
		"realm_access": map[string]interface{}{
			"roles": []interface{}{},
		},
	}
	roles, err := parseRealmRoles(claims)
	require.NoError(t, err)
	// Must be non-nil (claim was present) but zero length (no roles)
	assert.NotNil(t, roles, "present-but-empty realm_access must produce non-nil Roles")
	assert.Len(t, roles, 0)
}

// Case 3: realm_access present with roles
func TestParseRealmRoles_PresentWithRoles(t *testing.T) {
	claims := map[string]interface{}{
		"realm_access": map[string]interface{}{
			"roles": []interface{}{"admin", "viewer"},
		},
	}
	roles, err := parseRealmRoles(claims)
	require.NoError(t, err)
	assert.NotNil(t, roles)
	assert.Equal(t, []string{"admin", "viewer"}, roles)
}

// Case 4a: realm_access is not an object (malformed)
func TestParseRealmRoles_MalformedNotObject(t *testing.T) {
	claims := map[string]interface{}{
		"realm_access": "not-an-object",
	}
	roles, err := parseRealmRoles(claims)
	assert.Error(t, err, "malformed realm_access must return an error")
	assert.Nil(t, roles)
}

// Case 4b: realm_access.roles is not an array (malformed)
func TestParseRealmRoles_MalformedRolesNotArray(t *testing.T) {
	claims := map[string]interface{}{
		"realm_access": map[string]interface{}{
			"roles": "not-an-array",
		},
	}
	roles, err := parseRealmRoles(claims)
	assert.Error(t, err, "malformed roles field must return an error")
	assert.Nil(t, roles)
}

// Case 4c: realm_access.roles contains a non-string element (malformed)
func TestParseRealmRoles_MalformedRolesNonString(t *testing.T) {
	claims := map[string]interface{}{
		"realm_access": map[string]interface{}{
			"roles": []interface{}{"admin", 42},
		},
	}
	roles, err := parseRealmRoles(claims)
	assert.Error(t, err)
	assert.Nil(t, roles)
}

// ── nil-vs-empty invariant (the regression this work prevents) ────────────────

// Absent and present-empty must be distinguishable by a nil check (never len).
func TestParseRealmRoles_AbsentVsEmpty_Distinguishable(t *testing.T) {
	absentClaims := map[string]interface{}{"sub": "u1"}
	emptyClaims := map[string]interface{}{
		"realm_access": map[string]interface{}{"roles": []interface{}{}},
	}

	absentRoles, err := parseRealmRoles(absentClaims)
	require.NoError(t, err)

	emptyRoles, err := parseRealmRoles(emptyClaims)
	require.NoError(t, err)

	// Both have length 0 — length alone cannot distinguish them.
	assert.Equal(t, 0, len(absentRoles))
	assert.Equal(t, 0, len(emptyRoles))

	// nil check is the only correct way.
	assert.Nil(t, absentRoles, "absent must be nil")
	assert.NotNil(t, emptyRoles, "present-empty must be non-nil")
}

// ── JSONB round-trip: nil vs empty slice ──────────────────────────────────────

// This test exercises the JSON encoding/decoding of userInfoRecord to confirm
// that the nil/non-nil Roles distinction survives a JSONB persist→reload cycle,
// matching what PostgreSQL json.Unmarshal does with missing vs explicit [] keys.
func TestUserInfoRecord_JSONRoundTrip_NilVsEmpty(t *testing.T) {
	t.Run("nil_roles_roundtrip", func(t *testing.T) {
		// A record without roles (e.g., old row or absent claim)
		rec := userInfoRecord{
			Sub:   "u1",
			Roles: nil, // absent
		}
		data, err := json.Marshal(rec)
		require.NoError(t, err)

		var out userInfoRecord
		require.NoError(t, json.Unmarshal(data, &out))
		// nil marshal as null → unmarshal as nil
		assert.Nil(t, out.Roles, "nil Roles must survive JSON round-trip as nil")
	})

	t.Run("empty_roles_roundtrip", func(t *testing.T) {
		rec := userInfoRecord{
			Sub:   "u2",
			Roles: []string{}, // present-but-empty
		}
		data, err := json.Marshal(rec)
		require.NoError(t, err)

		var out userInfoRecord
		require.NoError(t, json.Unmarshal(data, &out))
		// [] marshal as [] → unmarshal as non-nil empty
		assert.NotNil(t, out.Roles, "empty Roles must survive JSON round-trip as non-nil")
		assert.Len(t, out.Roles, 0)
	})

	t.Run("pre_existing_row_no_roles_key", func(t *testing.T) {
		// Simulate an old DB row that has no "roles" key at all.
		// json.Unmarshal must leave Roles as nil (not collapse to empty).
		raw := `{"sub":"u3","preferred_username":"alice","name":"Alice","email":"a@b.com"}`
		var out userInfoRecord
		require.NoError(t, json.Unmarshal([]byte(raw), &out))
		assert.Nil(t, out.Roles, "pre-existing row with no roles key must deserialise Roles as nil")
	})
}

// ── email_verified claim ───────────────────────────────────────────────────

func TestParseEmailVerified_TrueFalseAbsent(t *testing.T) {
	cases := []struct {
		name   string
		claims map[string]interface{}
		want   bool
	}{
		{name: "true", claims: map[string]interface{}{"email_verified": true}, want: true},
		{name: "false", claims: map[string]interface{}{"email_verified": false}, want: false},
		{name: "absent", claims: map[string]interface{}{"sub": "u1"}, want: false},
		{name: "string true is not a bool true", claims: map[string]interface{}{"email_verified": "true"}, want: false},
		{name: "nil", claims: map[string]interface{}{"email_verified": nil}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, parseEmailVerified(tc.claims))
		})
	}
}

func TestUserInfoRecord_EmailVerifiedLegacyRowIsFalse(t *testing.T) {
	// Sessions written before email_verified existed have no key at all.
	var out userInfoRecord
	require.NoError(t, json.Unmarshal([]byte(`{"sub":"u-legacy","email":"a@b.com"}`), &out))
	assert.False(t, out.EmailVerified)
}

// TestSessionManager_GetUserInfo_EmailVerified covers the cookie-session
// read path: the stored bool survives the cookie round trip both ways, and
// a session without the key at all reads as unverified.
func TestSessionManager_GetUserInfo_EmailVerified(t *testing.T) {
	const secret = "test-secret-that-is-at-least-32-bytes-long"
	sm := NewSessionManager(secret, "test_session")

	cases := []struct {
		name        string
		hasValue    bool
		storedValue bool
		want        bool
	}{
		{name: "true", hasValue: true, storedValue: true, want: true},
		{name: "false", hasValue: true, storedValue: false, want: false},
		{name: "absent", hasValue: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			w := httptest.NewRecorder()
			sess, err := sm.GetSession(req)
			require.NoError(t, err)
			sess.Values["authenticated"] = true
			sess.Values["sub"] = "u1"
			if tc.hasValue {
				sess.Values["email_verified"] = tc.storedValue
			}
			require.NoError(t, sess.Save(req, w))

			next := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, c := range w.Result().Cookies() {
				next.AddCookie(c)
			}
			got, err := sm.GetUserInfo(next)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.EmailVerified)
		})
	}
}

func TestAuthModeNone_DevUsersSelectionAndToken(t *testing.T) {
	auth, err := NewAuthenticator(nil, Config{
		Mode:          AuthModeNone,
		SessionSecret: "test-secret",
		DevUsers: map[string]UserInfo{
			"friend": {
				Sub:               "dev-friend",
				PreferredUsername: "friend",
				Email:             "friend@localhost",
				EmailVerified:     true,
			},
		},
	})
	require.NoError(t, err)

	var selected *UserInfo
	var token string
	handler := auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		selected = GetUser(r.Context())
		var getErr error
		token, getErr = auth.GetAccessToken(r)
		require.NoError(t, getErr)
	}))
	req := httptest.NewRequest("GET", "/boards?dev_user=friend", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	require.NotNil(t, selected)
	assert.Equal(t, "dev-friend", selected.Sub)
	assert.Equal(t, "friend@localhost", selected.Email)
	assert.True(t, selected.EmailVerified)
	assert.Equal(t, AllRoles, selected.Roles)
	assert.Equal(t, devTokenForSubject("dev-friend"), token)
	assert.NotEqual(t, "dev-token", token)

	var cookies []*http.Cookie
	cookies = w.Result().Cookies()
	var found bool
	for _, c := range cookies {
		if c.Name == devUserCookieName && c.Value == "friend" {
			found = true
		}
	}
	assert.True(t, found, "?dev_user= must set the selector cookie so later links keep the identity")
}

func TestAuthModeOIDC_DevUsersIgnored(t *testing.T) {
	auth := &Authenticator{
		config: Config{
			Mode:          AuthModeOIDC,
			SessionSecret: "test-secret",
			DevUsers: map[string]UserInfo{
				"friend": {Sub: "dev-friend", EmailVerified: true},
			},
		},
		sessions: &stubSessionStoreWithUserErr{err: fmt.Errorf("not authenticated")},
	}
	req := httptest.NewRequest("GET", "/boards?dev_user=friend", nil)
	req.AddCookie(&http.Cookie{Name: devUserCookieName, Value: "friend"})

	user, err := auth.CurrentUser(req)
	assert.Error(t, err, "DevUsers must never bypass an OIDC session")
	assert.Nil(t, user)
}

// ── WithAccessToken (hoisted from manmanv2/ui and tools/app_registry/ui,
// convergence spike #998 FR9 point 1) ──────────────────────────────────────

// stubSessionStore is a minimal sessionStore whose GetAccessToken behavior is
// controlled per-test; every other method is unused by these tests.
type stubSessionStore struct {
	token string
	err   error
}

func (s *stubSessionStore) GetUserInfo(r *http.Request) (*UserInfo, error) { return nil, nil }
func (s *stubSessionStore) SetUserInfo(w http.ResponseWriter, r *http.Request, token *oauth2.Token, idToken *oidc.IDToken) error {
	return nil
}
func (s *stubSessionStore) GetAccessToken(r *http.Request) (string, error) {
	return s.token, s.err
}
func (s *stubSessionStore) ClearSession(w http.ResponseWriter, r *http.Request) error { return nil }
func (s *stubSessionStore) SetOAuthState(w http.ResponseWriter, r *http.Request, state string, nextURL string) error {
	return nil
}
func (s *stubSessionStore) VerifyOAuthState(r *http.Request, state string) (bool, error) {
	return false, nil
}
func (s *stubSessionStore) GetNextURL(w http.ResponseWriter, r *http.Request) string { return "/" }

func TestRequireAuth_Unauthenticated_PreservesRequestURIAndEscapes(t *testing.T) {
	auth := &Authenticator{
		config:   Config{Mode: AuthModeOIDC},
		sessions: &stubSessionStoreWithUserErr{err: fmt.Errorf("not authenticated")},
	}

	called := false
	handler := auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))

	req := httptest.NewRequest("GET", "/regions/1/dashboard?from=2026-01-01T00:00:00Z&to=2026-01-08T00:00:00Z", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	assert.False(t, called, "next handler must not be invoked when unauthenticated")
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t,
		"/auth/login?next=%2Fregions%2F1%2Fdashboard%3Ffrom%3D2026-01-01T00%3A00%3A00Z%26to%3D2026-01-08T00%3A00%3A00Z",
		w.Header().Get("Location"),
	)
}

type stubSessionStoreWithUserErr struct {
	stubSessionStore
	err error
}

func (s *stubSessionStoreWithUserErr) GetUserInfo(r *http.Request) (*UserInfo, error) {
	return nil, s.err
}

func TestWithAccessToken_AuthModeNone_PassesThroughWithDevToken(t *testing.T) {
	auth, err := NewAuthenticator(nil, Config{Mode: AuthModeNone, SessionSecret: "test-secret"})
	require.NoError(t, err)

	called := false
	handler := auth.WithAccessToken(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest("GET", "/sessions", nil)
	w := httptest.NewRecorder()
	handler(w, req)

	assert.True(t, called, "next handler must be invoked when a token is available")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestWithAccessToken_MissingToken_RedirectsToLogin(t *testing.T) {
	auth := &Authenticator{
		config:   Config{Mode: AuthModeOIDC},
		sessions: &stubSessionStore{err: fmt.Errorf("no access token in session")},
	}

	called := false
	handler := auth.WithAccessToken(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	req := httptest.NewRequest("GET", "/sessions/42", nil)
	w := httptest.NewRecorder()
	handler(w, req)

	assert.False(t, called, "next handler must not be invoked when the token is missing")
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/auth/login?next=/sessions/42", w.Header().Get("Location"))
}

func TestWithAccessToken_MissingToken_HXRequest_SendsHXRedirect(t *testing.T) {
	auth := &Authenticator{
		config:   Config{Mode: AuthModeOIDC},
		sessions: &stubSessionStore{err: fmt.Errorf("access token expired")},
	}

	called := false
	handler := auth.WithAccessToken(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	req := httptest.NewRequest("GET", "/sessions/42", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	handler(w, req)

	assert.False(t, called, "next handler must not be invoked when the token is missing")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, "/auth/login?next=/sessions/42", w.Header().Get("HX-Redirect"))
}

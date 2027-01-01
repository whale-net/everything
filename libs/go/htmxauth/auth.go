package htmxauth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gorilla/sessions"
	"golang.org/x/oauth2"

	"github.com/whale-net/everything/libs/go/grpcauth"
)

// AuthMode defines the authentication mode
type AuthMode string

const (
	AuthModeNone AuthMode = "none" // No authentication required
	AuthModeOIDC AuthMode = "oidc" // OIDC authentication
)

// Config holds authentication configuration
type Config struct {
	Mode AuthMode

	// Session configuration
	SessionSecret string
	SessionName   string

	// OIDC configuration (required if Mode == AuthModeOIDC)
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	OIDCScopes       []string // Defaults to ["openid", "profile", "email"]

	// OIDCPostLogoutRedirectURL is where the OIDC provider sends the browser
	// back to after RP-initiated logout (issue #763). Optional: if empty, it
	// is derived from OIDCRedirectURL's origin ("scheme://host" + "/").
	// Keycloak validates this param against the client's
	// post.logout.redirect.uris, which defaults to the client's Valid
	// Redirect URIs list — if that list doesn't already cover the derived
	// origin, set this explicitly to a registered value.
	OIDCPostLogoutRedirectURL string

	// DevUsers configures selectable synthetic identities for AuthModeNone
	// only (e.g. a second local Tilt user). A request selects a key with the
	// dev_user query parameter (which also sets the htmxauth_dev_user cookie)
	// or the htmxauth_dev_user cookie. The key "dev-user" always selects the
	// built-in default dev identity. Ignored entirely in AuthModeOIDC.
	DevUsers map[string]UserInfo
}

// UserInfo holds authenticated user information.
//
// Roles semantics:
//   - nil   → realm_access claim was absent from the token (deployment
//     misconfiguration; consumed by FR-59 checks).
//   - non-nil, len==0 → claim was present but carried zero roles
//     (the read-only viewer).
//   - non-nil, len>0  → claim present with at least one role.
//
// In AuthModeNone, Roles is set to AllRoles (a non-nil slice) so a
// consuming app can treat the dev user as holding every role.
type UserInfo struct {
	Sub               string
	PreferredUsername string
	Name              string
	Email             string
	EmailVerified     bool     // from the identity provider's email_verified claim; absent or non-true is false
	Roles             []string // nil = absent; non-nil = present (may be empty)
	RawClaims         map[string]interface{}
}

// AllRoles is the canonical Roles value placed on the UserInfo produced by
// AuthModeNone. A consuming app that needs to distinguish
// "dev mode (all roles)" from "token with specific roles" can check
// whether the slice is exactly this value, but most callers just check
// len(user.Roles) > 0 or do a role-name lookup.
var AllRoles = []string{"*"}

// parseEmailVerified reads the identity provider's email_verified claim.
// Only a literal boolean true counts as verified; absent, false, or any
// other value is unverified.
func parseEmailVerified(claims map[string]interface{}) bool {
	v, ok := claims["email_verified"].(bool)
	return ok && v
}

// parseRealmRoles extracts the realm_access.roles slice from a flat
// claims map. It returns:
//
//	(nil, nil)             – realm_access key absent (deployment misconfiguration)
//	([]string{}, nil)      – realm_access present but roles is empty array
//	([]string{...}, nil)   – roles present and non-empty
//	(nil, err)             – realm_access present but structurally malformed
func parseRealmRoles(claims map[string]interface{}) ([]string, error) {
	raw, ok := claims["realm_access"]
	if !ok {
		// Claim absent — return nil slice to signal "absent"
		return nil, nil
	}

	ra, ok := raw.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("realm_access is not an object")
	}

	rolesRaw, ok := ra["roles"]
	if !ok {
		// realm_access present but no "roles" key → treat as empty
		return nil, nil
	}

	rolesSlice, ok := rolesRaw.([]interface{})
	if !ok {
		return nil, fmt.Errorf("realm_access.roles is not an array")
	}

	roles := make([]string, 0, len(rolesSlice))
	for i, r := range rolesSlice {
		s, ok := r.(string)
		if !ok {
			return nil, fmt.Errorf("realm_access.roles[%d] is not a string", i)
		}
		roles = append(roles, s)
	}
	return roles, nil
}

// sessionStore is the internal interface implemented by SessionManager and DBSessionManager.
type sessionStore interface {
	GetUserInfo(r *http.Request) (*UserInfo, error)
	SetUserInfo(w http.ResponseWriter, r *http.Request, token *oauth2.Token, idToken *oidc.IDToken) error
	GetAccessToken(r *http.Request) (string, error)
	ClearSession(w http.ResponseWriter, r *http.Request) error
	SetOAuthState(w http.ResponseWriter, r *http.Request, state string, nextURL string) error
	VerifyOAuthState(r *http.Request, state string) (bool, error)
	GetNextURL(w http.ResponseWriter, r *http.Request) string
}

// Authenticator handles authentication for an application
type Authenticator struct {
	config       Config
	sessions     sessionStore
	provider     *oidc.Provider
	oauth2Config *oauth2.Config
	verifier     *oidc.IDTokenVerifier

	// endSessionEndpoint is the OIDC provider's RP-initiated logout endpoint
	// (issue #763), discovered from the provider's own discovery document
	// (the "end_session_endpoint" claim — not part of go-oidc's Provider API,
	// so pulled out via Provider.Claims). Empty when the provider doesn't
	// advertise one; HandleLogout falls back to local-only logout in that
	// case, exactly like it did before this field existed.
	endSessionEndpoint string
}

// NewAuthenticator creates a new authenticator using a cookie-backed session store.
// Tokens are stored encrypted in the cookie; no database required, but refresh
// tokens are not persisted so access tokens cannot be refreshed after expiry.
func NewAuthenticator(ctx context.Context, config Config) (*Authenticator, error) {
	applyDefaults(&config)
	auth := &Authenticator{
		config:   config,
		sessions: NewSessionManager(config.SessionSecret, config.SessionName),
	}
	if config.Mode == AuthModeOIDC {
		if err := auth.initOIDC(ctx); err != nil {
			return nil, fmt.Errorf("failed to initialize OIDC: %w", err)
		}
	}
	return auth, nil
}

// NewAuthenticatorWithDB creates a new authenticator using a PostgreSQL-backed session store.
// The browser cookie holds only an opaque session ID; access tokens, refresh tokens, and
// user info are stored in the ui_sessions table. Tokens are refreshed automatically on
// GetAccessToken when within 2 minutes of expiry.
func NewAuthenticatorWithDB(ctx context.Context, config Config, store *DBSessionManager) (*Authenticator, error) {
	applyDefaults(&config)
	auth := &Authenticator{
		config:   config,
		sessions: store,
	}
	if config.Mode == AuthModeOIDC {
		if err := auth.initOIDC(ctx); err != nil {
			return nil, fmt.Errorf("failed to initialize OIDC: %w", err)
		}
		store.oauth2Cfg = auth.oauth2Config
	}
	return auth, nil
}

func applyDefaults(config *Config) {
	if config.SessionName == "" {
		config.SessionName = "htmx_session"
	}
	if len(config.OIDCScopes) == 0 {
		config.OIDCScopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
}

// initOIDC initializes OIDC provider and configuration
func (a *Authenticator) initOIDC(ctx context.Context) error {
	if a.config.OIDCIssuer == "" {
		return fmt.Errorf("OIDC_ISSUER is required for OIDC mode")
	}
	if a.config.OIDCClientID == "" {
		return fmt.Errorf("OIDC_CLIENT_ID is required for OIDC mode")
	}
	if a.config.OIDCClientSecret == "" {
		return fmt.Errorf("OIDC_CLIENT_SECRET is required for OIDC mode")
	}
	if a.config.OIDCRedirectURL == "" {
		return fmt.Errorf("OIDC_REDIRECT_URL is required for OIDC mode")
	}

	// Initialize OIDC provider
	provider, err := oidc.NewProvider(ctx, a.config.OIDCIssuer)
	if err != nil {
		return fmt.Errorf("failed to create OIDC provider: %w", err)
	}
	a.provider = provider

	// Configure OAuth2
	a.oauth2Config = &oauth2.Config{
		ClientID:     a.config.OIDCClientID,
		ClientSecret: a.config.OIDCClientSecret,
		RedirectURL:  a.config.OIDCRedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       a.config.OIDCScopes,
	}

	// Create ID token verifier
	a.verifier = provider.Verifier(&oidc.Config{ClientID: a.config.OIDCClientID})

	// Discover the RP-initiated logout endpoint (issue #763). Not every
	// provider advertises one (it's an OpenID Connect RP-Initiated Logout
	// extension, not core discovery) — a missing/malformed claim just leaves
	// endSessionEndpoint empty and HandleLogout degrades to local-only
	// logout, so this is deliberately best-effort and never fails init.
	var discoveryClaims struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	if err := provider.Claims(&discoveryClaims); err == nil {
		a.endSessionEndpoint = discoveryClaims.EndSessionEndpoint
	}

	return nil
}

// RequireAuth is a middleware that requires authentication
func (a *Authenticator) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// In no-auth mode, create a default user treated as holding all roles.
		if a.config.Mode == AuthModeNone {
			if selector := r.URL.Query().Get(devUserQueryParam); selector != "" && a.hasDevUser(selector) {
				http.SetCookie(w, &http.Cookie{
					Name:     devUserCookieName,
					Value:    selector,
					Path:     "/",
					SameSite: http.SameSiteLaxMode,
				})
			}
			ctx := context.WithValue(r.Context(), userContextKey, a.devUser(r))
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		// OIDC mode - check session
		user, err := a.sessions.GetUserInfo(r)
		if err != nil {
			// User not authenticated, redirect to login preserving path and query
			loginURL := fmt.Sprintf("/auth/login?next=%s", url.QueryEscape(r.URL.RequestURI()))
			http.Redirect(w, r, loginURL, http.StatusSeeOther)
			return
		}

		// Add user to context
		ctx := context.WithValue(r.Context(), userContextKey, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireAuthFunc wraps a HandlerFunc with authentication
func (a *Authenticator) RequireAuthFunc(next http.HandlerFunc) http.HandlerFunc {
	return a.RequireAuth(http.HandlerFunc(next)).ServeHTTP
}

type contextKey string

const userContextKey contextKey = "user"

// GetUser retrieves user info from request context
func GetUser(ctx context.Context) *UserInfo {
	user, ok := ctx.Value(userContextKey).(*UserInfo)
	if !ok {
		return nil
	}
	return user
}

// GetAccessToken retrieves the user's access token. Returns "dev-token" in no-auth mode.
func (a *Authenticator) GetAccessToken(r *http.Request) (string, error) {
	if a.config.Mode == AuthModeNone {
		return devTokenForSubject(a.devUser(r).Sub), nil
	}
	return a.sessions.GetAccessToken(r)
}

// CurrentUser reads the UserInfo for a request's own session directly from
// the session store, without requiring RequireAuth/RequireAuthFunc to have
// run first (which is what populates the context GetUser reads from).
//
// This exists for wrapper handlers that need identity immediately after a
// side effect the session store just performed — for example, a post-login
// hook wrapped around HandleCallback, which has no such hook of its own.
// Such a wrapper can capture HandleCallback's response, notice the session
// cookie it just set, attach that cookie to a throwaway *http.Request, and
// call CurrentUser on it to read back the session HandleCallback just wrote
// — see leaflab-ui's handleAuthCallback (#1501, FR2) for a worked example.
//
// In AuthModeNone it mirrors RequireAuth's dev user rather than erroring,
// consistent with GetAccessToken's no-auth-mode behavior.
func (a *Authenticator) CurrentUser(r *http.Request) (*UserInfo, error) {
	if a.config.Mode == AuthModeNone {
		return a.devUser(r), nil
	}
	return a.sessions.GetUserInfo(r)
}

const (
	devUserCookieName = "htmxauth_dev_user"
	devUserQueryParam = "dev_user"
	devIdentityPrefix = "htmxauth-dev:"
)

// devTokenForSubject returns the AuthModeNone access token for a dev
// identity. The default dev user keeps the historical "dev-token"; a
// selected DevUsers identity carries its subject so a downstream
// AuthModeNone gRPC service can resolve the same user.
func devTokenForSubject(sub string) string {
	if sub == "" || sub == "dev-user" {
		return "dev-token"
	}
	return devIdentityPrefix + base64.RawURLEncoding.EncodeToString([]byte(sub))
}

func defaultDevUser() *UserInfo {
	return &UserInfo{
		Sub:               "dev-user",
		PreferredUsername: "developer",
		Name:              "Development User",
		Email:             "dev@localhost",
		EmailVerified:     true,
		Roles:             AllRoles,
		RawClaims:         map[string]interface{}{},
	}
}

func (a *Authenticator) hasDevUser(selector string) bool {
	if selector == "dev-user" {
		return true
	}
	_, ok := a.config.DevUsers[selector]
	return ok
}

// devUser resolves the AuthModeNone synthetic identity for r. Only called
// when Mode == AuthModeNone.
func (a *Authenticator) devUser(r *http.Request) *UserInfo {
	selector := ""
	if r != nil {
		if cookie, err := r.Cookie(devUserCookieName); err == nil {
			selector = cookie.Value
		}
		if query := r.URL.Query().Get(devUserQueryParam); query != "" {
			selector = query
		}
	}
	if selector == "" || selector == "dev-user" {
		return defaultDevUser()
	}
	ident, ok := a.config.DevUsers[selector]
	if !ok {
		return defaultDevUser()
	}
	ident.Roles = AllRoles
	if ident.RawClaims == nil {
		ident.RawClaims = map[string]interface{}{}
	}
	return &ident
}

// WithAccessToken wraps a protected handler to inject the user's access
// token into the request context (via grpcauth.WithUserToken) for gRPC
// forwarding. If the token is unavailable or expired, the caller is
// redirected to re-authenticate at /auth/login, preserving the original
// request URI as the "next" query parameter. HTMX partial requests
// (identified by the HX-Request header) receive an HX-Redirect response
// header plus a 401 status instead of a raw redirect, so the client-side
// htmx runtime performs a full page navigation to the login URL rather than
// swapping the redirect body into a fragment.
//
// Hoisted from manmanv2/ui and tools/app_registry/ui, where this logic was
// byte-for-byte duplicated (convergence spike, #998 FR9 point 1).
func (a *Authenticator) WithAccessToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, err := a.GetAccessToken(r)
		if err != nil {
			loginURL := fmt.Sprintf("/auth/login?next=%s", r.URL.RequestURI())
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", loginURL)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, loginURL, http.StatusSeeOther)
			return
		}
		r = r.WithContext(grpcauth.WithUserToken(r.Context(), token))
		next(w, r)
	}
}

// ReacquireGRPCContext re-acquires r's access token and returns a context
// with it attached via grpcauth.WithUserToken, for a per-delivery gRPC call
// inside a long-lived SSE connection's fragment Render method (a route that
// deliberately skips WithAccessToken -- see that method's doc comment for
// why a connection already streaming can't take a redirect on a stale
// token -- so the token is re-acquired on every delivery instead).
//
// On failure it distinguishes terminal from transient: if a.CurrentUser(r)
// also fails, the session itself is gone, so cancel is invoked (ending the
// stream) and the returned error wraps that session error; otherwise the
// token refresh alone failed and the caller should treat this delivery as
// transient (no bytes written, stream stays open, next delivery retries).
//
// Hoisted from manmanv2/ui, tools/app_registry/ui, and whagent_net/ui,
// where this logic was byte-for-byte (or near-byte-for-byte) duplicated
// across every such fragment's Render.
func (a *Authenticator) ReacquireGRPCContext(r *http.Request, cancel context.CancelFunc) (context.Context, error) {
	token, err := a.GetAccessToken(r)
	if err != nil {
		if _, checkErr := a.CurrentUser(r); checkErr != nil {
			cancel()
			return nil, fmt.Errorf("session lost: %w", checkErr)
		}
		return nil, fmt.Errorf("token refresh failed: %w", err)
	}
	return grpcauth.WithUserToken(r.Context(), token), nil
}

// TryAttachAccessToken attempts to acquire r's access token and attach it
// to ctx via grpcauth.WithUserToken, for an authenticated call an SSE
// handler makes before its stream opens (still on the route that skips
// WithAccessToken, so no redirect is possible here either). Unlike
// ReacquireGRPCContext, there is no established stream yet to end or leave
// open on failure -- callers already degrade this call's own error (e.g.
// falling back to an empty result), so on failure this returns ctx
// unchanged and the token error for the caller to log.
func (a *Authenticator) TryAttachAccessToken(ctx context.Context, r *http.Request) (context.Context, error) {
	token, err := a.GetAccessToken(r)
	if err != nil {
		return ctx, err
	}
	return grpcauth.WithUserToken(ctx, token), nil
}

// HandleLogin initiates the OIDC login flow
func (a *Authenticator) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if a.config.Mode == AuthModeNone {
		// No-auth mode - just redirect to home
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Generate and store state
	state, err := generateState()
	if err != nil {
		http.Error(w, "Failed to generate state", http.StatusInternalServerError)
		return
	}

	// Store state and next URL in session
	nextURL := r.URL.Query().Get("next")
	if nextURL == "" {
		nextURL = "/"
	}
	if err := a.sessions.SetOAuthState(w, r, state, nextURL); err != nil {
		http.Error(w, "Session error", http.StatusInternalServerError)
		return
	}

	// Redirect to authorization URL
	authURL := a.oauth2Config.AuthCodeURL(state)
	http.Redirect(w, r, authURL, http.StatusFound)
}

// HandleCallback handles the OIDC callback
func (a *Authenticator) HandleCallback(w http.ResponseWriter, r *http.Request) {
	if a.config.Mode == AuthModeNone {
		http.Error(w, "Callback not available in no-auth mode", http.StatusNotFound)
		return
	}

	ctx := r.Context()

	// Verify state
	state := r.URL.Query().Get("state")
	valid, err := a.sessions.VerifyOAuthState(r, state)
	if err != nil || !valid {
		http.Error(w, "Invalid state parameter", http.StatusBadRequest)
		return
	}

	// Exchange authorization code for token
	code := r.URL.Query().Get("code")
	oauth2Token, err := a.oauth2Config.Exchange(ctx, code)
	if err != nil {
		http.Error(w, "Failed to exchange token", http.StatusInternalServerError)
		return
	}

	// Extract ID token from OAuth2 token
	rawIDToken, ok := oauth2Token.Extra("id_token").(string)
	if !ok {
		http.Error(w, "No id_token in token response", http.StatusInternalServerError)
		return
	}

	// Verify ID token
	idToken, err := a.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		http.Error(w, "Failed to verify ID token", http.StatusInternalServerError)
		return
	}

	// Store user info in session
	if err := a.sessions.SetUserInfo(w, r, oauth2Token, idToken); err != nil {
		// Log the actual error for debugging
		fmt.Printf("ERROR: Failed to create session: %v\n", err)
		http.Error(w, fmt.Sprintf("Failed to create session: %v", err), http.StatusInternalServerError)
		return
	}

	// Redirect to original page or home
	nextURL := a.sessions.GetNextURL(w, r)
	http.Redirect(w, r, nextURL, http.StatusSeeOther)
}

// HandleLogout logs out the user. It always clears the local session first;
// when the OIDC provider advertises RP-initiated logout (issue #763), it
// then redirects to the provider's end_session_endpoint so the upstream SSO
// session ends too, instead of leaving it alive for a silent re-login.
func (a *Authenticator) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if a.config.Mode == AuthModeNone {
		// No-auth mode - just redirect to home
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	if err := a.sessions.ClearSession(w, r); err != nil {
		// Log error but continue
	}

	if a.endSessionEndpoint != "" {
		http.Redirect(w, r, a.endSessionURL(), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// endSessionURL builds the RP-initiated logout redirect (OpenID Connect
// RP-Initiated Logout 1.0). It identifies the client with client_id rather
// than id_token_hint: neither SessionManager (cookie) nor DBSessionManager
// persists the raw ID token today (only the access/refresh tokens), and
// client_id is an accepted alternative per spec — the only cost is that
// Keycloak shows a "do you want to log out?" confirmation instead of
// logging out silently, which is an acceptable tradeoff against adding a new
// persisted secret across every adopting domain's session store.
func (a *Authenticator) endSessionURL() string {
	u, err := url.Parse(a.endSessionEndpoint)
	if err != nil {
		return "/"
	}
	q := u.Query()
	if a.config.OIDCClientID != "" {
		q.Set("client_id", a.config.OIDCClientID)
	}
	if redirect := a.postLogoutRedirectURL(); redirect != "" {
		q.Set("post_logout_redirect_uri", redirect)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// postLogoutRedirectURL returns where the provider should send the browser
// back to after RP-initiated logout: the configured
// OIDCPostLogoutRedirectURL if set, otherwise OIDCRedirectURL's origin
// ("scheme://host/"). See Config.OIDCPostLogoutRedirectURL's doc comment for
// why an operator may need to override the derived value.
func (a *Authenticator) postLogoutRedirectURL() string {
	if a.config.OIDCPostLogoutRedirectURL != "" {
		return a.config.OIDCPostLogoutRedirectURL
	}
	redirectURL, err := url.Parse(a.config.OIDCRedirectURL)
	if err != nil || redirectURL.Host == "" {
		return ""
	}
	redirectURL.Path = "/"
	redirectURL.RawQuery = ""
	redirectURL.Fragment = ""
	return redirectURL.String()
}

// SessionManager handles user sessions
type SessionManager struct {
	store *sessions.CookieStore
	name  string
	mu    sync.RWMutex
}

// NewSessionManager creates a new session manager
func NewSessionManager(secret string, name string) *SessionManager {
	// Generate a random authentication key if secret is too short
	var authKey []byte
	if len(secret) < 32 {
		authKey = make([]byte, 32)
		rand.Read(authKey)
	} else {
		authKey = []byte(secret)[:32]
	}

	store := sessions.NewCookieStore(authKey)
	store.Options = &sessions.Options{
		Path:     "/",
		MaxAge:   86400, // 24 hours
		HttpOnly: true,
		Secure:   false, // Set to true in production with HTTPS
		SameSite: http.SameSiteLaxMode,
	}

	return &SessionManager{
		store: store,
		name:  name,
	}
}

// GetSession retrieves a session
func (sm *SessionManager) GetSession(r *http.Request) (*sessions.Session, error) {
	return sm.store.Get(r, sm.name)
}

// GetUserInfo retrieves user info from session
func (sm *SessionManager) GetUserInfo(r *http.Request) (*UserInfo, error) {
	session, err := sm.GetSession(r)
	if err != nil {
		return nil, err
	}

	// Check if user is authenticated
	authenticated, ok := session.Values["authenticated"].(bool)
	if !ok || !authenticated {
		return nil, fmt.Errorf("not authenticated")
	}

	// Extract user info
	sub, _ := session.Values["sub"].(string)
	username, _ := session.Values["preferred_username"].(string)
	name, _ := session.Values["name"].(string)
	email, _ := session.Values["email"].(string)
	emailVerified, _ := session.Values["email_verified"].(bool)

	return &UserInfo{
		Sub:               sub,
		PreferredUsername: username,
		Name:              name,
		Email:             email,
		EmailVerified:     emailVerified,
		RawClaims:         map[string]interface{}{}, // Empty since we don't store full claims
	}, nil
}

// SetUserInfo stores user info in session
func (sm *SessionManager) SetUserInfo(w http.ResponseWriter, r *http.Request, token *oauth2.Token, idToken *oidc.IDToken) error {
	session, err := sm.GetSession(r)
	if err != nil {
		return err
	}

	// Extract claims from ID token
	var claims map[string]interface{}
	if err := idToken.Claims(&claims); err != nil {
		return fmt.Errorf("failed to parse claims: %w", err)
	}

	// Store authentication data - only store essential user info to avoid cookie size limits
	session.Values["authenticated"] = true

	// Extract and store only essential claims (keep cookie size small)
	if sub, ok := claims["sub"].(string); ok {
		session.Values["sub"] = sub
	}
	if username, ok := claims["preferred_username"].(string); ok {
		session.Values["preferred_username"] = username
	}
	if name, ok := claims["name"].(string); ok {
		session.Values["name"] = name
	}
	if email, ok := claims["email"].(string); ok {
		session.Values["email"] = email
	}
	// Always write the bool so a later sign-in can flip true to false too.
	session.Values["email_verified"] = parseEmailVerified(claims)

	// Store access token for gRPC forwarding (note: adds ~1-3KB to cookie size)
	session.Values["access_token"] = token.AccessToken

	// Roles: cookie-session path does not persist roles (cookie size limits).
	// Roles are absent (nil) for cookie-backed sessions.

	return session.Save(r, w)
}

// ClearSession clears the session
func (sm *SessionManager) ClearSession(w http.ResponseWriter, r *http.Request) error {
	session, err := sm.GetSession(r)
	if err != nil {
		return err
	}

	// Clear all values
	for key := range session.Values {
		delete(session.Values, key)
	}

	session.Options.MaxAge = -1 // Delete cookie
	return session.Save(r, w)
}

// generateState generates a random state string for OAuth2
func generateState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

// SetOAuthState stores OAuth state in session
func (sm *SessionManager) SetOAuthState(w http.ResponseWriter, r *http.Request, state string, nextURL string) error {
	session, err := sm.GetSession(r)
	if err != nil {
		return err
	}

	session.Values["oauth_state"] = state
	session.Values["oauth_state_created"] = time.Now().Unix()
	if nextURL != "" {
		session.Values["next_url"] = nextURL
	}

	return session.Save(r, w)
}

// VerifyOAuthState verifies the OAuth state parameter
func (sm *SessionManager) VerifyOAuthState(r *http.Request, state string) (bool, error) {
	session, err := sm.GetSession(r)
	if err != nil {
		return false, err
	}

	savedState, ok := session.Values["oauth_state"].(string)
	if !ok || savedState != state {
		return false, nil
	}

	// Check if state is expired (10 minutes)
	created, ok := session.Values["oauth_state_created"].(int64)
	if !ok || time.Now().Unix()-created > 600 {
		return false, nil
	}

	return true, nil
}

// GetAccessToken retrieves the stored access token from session.
// Returns an error if the token is missing or has expired.
func (sm *SessionManager) GetAccessToken(r *http.Request) (string, error) {
	session, err := sm.GetSession(r)
	if err != nil {
		return "", err
	}
	token, ok := session.Values["access_token"].(string)
	if !ok || token == "" {
		return "", fmt.Errorf("no access token in session")
	}
	if isJWTExpired(token) {
		return "", fmt.Errorf("access token expired")
	}
	return token, nil
}

// isJWTExpired decodes the JWT payload (without verification) and checks the exp claim.
// Returns false if the token cannot be parsed, so non-JWT tokens are allowed through.
func isJWTExpired(tokenStr string) bool {
	parts := strings.SplitN(tokenStr, ".", 3)
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return false
	}
	if claims.Exp == 0 {
		return false
	}
	return time.Now().Unix() > claims.Exp
}

// GetNextURL retrieves and clears the next URL from session
func (sm *SessionManager) GetNextURL(w http.ResponseWriter, r *http.Request) string {
	session, err := sm.GetSession(r)
	if err != nil {
		return "/"
	}

	nextURL, ok := session.Values["next_url"].(string)
	if !ok || nextURL == "" {
		return "/"
	}

	// Clear the next URL
	delete(session.Values, "next_url")
	session.Save(r, w)

	return nextURL
}

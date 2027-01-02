// Command ui is whagent-net's standalone agent web UI (M2, issue #2236):
// a Go html/template + templ + HTMX surface, distinct from `api`'s gRPC
// surface and `mcp`'s MCP surface. Every app route requires a signed-in
// Keycloak operator (NFR1) via //libs/go/htmxauth -- there is no
// whagent-net-specific login mechanism and no local user table -- and
// every outbound call to `api` forwards that operator's own access token
// (//libs/go/grpcauth), never a shared service account (mirrors `mcp`'s
// FR10 stance, ARCHITECTURE.md "Identity and auth chaining"). The session
// detail page and its live transcript over an htmxsse.Hub (FR2, issue
// #2242), the ownership-gated start/turn/stop lifecycle controls (FR1,
// issue #2246), and the filtered/paginated session list (FR3/C15, issue
// #2247) that is also the authenticated landing page, are the real pages
// so far; the usage panel (FR4) and the MCP OAuth2 provider (FR9) mount
// onto what this task builds in later tasks under plan #2233.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/sessions"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
	"github.com/whale-net/everything/whagent_net/delegatedgrant"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/ui/linkassert"
	"github.com/whale-net/everything/whagent_net/ui/voiceassets"
)

// config holds `ui`'s configuration, loaded entirely from environment
// variables -- no config files (see ../ENV.md). Variable names mirror
// whagent-net's existing conventions rather than manmanv2/ui's bare
// OIDC_* names: WHAGENT_OIDC_ISSUER/WHAGENT_OIDC_CLIENT_ID/
// WHAGENT_OIDC_CLIENT_SECRET and WHAGENT_API_URL were already documented
// in ENV.md's "Identity" and "Service wiring" sections (for `ui`/`mcp`)
// before this task existed; AUTH_MODE/GRPC_AUTH_MODE/SECRET_KEY/
// PG_DATABASE_URL match manmanv2/ui's and `api`'s own literal names.
type config struct {
	// Addr is the address this binary's HTTP surface listens on.
	Addr string

	// AuthMode is the HTTP-facing auth mode: "none" (dev-only, synthetic
	// dev-user -- see htmxauth.AuthModeNone) or "oidc" (real Keycloak
	// sign-in, NFR1).
	AuthMode string

	// OIDC configuration (required when AuthMode == "oidc").
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string

	// SessionSecret encrypts the DB-backed session store's access/refresh
	// tokens (htmxauth.NewDBSessionManager).
	SessionSecret string

	// DatabaseURL backs htmxauth's DB-backed session manager (ui_sessions
	// table) -- always required, never falls back to cookie-only sessions,
	// mirroring tools/app_registry/ui's NewApp (the converged pattern,
	// #998 FR9 point 1's follow-on): a signed-in operator's access token
	// must be able to refresh, or every session silently breaks 5-15
	// minutes after sign-in. This is a distinct Postgres *table* from
	// whagent_net/session's domain tables (`sessions`, `transcript_event`,
	// ...) even though it shares the same PG_DATABASE_URL connection
	// string as every other whagent-net binary (ENV.md "Database") -- `ui`
	// never queries the domain tables directly, only through `api`'s
	// gRPC surface (ARCHITECTURE.md "every UI is a stateless reader").
	DatabaseURL string

	// APIAddr is `api`'s gRPC address (WHAGENT_API_URL, ../ENV.md
	// "Service wiring") -- the only outbound dependency this binary
	// dials, mirroring `mcp`'s own config.
	APIAddr string

	// GRPCAuthMode gates whether the operator's access token is actually
	// forwarded to `api` on outbound calls (grpcauth.NewUserTokenDialOption).
	// Should match `api`'s own GRPC_AUTH_MODE (ENV.md "`api` server").
	GRPCAuthMode string

	// RabbitMQURL backs the live session detail page's htmxsse.Hub (FR2,
	// NFR2, issue #2242) -- ENV.md's "RabbitMQ (event bus)" section
	// already documents RABBITMQ_URL as applying to `ui`. Unset or an
	// unreachable broker must not fail boot (NFR2's degrade-and-retry
	// stance, mirrored from manmanv2/ui and tools/app_registry/ui's own
	// initializeSSEHub) -- see initializeSSEHub's doc comment.
	RabbitMQURL string

	// UIPublicURL is this binary's own externally-reachable base URL
	// (e.g. https://whagent.example.com) -- FR9/issue #2245's
	// auth.ProviderConfig.Issuer, the base every auth endpoint URL
	// `ui` advertises (`/authorize`, `/token`, `/register`,
	// `/.well-known/oauth-authorization-server`) is built from. Mirrors
	// audience_score_system's ASS_OAUTH_REDIRECT_BASE_URL doubling as
	// auth's issuer (see audience_score_system/ENV.md).
	UIPublicURL string

	// MCPPublicURL is `mcp`'s own externally-reachable base URL -- FR9's
	// auth.ProviderConfig.Resource, the OAuth2 `resource` identifier.
	// Must be byte-identical to what `mcp` itself advertises in its own
	// protected-resource metadata (mcp's dependent task, issue #2245's
	// Context section) -- a mismatch breaks an MCP client's RFC 9728
	// discovery chain.
	MCPPublicURL string

	// GrantClientID/GrantClientSecret/GrantRedirectURI/GrantEncryptionKey
	// configure the single shared confidential Keycloak client
	// //whagent_net/delegatedgrant.Build constructs (issue #2426,
	// FR10/FR13/NFR5/NFR6 of plan #2421) -- WHAGENT_GRANT_CLIENT_ID/
	// _CLIENT_SECRET/_REDIRECT_URI/_ENCRYPTION_KEY (../ENV.md). Distinct
	// from OIDCClientID/OIDCClientSecret above, which only ever verify or
	// forward a token, never mint one (NFR5). Purely additive: nothing
	// built from these is on any request path yet (see
	// initializeDelegatedGrant's doc comment).
	GrantClientID      string
	GrantClientSecret  string
	GrantRedirectURI   string
	GrantEncryptionKey string

	// GrantAdminRole is the Keycloak realm role name that gates
	// FR14/FR15's admin all-operators grant list and revoke page (issue
	// #2433). Checked fresh on every request against
	// app.auth.GetAccessToken(r)'s roles (NFR3) -- never
	// htmxauth.GetUser(ctx).Roles, which caches at sign-in for the full
	// 24h session TTL (see handlers_grants_admin.go's package doc
	// comment). Realm-side creation/assignment of this role is
	// deployment/runbook work, not coded here (out of scope on #2421).
	// Left empty, the admin page 403s for everyone -- there is no
	// "everyone is admin" default.
	GrantAdminRole string

	// AgentAdminRole (WHAGENT_AGENT_ADMIN_ROLE) gates the agent edit and
	// history controls; must match the api's WHAGENT_API_ADMIN_ROLE. Unset
	// hides them for everyone.
	AgentAdminRole string

	// DefaultScope (WHAGENT_UI_DEFAULT_SCOPE) is the one
	// AgentDefinition.Scope (issue #2424's FR1) authorizeConsentGate
	// (handlers_consent.go, issue #2428) requires the operator have an
	// active delegated grant for before /authorize mints an MCP-client
	// credential -- see that file's package doc comment for why this is a
	// single configured scope rather than a live multi-scope chooser.
	// Left empty, the gate is a no-op (matches every other
	// WHAGENT_GRANT_*-gated degrade path in this binary): required only
	// once a deployment actually onboards this consent flow.
	DefaultScope string

	// LinkAssertSigningKey/LinkAssertSigningKeyID (WHAGENT_UI_SIGNING_KEY/
	// WHAGENT_UI_SIGNING_KEY_ID) configure `linkassert.Key`, the FR2
	// link-assertion signing key `ui` holds and mints with itself (issue
	// #2595) -- distinct key material, distinct variable names, and a
	// distinct k8s secret from api/worker's WHAGENT_SIGNING_KEY/
	// WHAGENT_SIGNING_KEY_ID. Unlike this binary's other optional
	// WHAGENT_GRANT_*/RABBITMQ_URL-style config, both are required: `ui`
	// fails startup loudly when either is missing or unparseable (NFR1)
	// -- there is no unsigned or symmetric fallback mode.
	LinkAssertSigningKey   string
	LinkAssertSigningKeyID string

	// ASSLinkURL (WHAGENT_UI_ASS_LINK_URL, issue #2596) is ASS `web`'s
	// public base URL -- the redirect target handleLinkASSStart carries
	// FR2's minted assertion to. This is a gap in the root plan's spec:
	// FR2 never names how `ui` learns that URL, so this task introduces
	// the variable; it must never be folded into any existing variable.
	//
	// Unlike LinkAssertSigningKey/LinkAssertSigningKeyID above, this is
	// optional and degrades non-fatally -- `ui`'s prevailing convention
	// for non-secret optional config (WHAGENT_GRANT_*, WHAGENT_S3_BUCKET).
	// Left empty: FR1's action is not rendered on /grants, and
	// POST /link/ass answers a plain "link flow not configured" response
	// rather than a 500 or a redirect to an empty host. This is what
	// makes the feature safe to land ahead of ASS's own endpoint (#2600).
	ASSLinkURL string

	// Manmanv2LinkURL (WHAGENT_UI_MANMANV2_LINK_URL) is the manmanv2 UI's
	// public base URL, the redirect target of handleLinkManmanv2Start. Same
	// optional/degrading behaviour as ASSLinkURL: empty hides the action.
	Manmanv2LinkURL string
}

func loadConfig() config {
	return config{
		Addr:             getEnv("WHAGENT_UI_ADDR", ":8080"),
		AuthMode:         strings.ToLower(getEnv("AUTH_MODE", "none")),
		OIDCIssuer:       getEnv("WHAGENT_OIDC_ISSUER", ""),
		OIDCClientID:     getEnv("WHAGENT_OIDC_CLIENT_ID", ""),
		OIDCClientSecret: getEnv("WHAGENT_OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:  getEnv("WHAGENT_OIDC_REDIRECT_URI", "http://localhost:8080/auth/callback"),
		SessionSecret:    getEnv("SECRET_KEY", "dev-secret-key-change-in-production"),
		DatabaseURL:      getEnv("PG_DATABASE_URL", ""),
		APIAddr:          getEnv("WHAGENT_API_URL", ""),
		GRPCAuthMode:     strings.ToLower(getEnv("GRPC_AUTH_MODE", "none")),
		RabbitMQURL:      getEnv("RABBITMQ_URL", ""),
		UIPublicURL:      getEnv("WHAGENT_UI_PUBLIC_URL", ""),
		MCPPublicURL:     getEnv("WHAGENT_MCP_PUBLIC_URL", ""),

		GrantClientID:      getEnv("WHAGENT_GRANT_CLIENT_ID", ""),
		GrantClientSecret:  getEnv("WHAGENT_GRANT_CLIENT_SECRET", ""),
		GrantRedirectURI:   getEnv("WHAGENT_GRANT_REDIRECT_URI", ""),
		GrantEncryptionKey: getEnv("WHAGENT_GRANT_ENCRYPTION_KEY", ""),
		GrantAdminRole:     getEnv("WHAGENT_GRANT_ADMIN_ROLE", ""),
		AgentAdminRole:     getEnv("WHAGENT_AGENT_ADMIN_ROLE", ""),
		DefaultScope:       getEnv("WHAGENT_UI_DEFAULT_SCOPE", ""),

		LinkAssertSigningKey:   getEnv("WHAGENT_UI_SIGNING_KEY", ""),
		LinkAssertSigningKeyID: getEnv("WHAGENT_UI_SIGNING_KEY_ID", ""),

		ASSLinkURL: getEnv("WHAGENT_UI_ASS_LINK_URL", ""),

		Manmanv2LinkURL: getEnv("WHAGENT_UI_MANMANV2_LINK_URL", ""),
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// App holds this binary's application state.
type App struct {
	auth    *htmxauth.Authenticator
	session *SessionClient

	// oidcIssuer is the signed-in operator's iss for FR2's read-only
	// gating (isSessionOwner, handlers_session.go) -- cfg.OIDCIssuer
	// verbatim, never a per-token claim; see isSessionOwner's doc comment
	// for why.
	oidcIssuer string

	// sseHub backs the live session detail page (handlers_session_live.go,
	// FR2/NFR2). nil when RabbitMQURL is unset or the broker was
	// unreachable at startup (initializeSSEHub) -- handleSessionEvents
	// degrades to 503 in that case rather than the whole binary failing
	// to boot.
	sseHub *htmxsse.Hub

	// mcpProvider is auth's OAuth2 authorization-server front end
	// (FR9/C27, issue #2245) -- constructed in NewApp, mounted on this
	// binary's mux in setupRoutes on unauthenticated routes (discovery
	// metadata and dynamic client registration must be reachable before
	// an MCP client has any credential at all). Its Resolver reads
	// `ui`'s own Keycloak session (mcpCallerResolver, auth.go) --
	// `/authorize` mints a credential only once the operator is already
	// signed in via app.auth, and (issue #2428) only once
	// authorizeConsentGate (run()) is satisfied, since it wraps this
	// binary's whole mux rather than being registered as its own route.
	mcpProvider *auth.Provider

	// grant is the shared DelegatedGrantSource/Store/Index triple (issue
	// #2426, FR10/FR13/NFR5/NFR6) initializeDelegatedGrant constructs.
	// Zero-valued (every field nil) when WHAGENT_GRANT_*/WHAGENT_OIDC_ISSUER
	// are not configured -- see initializeDelegatedGrant's doc comment.
	// Read by handlers_consent.go's consent flow (issue #2428, FR9) --
	// authorizeConsentGate's degrade-to-no-op path for an unconfigured
	// deployment.
	grant delegatedgrant.Components

	// adminRole is cfg.GrantAdminRole verbatim -- the realm role name
	// handleGrantsAdmin/handleGrantsAdminRevoke's fresh-role gate checks
	// for (FR15/NFR3, issue #2433). Empty means the admin page is
	// unreachable to everyone, not "everyone is admin".
	adminRole string

	// agentAdminRole is cfg.AgentAdminRole; agentTokens overrides auth as the
	// token source in tests.
	agentAdminRole string
	agentTokens    accessTokenReader

	// defaultScope is cfg.DefaultScope verbatim -- the one scope
	// authorizeConsentGate (handlers_consent.go, issue #2428) gates
	// /authorize on. Empty disables that gate entirely.
	defaultScope string

	// consentStore is the signed, httpOnly cookie store
	// handlers_consent.go's savePendingConsent/loadPendingConsent round-trip
	// a pendingConsent through between DelegatedGrantSource.
	// BeginAuthorization and its Keycloak-redirect callback (issue #2428).
	consentStore *sessions.CookieStore

	// linkAssertKey is the FR2 link-assertion signing key (issue #2595)
	// -- linkassert.JWKSHandler serves its public half unauthenticated at
	// linkassert.JWKSPath (setupRoutes), and the browser flow's minting
	// helper (#B, a later task) calls its Mint method. Always non-nil:
	// NewApp fails startup loudly rather than leaving this nil (NFR1).
	linkAssertKey *linkassert.Key

	// assLinkURL is cfg.ASSLinkURL verbatim (WHAGENT_UI_ASS_LINK_URL,
	// issue #2596) -- ASS `web`'s public base URL, read by
	// handlers_link.go's handleLinkASSStart. Empty means the flow is
	// inert: FR1's action is not rendered on /grants and POST /link/ass
	// answers "not configured" rather than 500 or a redirect to an empty
	// host. Unlike linkAssertKey above, NewApp never fails startup over
	// this being empty (NFR1 is scoped to the signing key, not this var).
	assLinkURL string

	// manmanv2LinkURL is cfg.Manmanv2LinkURL verbatim; empty means the
	// "Link manmanv2 identity" flow is inert, like assLinkURL.
	manmanv2LinkURL string

	// publicURL is cfg.UIPublicURL verbatim -- `ui`'s own externally-
	// reachable base URL. handlers_link.go's handleLinkASSStart uses this
	// both as the minted assertion's `iss` and to build the return URL
	// ASS `web` sends the Operator's browser back to
	// ({publicURL}/link/ass/result). Always non-empty: NewApp fails
	// startup when cfg.UIPublicURL is empty (see above).
	publicURL string

	// speechUploadTimeout, speechTranscriptionTimeout and speechReplyTimeout
	// are the route deadline allowances for the speech routes
	// (handlers_speech.go, handlers_speak.go). Zero means the production
	// defaults (60s each, 75s for speaking a reply); tests shorten them.
	speechUploadTimeout        time.Duration
	speechTranscriptionTimeout time.Duration
	speechReplyTimeout         time.Duration
}

// NewApp wires up Keycloak sign-in (NFR1) and the authenticated `api`
// client. A failure here is always a startup-fatal condition -- see
// run()'s logger.Error call at the call site -- never a degrade-and-serve
// path, unlike e.g. the SSE hub some sibling UIs build optimistically.
func NewApp(ctx context.Context, cfg config) (*App, error) {
	var authMode htmxauth.AuthMode
	switch cfg.AuthMode {
	case "none", "":
		authMode = htmxauth.AuthModeNone
	case "oidc":
		authMode = htmxauth.AuthModeOIDC
	default:
		return nil, fmt.Errorf("invalid AUTH_MODE: %s (must be 'none' or 'oidc')", cfg.AuthMode)
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("PG_DATABASE_URL is required: whagent-net-ui always uses DB-backed sessions and never falls back to cookie sessions")
	}
	if cfg.APIAddr == "" {
		return nil, fmt.Errorf("WHAGENT_API_URL is required")
	}
	if cfg.UIPublicURL == "" {
		return nil, fmt.Errorf("WHAGENT_UI_PUBLIC_URL is required")
	}
	if cfg.MCPPublicURL == "" {
		return nil, fmt.Errorf("WHAGENT_MCP_PUBLIC_URL is required")
	}

	// FR2/NFR1 (issue #2595): required at startup, never falls back to an
	// unsigned or symmetric mode -- see linkassert.LoadKey's own
	// validation for the empty/unparseable cases this wraps.
	linkAssertKey, err := linkassert.LoadKey(cfg.LinkAssertSigningKey, cfg.LinkAssertSigningKeyID)
	if err != nil {
		return nil, fmt.Errorf("failed to load link-assertion signing key: %w", err)
	}

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to session DB: %w", err)
	}

	// NewDBSessionManager probes the ui_sessions table before returning; a
	// missing table fails boot here rather than at the first sign-in.
	store, err := htmxauth.NewDBSessionManager(ctx, pool, cfg.SessionSecret, "whagent_net_ui_session")
	if err != nil {
		return nil, fmt.Errorf("failed to initialize session store: %w", err)
	}

	authConfig := htmxauth.Config{
		Mode:             authMode,
		SessionSecret:    cfg.SessionSecret,
		SessionName:      "whagent_net_ui_session",
		OIDCIssuer:       cfg.OIDCIssuer,
		OIDCClientID:     cfg.OIDCClientID,
		OIDCClientSecret: cfg.OIDCClientSecret,
		OIDCRedirectURL:  cfg.OIDCRedirectURL,
	}

	// initOIDC (inside NewAuthenticatorWithDB, oidc.NewProvider) performs
	// Keycloak discovery -- a failure here means the UI cannot start at
	// all, so the caller logs it at ERROR (AGENTS.md "Logging Levels").
	auth, err := htmxauth.NewAuthenticatorWithDB(ctx, authConfig, store)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize authenticator (keycloak discovery): %w", err)
	}

	// Forwards the signed-in operator's own access token on every `api`
	// call (grpcauth.WithUserToken, set by htmxauth.WithAccessToken) --
	// never a shared service account. See config.GRPCAuthMode's doc
	// comment.
	userAuthOpt := grpcauth.NewUserTokenDialOption(grpcauth.AuthMode(cfg.GRPCAuthMode))
	sessionClient, err := NewSessionClient(ctx, cfg.APIAddr, userAuthOpt)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to api at %s: %w", cfg.APIAddr, err)
	}

	app := &App{
		auth:           auth,
		session:        sessionClient,
		oidcIssuer:     cfg.OIDCIssuer,
		sseHub:         initializeSSEHub(cfg),
		adminRole:      cfg.GrantAdminRole,
		agentAdminRole: cfg.AgentAdminRole,
		defaultScope:   cfg.DefaultScope,
		consentStore:   newConsentStore(cfg.SessionSecret),
		linkAssertKey:  linkAssertKey,
		assLinkURL:     cfg.ASSLinkURL,

		manmanv2LinkURL: cfg.Manmanv2LinkURL,
		publicURL:       cfg.UIPublicURL,
	}

	// auth.NewCredentialStore/NewPostgresClientRegistry/
	// NewPostgresAuthCodeStore each preflight their own table (see
	// whagent_net/migrate/schema/migrations/004_mcpauth_credential) and
	// fail loudly, naming the table, if it hasn't been applied yet --
	// exactly like htmxauth.NewDBSessionManager's ui_sessions probe above.
	mcpProvider, err := setupMCPAuth(ctx, pool, cfg, app.mcpCallerResolver())
	if err != nil {
		return nil, fmt.Errorf("failed to initialize auth provider: %w", err)
	}
	app.mcpProvider = mcpProvider

	// Purely additive (issue #2426): constructs the shared delegated-grant
	// triple but wires it onto nothing yet -- see
	// initializeDelegatedGrant's doc comment. Non-fatal only when the
	// feature is entirely unconfigured; a partial configuration is a
	// fatal startup error.
	grant, err := initializeDelegatedGrant(ctx, cfg, pool, logging.Get("main"))
	if err != nil {
		return nil, fmt.Errorf("failed to initialize delegated-grant client: %w", err)
	}
	app.grant = grant

	return app, nil
}

// initializeSSEHub dials RabbitMQ and builds the htmxsse.Hub backing the
// live session detail page (FR2, NFR2, LB7, issue #2242). Mirrors
// manmanv2/ui/main.go's initializeSSEHub (itself mirroring
// tools/app_registry/ui/main.go's) and events.RoutingKey's scheme
// (ARCHITECTURE.md "Event bus").
//
// RabbitMQURL unset or the broker unreachable must not prevent `ui` from
// starting or serving any other route (NFR2's degrade-and-retry stance):
// this returns nil in that case, logged as a WARNING, and
// handleSessionEvents responds 503 so the client's reconnect loop
// retries. Attach is lazy in htmxsse (Hub.Subscribe triggers it), so an
// unreachable-but-configured broker already degrades correctly on its
// own once a connection is returned here.
func initializeSSEHub(cfg config) *htmxsse.Hub {
	logger := logging.Get("main")

	if cfg.RabbitMQURL == "" {
		logger.Warn("RABBITMQ_URL not set; live session updates (/sessions/{id}/events) disabled")
		return nil
	}

	conn, err := rmq.NewConnectionFromURL(cfg.RabbitMQURL)
	if err != nil {
		logger.Warn("failed to connect to RabbitMQ; live session updates (/sessions/{id}/events) disabled", "error", err)
		return nil
	}

	// events.DeclareArgs() matches htmxsse.DefaultAttachFunc's own
	// hardcoded declare call byte-for-byte (topic/durable=true/
	// autoDelete=false/internal=false/noWait=false/args=nil) -- see
	// events.go's doc comment -- so the library's default attach func is
	// used directly rather than a local copy that could drift.
	attachFunc := htmxsse.DefaultAttachFunc(events.ExchangeName, conn)

	hubConfig := htmxsse.DefaultConfig()
	hubConfig.ExchangeName = events.ExchangeName

	return htmxsse.NewHub(attachFunc, hubConfig)
}

// Close releases this App's resources.
func (app *App) Close() error {
	if app.sseHub != nil {
		if err := app.sseHub.Close(); err != nil {
			logging.Get("main").Warn("error closing SSE hub", "error", err)
		}
	}
	if app.session != nil {
		return app.session.Close()
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := loadConfig()

	logging.Configure(logging.Config{
		ServiceName:   "whagent-net-ui",
		Domain:        "whagent-net",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	ctx := context.Background()
	defer logging.Shutdown(ctx) //nolint:errcheck

	logger := logging.Get("main")

	if cfg.AuthMode == "none" || cfg.AuthMode == "" {
		logger.Warn("AUTH_MODE=none — whagent-net-ui is running without Keycloak authentication (development only)")
	} else {
		logger.Info("running in oidc mode")
	}

	app, err := NewApp(ctx, cfg)
	if err != nil {
		logger.Error("failed to initialize application", "error", err)
		return err
	}
	defer app.Close() //nolint:errcheck

	mux := http.NewServeMux()
	app.setupRoutes(mux)

	// authorizeConsentGate wraps the whole mux, outside routing, rather than
	// being registered as its own mux pattern: auth.Provider.Mount above
	// already claims the exact "GET /authorize" pattern, and net/http's
	// ServeMux panics on a duplicate registration of the same pattern -- see
	// handlers_consent.go's package doc comment for the full reasoning.
	var handler http.Handler = app.authorizeConsentGate(mux)

	httpServer := &http.Server{
		Addr:         cfg.Addr,
		Handler:      otelhttp.NewHandler(handler, "whagent-net-ui"),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Graceful shutdown: stop accepting new connections and drain
	// in-flight requests on SIGTERM/SIGINT instead of dropping them
	// (mirrors whagent_net/mcp/main.go's run()).
	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("listening", "addr", cfg.Addr, "api_addr", cfg.APIAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-shutdownCtx.Done()
	logger.Info("shutdown signal received, draining in-flight requests")

	drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(drainCtx); err != nil {
		logger.Warn("graceful shutdown did not complete cleanly", "error", err)
	}
	return nil
}

// setupRoutes registers every route this binary serves. "/healthz" is the
// only unauthenticated app route (used by the chart's health check and
// Tilt); "/login", "/auth/callback", and "/logout" are the Keycloak
// sign-in flow's own public routes (NFR1); every other route is wrapped
// in app.auth.RequireAuthFunc.
//
// "/login" is this task's chosen route name (see components/layout.templ's
// headerRight doc comment for the matching "/logout" decision) -- but
// libs/go/htmxauth.Authenticator's RequireAuth/WithAccessToken hardcode
// their own unauthenticated-redirect target to "/auth/login" (not
// configurable, see auth.go), so "/auth/login" is registered as an alias
// for the exact same handler rather than moved or duplicated in logic.
func (app *App) setupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/healthz", handleHealthz)

	// Browser-held audio ES modules (voiceassets/): public static JS, no
	// auth so the layout's signout module can load on any page.
	mux.Handle("GET /static/voice/", http.StripPrefix("/static/voice/", voiceassets.Handler()))

	// FR2/NFR1 (issue #2595): the link-assertion key's public JWKS,
	// unauthenticated -- same posture as api's own JWKS endpoint. Must
	// never be wrapped in app.auth.RequireAuthFunc.
	mux.Handle(linkassert.JWKSPath, linkassert.JWKSHandler(app.linkAssertKey))

	mux.HandleFunc("/login", app.auth.HandleLogin)
	mux.HandleFunc("/auth/login", app.auth.HandleLogin) // alias: see doc comment above.
	mux.HandleFunc("/auth/callback", app.auth.HandleCallback)
	mux.HandleFunc("/logout", app.auth.HandleLogout)

	// auth's OAuth2 authorization-server endpoints (/authorize, /token,
	// /register, and both discovery metadata documents, FR9/issue #2245)
	// are registered directly on mux here, outside app.auth.RequireAuth --
	// unlike "/", none of setupRoutes' other registrations wrap these in
	// RequireAuthFunc, so there is no blanket auth middleware for Mount to
	// be caught under. Discovery and dynamic client registration must be
	// reachable before an MCP client has any credential at all; /authorize
	// itself is where app.mcpProvider's own Resolver + SignInURL gate
	// access to a signed-in operator, not RequireAuth.
	app.mcpProvider.Mount(mux)

	// Per-domain delegated-grant consent (FR2/FR3/FR5/FR6/FR9/FR12, issue
	// #2428): the standalone entry point (handlers_consent.go's package doc
	// comment). Requires a signed-in operator like every other app route --
	// unlike the auth endpoints above, these are `ui`'s own pages, not
	// an OAuth2 authorization-server surface an MCP client hits directly.
	mux.HandleFunc("GET /mcp/consent", app.auth.RequireAuthFunc(app.handleMCPConsent))
	mux.HandleFunc("POST /mcp/consent", app.auth.RequireAuthFunc(app.handleMCPConsentConfirm))
	mux.HandleFunc("GET /mcp/consent/callback", app.auth.RequireAuthFunc(app.handleMCPConsentCallback))

	// Dashboard at "/" (the landing page) and the session list at /sessions.
	mux.HandleFunc("/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDashboard)))
	mux.HandleFunc("GET /sessions", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionList)))

	// Session lifecycle controls (FR1, issue #2246): start form, turn
	// composer, stop control. Registered ahead of "GET /sessions/{id}"
	// below -- Go 1.22 ServeMux's exact-literal-over-wildcard precedence
	// means "/sessions/new" always wins over "/sessions/{id}" regardless
	// of registration order, but the two are still grouped here so the
	// whole session route family reads top-to-bottom as one block.
	mux.HandleFunc("GET /agents", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentList)))
	mux.HandleFunc("GET /agents/{agent_id}", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentDetail)))
	mux.HandleFunc("GET /agents/{agent_id}/edit", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentEdit)))
	mux.HandleFunc("GET /agents/{agent_id}/history", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentHistory)))
	mux.HandleFunc("POST /agents/{agent_id}/response/format", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentResponseFormat)))
	mux.HandleFunc("POST /agents/{agent_id}/response/check", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentResponseCheck)))
	mux.HandleFunc("POST /agents/{agent_id}", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAgentUpdate)))
	mux.HandleFunc("GET /sessions/new", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleNewSession)))
	mux.HandleFunc("POST /sessions", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleStartSession)))
	mux.HandleFunc("POST /sessions/{id}/turns", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSendTurn)))
	mux.HandleFunc("POST /sessions/{id}/turns/preview", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleTurnResponsePreview)))
	mux.HandleFunc("POST /sessions/{id}/transcriptions", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleTranscribeSpeech)))
	mux.HandleFunc("POST /sessions/{id}/replies/{event_id}/speech", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSpeakReply)))
	mux.HandleFunc("POST /sessions/{id}/stop", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleStopSession)))

	// Session detail (FR2, NFR2, NFR3, NFR4, issue #2242/#2248): full page
	// and its two SSE streams (transcript+state, usage panel). Both SSE
	// routes are wrapped with RequireAuthFunc only, never WithAccessToken
	// -- see handleSessionEvents' doc comment.
	mux.HandleFunc("GET /sessions/{id}", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionDetail)))
	mux.HandleFunc("GET /sessions/{id}/events", app.auth.RequireAuthFunc(app.handleSessionEvents))
	mux.HandleFunc("GET /sessions/{id}/usage-events", app.auth.RequireAuthFunc(app.handleSessionUsageEvents))

	// Self-service per-domain grant list and revoke page (FR16/FR17, issue
	// #2432): GET /grants lists grantable scopes from `api`, so it needs
	// WithAccessToken; the revoke POST never calls `api`.
	mux.HandleFunc("GET /cost", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleCost)))
	mux.HandleFunc("GET /grants", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleGrants)))
	mux.HandleFunc("POST /grants/revoke", app.auth.RequireAuthFunc(app.handleGrantsRevoke))

	// Explicit, Operator-initiated "Link ASS identity" action (FR1/FR2/
	// FR10/FR13/NFR2, issue #2596): both routes sit behind
	// app.auth.RequireAuthFunc only -- there is no API, gRPC, or
	// token-authenticated path to either (FR13).
	mux.HandleFunc("POST /link/ass", app.auth.RequireAuthFunc(app.handleLinkASSStart))
	mux.HandleFunc("GET /link/ass/result", app.auth.RequireAuthFunc(app.handleLinkASSResult))
	mux.HandleFunc("POST /link/manmanv2", app.auth.RequireAuthFunc(app.handleLinkManmanv2Start))
	mux.HandleFunc("GET /link/manmanv2/result", app.auth.RequireAuthFunc(app.handleLinkManmanv2Result))
	mux.HandleFunc("POST /unlink/manmanv2", app.auth.RequireAuthFunc(app.handleUnlinkManmanv2Start))

	// Admin all-operators grant list and revoke page (FR14/FR15/NFR3, issue
	// #2433): app.grant.Store/Index is intentionally NOT threaded through
	// WithAccessToken here either -- neither handler calls `api`. The
	// admin-role gate itself (Implementation phase) still needs a freshly
	// refreshed access token, read via app.auth.GetAccessToken(r) directly
	// inside the handler -- never htmxauth.GetUser(ctx)'s cached Roles, see
	// handlers_grants_admin.go's package doc comment (NFR3).
	mux.HandleFunc("GET /admin/grants", app.auth.RequireAuthFunc(app.handleGrantsAdmin))
	mux.HandleFunc("POST /admin/grants/revoke", app.auth.RequireAuthFunc(app.handleGrantsAdminRevoke))
}

func handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `{"status":"ok"}`)
}

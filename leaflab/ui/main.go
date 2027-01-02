// Command leaflab-ui is LeafLab's HTMX/templ web app. It signs a user in
// via OIDC, resolves them to a local leaflab_user row (FR2), keeps them
// signed in across visits with a server-side session (FR3), and calls
// leaflab-api on their behalf, forwarding the signed-in user's own access
// token (NFR2) — this package's only direct database use is htmxauth's
// session storage plus the leaflab_user upsert, never leaflab domain
// tables (board, sensor, sensor_reading, or any v_* view).
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"google.golang.org/grpc"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/ui/setuphelp"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/logging"
)

// sessionName is used as both the DB session store's name (the row-scoping
// key htmxauth.NewDBSessionManager persists sessions under) and the browser
// cookie name it derives from that argument.
const sessionName = "leaflab-ui"

// Config holds the application configuration, loaded entirely from
// environment variables — no config files (see ENV.md).
type Config struct {
	Host     string
	Port     string
	AuthMode string

	// OIDC configuration (required when AuthMode == "oidc"). This is the
	// UI's own OIDC client, distinct from leaflab-api's
	// (leaflab/api/ENV.md's GRPC_OIDC_CLIENT_ID) — see ENV.md's "Two OIDC
	// clients" note.
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string

	// Session
	SessionSecret string

	// DatabaseURL backs htmxauth's DB-backed session manager and the
	// leaflab_user upsert (FR2). Always required (NFR3) — this UI never
	// falls back to cookie-only sessions; see NewApp.
	DatabaseURL string

	// leaflab-api gRPC endpoint.
	APIURL string
	// gRPC auth mode for forwarding the user's own token to leaflab-api.
	GRPCAuthMode string

	// Dedicated OAuth grant client configuration (optional). When any of
	// these are set, leaflab-ui initializes grantflow.Consent to run the
	// one-time Keycloak offline-grant consent flow for agent sessions.
	GrantClientID      string
	GrantClientSecret  string
	GrantRedirectURI   string
	GrantEncryptionKey string

	// MCP OAuth2 authorization-server configuration (optional). When
	// MCPPublicURL is set, leaflab-ui mounts libs/go/auth's /authorize,
	// /token, /register, and discovery endpoints backed by Postgres.
	MCPPublicURL string
	UIPublicURL  string

	// RabbitMQURL is the broker board events arrive on (optional). Unset,
	// open board pages update on the heartbeat only.
	RabbitMQURL string

	// SetupHelp is the setup help backend configuration (off by default).
	SetupHelp setuphelp.Config
}

// LoadConfig loads configuration from environment variables.
func LoadConfig() *Config {
	return &Config{
		Host:             getEnv("HOST", "0.0.0.0"),
		Port:             getEnv("PORT", "8000"),
		AuthMode:         strings.ToLower(getEnv("AUTH_MODE", "none")),
		OIDCIssuer:       getEnv("OIDC_ISSUER", ""),
		OIDCClientID:     getEnv("OIDC_CLIENT_ID", ""),
		OIDCClientSecret: getEnv("OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:  getEnv("OIDC_REDIRECT_URI", "http://localhost:8000/auth/callback"),
		SessionSecret:    getEnv("SECRET_KEY", "dev-secret-key-change-in-production"),
		// PG_DATABASE_URL matches the variable every other LeafLab
		// component reads (see ../api/ENV.md) — deliberately not
		// "DATABASE_URL".
		DatabaseURL:        getEnv("PG_DATABASE_URL", ""),
		APIURL:             getEnv("LEAFLAB_API_URL", "leaflab-api:50051"),
		GRPCAuthMode:       strings.ToLower(getEnv("GRPC_AUTH_MODE", "none")),
		GrantClientID:      firstEnv("GRANT_OIDC_CLIENT_ID", grantflow.EnvClientID),
		GrantClientSecret:  firstEnv("GRANT_OIDC_CLIENT_SECRET", grantflow.EnvClientSecret),
		GrantRedirectURI:   getEnv(grantflow.EnvRedirectURI, ""),
		GrantEncryptionKey: getEnv(grantflow.EnvEncryptionKey, ""),
		MCPPublicURL:       strings.TrimRight(getEnv("MCP_PUBLIC_URL", ""), "/"),
		UIPublicURL:        strings.TrimRight(getEnv("UI_PUBLIC_URL", ""), "/"),
		RabbitMQURL:        getEnv("RABBITMQ_URL", ""),
		SetupHelp:          setuphelp.ConfigFromEnv(),
	}
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if value := os.Getenv(k); value != "" {
			return value
		}
	}
	return ""
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// App holds the application state.
type App struct {
	config      *Config
	auth        *htmxauth.Authenticator
	api         *LeafLabClient
	userAuthOpt grpc.DialOption
	sessionMgr  *htmxauth.DBSessionManager
	// pool backs the FR2 leaflab_user upsert in handlers_auth.go — the only
	// other direct database use besides htmxauth's own session storage
	// (NFR2: this UI never queries board/sensor/sensor_reading/v_* itself).
	pool   *pgxpool.Pool
	logger *slog.Logger
	// apiTokens mints, lists and revokes the signed-in user's API tokens
	// (handlers_apitokens.go) over the leaflab_api_token table.
	apiTokens auth.NamedCredentialStore
	// changeAccess reads and sets credentials' change access, and mints the
	// /tokens page tokens.
	changeAccess changeAccessStore
	// grantConsent handles the one-time Keycloak consent callback when the
	// dedicated grant client is configured (GRANT_OIDC_CLIENT_ID / grantflow).
	grantConsent *grantflow.Consent
	// mcpProvider serves the OAuth2 authorization-server endpoints
	// (/authorize, /token, /register, discovery) for leaflab-mcp.
	mcpProvider *auth.Provider
	// exportExchanger exchanges a verified named/self-serve credential's
	// subject for a read-only grant-client JWT used by GET /api/v1/export.
	exportExchanger exportTokenExchanger
	// grantsUnavailable is set under OIDC when there is no separate login
	// client for agent and export grants.
	grantsUnavailable bool
	// setupHelp backs the setup help page (handlers_setup_help.go). Nil only
	// when a test injects no backend; NewApp always wires a service.
	setupHelp setupHelpBackend
	// setupHelpClient is the whagent-net gRPC client owned by the setup help
	// backend, closed with the app.
	setupHelpClient *setuphelp.WhagentClient
	// liveHub fans board events out to open board pages.
	liveHub *htmxsse.Hub
	// streamsDone ends open event streams so shutdown does not wait on them.
	streamsDone <-chan struct{}
	// liveClose releases the broker connection.
	liveClose func() error
	// exportClientOverride and exportAudit allow unit tests to inject fakes
	// for GET /api/v1/export without a live gRPC server or Postgres pool.
	exportClientOverride exportReadingsClient
	exportAudit          exportAuditRecorder
}

// NewApp creates a new application instance.
func NewApp(ctx context.Context, config *Config) (*App, error) {
	logger := logging.Get("ui")

	var authMode htmxauth.AuthMode
	switch config.AuthMode {
	case "none", "":
		authMode = htmxauth.AuthModeNone
		logger.Warn("running in NO-AUTH mode (development only)")
	case "oidc":
		authMode = htmxauth.AuthModeOIDC
		logger.Info("running in OIDC auth mode")
	default:
		return nil, fmt.Errorf("invalid AUTH_MODE: %s (must be 'none' or 'oidc')", config.AuthMode)
	}

	// This UI always uses DB-backed sessions (NFR3): without server-side
	// session storage, authenticated gRPC calls cannot outlive the first
	// token expiry, and a silent downgrade to cookie-only sessions would
	// turn a startup error into intermittent mid-session failures. Copied
	// from tools/app_registry/ui/main.go's NewApp, not manmanv2/ui's
	// DatabaseURL-optional fallback — see libs/go/htmxauth/README.md
	// § Convergence spike, Point 2.
	if config.DatabaseURL == "" {
		return nil, fmt.Errorf("PG_DATABASE_URL is required: leaflab-ui always uses DB-backed sessions and never falls back to cookie sessions")
	}

	authConfig := htmxauth.Config{
		Mode:             authMode,
		SessionSecret:    config.SessionSecret,
		SessionName:      sessionName,
		OIDCIssuer:       config.OIDCIssuer,
		OIDCClientID:     config.OIDCClientID,
		OIDCClientSecret: config.OIDCClientSecret,
		OIDCRedirectURL:  config.OIDCRedirectURL,
	}
	if authMode == htmxauth.AuthModeNone {
		authConfig.DevUsers = devUsers()
	}

	pool, err := db.NewPool(ctx, config.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to session DB: %w", err)
	}
	// NewDBSessionManager probes the ui_sessions table before returning; a
	// missing table (migration 014 not yet applied) fails boot here with a
	// message naming the table and migration.
	store, err := htmxauth.NewDBSessionManager(ctx, pool, config.SessionSecret, sessionName)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize session store: %w", err)
	}
	apiTokens, err := apitoken.NewStore(ctx, pool)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize API token store: %w", err)
	}

	var grantConsent *grantflow.Consent
	var exportExchanger exportTokenExchanger
	separateGrantClient := apitoken.SeparateGrantClient(config.GrantClientID, config.OIDCClientID)
	grantsUnavailable := authMode == htmxauth.AuthModeOIDC && !separateGrantClient
	if grantsUnavailable {
		logger.Warn("agent and export access disabled: GRANT_OIDC_CLIENT_ID is unset or is the UI's own client")
	}
	if separateGrantClient {
		grantComponents, err := grantflow.Build(ctx, grantflow.Config{
			Issuer:              config.OIDCIssuer,
			ClientID:            config.GrantClientID,
			ClientSecret:        config.GrantClientSecret,
			RedirectURI:         config.GrantRedirectURI,
			EncryptionKeySecret: config.GrantEncryptionKey,
		}, pool)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize grantflow: %w", err)
		}
		callbackPath := "/agents/consent/callback"
		if u, err := url.Parse(config.GrantRedirectURI); err == nil && u.Path != "" {
			callbackPath = u.Path
		}
		grantConsent = &grantflow.Consent{
			Components:     grantComponents,
			Grant:          grantflow.DefaultGrant,
			Subject:        apiTokenIdentity,
			Secret:         config.SessionSecret,
			CallbackPath:   callbackPath,
			SignInURL:      "/auth/login",
			Logger:         logger,
			ResumePrefixes: []string{"/agents"},
		}
		if config.OIDCIssuer != "" {
			verifierAudience := getEnv("GRPC_OIDC_CLIENT_ID", config.GrantClientID)
			verifier, err := grpcauth.NewOIDCVerifier(ctx, config.OIDCIssuer, verifierAudience)
			if err != nil {
				return nil, fmt.Errorf("failed to initialize export token verifier: %w", err)
			}
			exportExchanger = grantflow.Exchanger{
				Source:   grantComponents.Source,
				Grant:    grantflow.DefaultGrant,
				Verifier: verifier,
			}
		}
	}

	authClient, err := htmxauth.NewAuthenticatorWithDB(ctx, authConfig, store)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize authenticator: %w", err)
	}

	resolveSubject := func(r *http.Request) (string, bool) {
		user, err := authClient.CurrentUser(r)
		if err != nil || user == nil || user.Sub == "" {
			return "", false
		}
		return user.Sub, true
	}
	if grantConsent != nil {
		grantConsent.Subject = resolveSubject
	}

	var mcpProvider *auth.Provider
	uiIssuer := config.UIPublicURL
	if uiIssuer == "" {
		if u, err := url.Parse(config.OIDCRedirectURL); err == nil && u.Scheme != "" && u.Host != "" {
			uiIssuer = u.Scheme + "://" + u.Host
		}
	}
	if config.MCPPublicURL != "" && uiIssuer != "" && !grantsUnavailable {
		mcpProvider, _, err = auth.NewPostgresProvider(ctx, auth.PostgresProviderConfig{
			Pool:         pool,
			Issuer:       uiIssuer,
			Resource:     config.MCPPublicURL,
			ResourceName: "LeafLab MCP",
			SignInURL:    "/auth/login",
			Resolver:     auth.CallerResolverFunc(resolveSubject),
			Credentials: auth.StoreConfig{
				TableName:    apitoken.TableName,
				NameColumn:   "name",
				OriginColumn: "origin",
			},
		})
		if err != nil {
			return nil, fmt.Errorf("failed to initialize mcp oauth provider: %w", err)
		}
	}

	// Forwards the logged-in user's own access token on every leaflab-api
	// call (NFR2) — no service account credentials of the UI's own.
	userAuthOpt := grpcauth.NewUserTokenDialOption(grpcauth.AuthMode(config.GRPCAuthMode))

	api, err := NewLeafLabClient(ctx, config.APIURL, userAuthOpt)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize leaflab-api gRPC client: %w", err)
	}

	liveHub, liveClose := newBoardEventsHub(config.RabbitMQURL, logger)

	// Setup help is off by default, and an unavailable whagent-net or missing
	// credentials must not stop the rest of the UI from serving.
	var setupHelpClient *setuphelp.WhagentClient
	if config.SetupHelp.Enabled {
		client, clientErr := setuphelp.NewWhagentClient(ctx, config.SetupHelp)
		if clientErr != nil {
			logger.Warn("setup help whagent client unavailable", "err", clientErr)
		} else {
			setupHelpClient = client
		}
	}
	setupHelpService := setuphelp.NewService(config.SetupHelp, pool, setupHelpClient, logger)

	return &App{
		liveHub:           liveHub,
		liveClose:         liveClose,
		config:            config,
		grantsUnavailable: grantsUnavailable,
		auth:              authClient,
		api:               api,
		userAuthOpt:       userAuthOpt,
		sessionMgr:        store,
		pool:              pool,
		logger:            logger,
		apiTokens:         apiTokens,
		changeAccess:      apiTokens,
		grantConsent:      grantConsent,
		mcpProvider:       mcpProvider,
		exportExchanger:   exportExchanger,
		exportAudit:       pgExportAuditRecorder{pool: pool},
		setupHelp:         setupHelpService,
		setupHelpClient:   setupHelpClient,
	}, nil
}

// log returns app.logger, falling back to slog.Default() for an App built
// directly as a struct literal (e.g. in unit tests) rather than via NewApp.
func (app *App) log() *slog.Logger {
	if app.logger != nil {
		return app.logger
	}
	return slog.Default()
}

// Close cleans up application resources.
func (app *App) Close() error {
	if app.liveHub != nil {
		app.liveHub.Close() //nolint:errcheck
	}
	if app.liveClose != nil {
		if err := app.liveClose(); err != nil {
			app.log().Warn("closing board events broker connection", "err", err)
		}
	}
	if app.setupHelpClient != nil {
		if err := app.setupHelpClient.Close(); err != nil {
			app.log().Warn("closing setup help whagent client", "err", err)
		}
	}
	if app.pool != nil {
		app.pool.Close()
	}
	if app.api != nil {
		return app.api.Close()
	}
	return nil
}

func main() {
	config := LoadConfig()
	ctx := context.Background()

	logging.Configure(logging.Config{
		ServiceName:   "leaflab-ui",
		Domain:        "leaflab",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	defer logging.Shutdown(ctx) //nolint:errcheck

	logger := logging.Get("main")
	logger.Info("starting leaflab-ui")

	app, err := NewApp(ctx, config)
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	defer app.Close() //nolint:errcheck

	mux := http.NewServeMux()
	app.setupRoutes(mux)

	var handler http.Handler = mux
	if app.grantConsent != nil {
		handler = app.grantConsent.GateAuthorize(handler)
	}

	addr := fmt.Sprintf("%s:%s", config.Host, config.Port)
	server := &http.Server{
		Addr:         addr,
		Handler:      otelhttp.NewHandler(handler, "leaflab-ui"),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	streams, endStreams := context.WithCancel(context.Background())
	app.streamsDone = streams.Done()
	server.RegisterOnShutdown(endStreams)

	// Graceful shutdown: stop accepting new connections and drain
	// in-flight requests on SIGTERM/SIGINT instead of dropping them.
	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("server listening", "addr", addr, "leaflab_api", config.APIURL)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server failed: %v", err)
		}
	}()

	<-shutdownCtx.Done()
	logger.Info("shutdown signal received, draining in-flight requests")

	drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(drainCtx); err != nil {
		logger.Warn("graceful shutdown did not complete cleanly", "err", err)
	}
}

// routeRegistrar is the part of *http.ServeMux that setupRoutes uses, so a
// test can record every registered pattern.
type routeRegistrar interface {
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

func (app *App) setupRoutes(mux routeRegistrar) {
	// Public routes — must sit outside the auth wrapper, or the sign-in
	// page itself would redirect to sign-in.
	mux.HandleFunc("/health", app.handleHealth)
	mux.HandleFunc("GET /api/v1/export", app.handleExport)
	mux.HandleFunc("/auth/login", app.auth.HandleLogin)
	// handleAuthCallback wraps htmxauth's HandleCallback with the FR2
	// leaflab_user upsert-on-sign-in — see handlers_auth.go.
	mux.HandleFunc("/auth/callback", app.handleAuthCallback)
	mux.HandleFunc("/auth/logout", app.auth.HandleLogout)

	// Protected routes. Being authenticated is the only requirement for M1
	// (FR1) — no role check, no leaflab_user_role lookup, no owner filter
	// gates any route here; authorization lands in M2.
	mux.HandleFunc("/", app.auth.RequireAuthFunc(app.withAccessToken(app.handleHome)))
	mux.HandleFunc("/boards", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBoards)))
	// handleBoardDetail (#1503: FR6, FR7) -- every sensor on one board.
	mux.HandleFunc("/boards/{board_id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBoardDetail)))
	// Board sharing (handlers_sharing.go): both directions on /sharing, the
	// owner's Share action on a board page, and withdraw/remove by share id.
	mux.HandleFunc("GET /sharing", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSharing)))
	mux.HandleFunc("POST /boards/{board_id}/share", app.auth.RequireAuthFunc(app.withAccessToken(app.handleShareBoard)))
	mux.HandleFunc("POST /shares/{share_id}/withdraw", app.auth.RequireAuthFunc(app.withAccessToken(app.handleWithdrawShare)))
	mux.HandleFunc("POST /shares/{share_id}/remove", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRemoveShare)))
	// Household shares (M17-08, handlers_sharing.go): the owner's Share-with-
	// household action on one board page and on one location page, and
	// withdrawing one open household share. All three go through the M17-04
	// web-sign-in-only share RPCs; this UI adds no access filtering.
	mux.HandleFunc("POST /boards/{board_id}/share/household", app.auth.RequireAuthFunc(app.withAccessToken(app.handleShareBoardWithHousehold)))
	mux.HandleFunc("POST /regions/{region_id}/share/household", app.auth.RequireAuthFunc(app.withAccessToken(app.handleShareRegionWithHousehold)))
	mux.HandleFunc("POST /household-shares/{share_id}/withdraw", app.auth.RequireAuthFunc(app.withAccessToken(app.handleWithdrawHouseholdShare)))
	// Households (M17-03, handlers_household.go): the /household page, the
	// manager's create, invite, cancel-invitation and remove-member POST
	// targets, the invitee's accept and decline, and leaving. Every write goes
	// through the M17-02 web-sign-in-only household RPCs; this UI adds no
	// access filtering.
	mux.HandleFunc("GET /household", app.auth.RequireAuthFunc(app.withAccessToken(app.handleHousehold)))
	mux.HandleFunc("POST /household/create", app.auth.RequireAuthFunc(app.withAccessToken(app.handleCreateHousehold)))
	mux.HandleFunc("POST /household/invitations", app.auth.RequireAuthFunc(app.withAccessToken(app.handleInviteToHousehold)))
	mux.HandleFunc("POST /household/invitations/{invitation_id}/accept", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRespondToInvitation)))
	mux.HandleFunc("POST /household/invitations/{invitation_id}/decline", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRespondToInvitation)))
	mux.HandleFunc("POST /household/invitations/{invitation_id}/cancel", app.auth.RequireAuthFunc(app.withAccessToken(app.handleCancelHouseholdInvitation)))
	mux.HandleFunc("POST /household/members/{user_id}/remove", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRemoveHouseholdMember)))
	mux.HandleFunc("POST /household/leave", app.auth.RequireAuthFunc(app.withAccessToken(app.handleLeaveHousehold)))
	// The event stream skips WithAccessToken: a stream cannot take a redirect,
	// so the token is re-acquired on each delivery.
	mux.HandleFunc("GET /boards/{board_id}/events", app.auth.RequireAuthFunc(app.handleBoardEvents))
	mux.HandleFunc("GET /boards/{board_id}/dashboard", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBoardDashboard)))
	mux.HandleFunc("GET /boards/{board_id}/timeline", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSensorTimeline)))
	// handleRenameBoard (#1767: FR3) -- owner-only inline board rename,
	// re-renders the "#board-header" fragment via HTMX.
	mux.HandleFunc("POST /enrolment-codes", app.auth.RequireAuthFunc(app.withAccessToken(app.handleCreateEnrolmentCode)))
	mux.HandleFunc("POST /boards/{board_id}/repair-code", app.auth.RequireAuthFunc(app.withAccessToken(app.handleCreateRepairCode)))
	mux.HandleFunc("POST /boards/{board_id}/rename", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRenameBoard)))
	mux.HandleFunc("POST /boards/{board_id}/release", app.auth.RequireAuthFunc(app.withAccessToken(app.handleReleaseBoard)))
	mux.HandleFunc("POST /boards/{board_id}/firmware/approve", app.auth.RequireAuthFunc(app.withAccessToken(app.handleApproveRelease)))
	// handleSetBoardRegion (#2318: FR10, FR11) -- the recorded-region
	// set/change/clear control's POST target, re-renders the
	// "#board-region-card" fragment via HTMX.
	mux.HandleFunc("POST /boards/{board_id}/region", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetBoardRegion)))
	// handleRenameSensor (#1770: FR4) -- the per-sensor inline rename
	// form's POST target, rendered only for the board's owner.
	mux.HandleFunc("POST /boards/{board_id}/chips", app.auth.RequireAuthFunc(app.withAccessToken(app.handleAddChip)))
	mux.HandleFunc("POST /sensors/{sensor_id}/rewire", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRewireChip)))
	mux.HandleFunc("POST /sensors/{sensor_id}/rename", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRenameSensor)))
	mux.HandleFunc("POST /sensors/{sensor_id}/retire", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRetireSensor)))
	// handlePlaceSensor (#2318: FR7) -- the per-sensor place/move picker's
	// POST target, rendered only for the board's owner.
	mux.HandleFunc("POST /sensors/{sensor_id}/place", app.auth.RequireAuthFunc(app.withAccessToken(app.handlePlaceSensor)))
	// handleSensorHistory (#1504: FR8, FR9, FR10) -- one sensor's reading
	// history chart. handleSensorHistoryData is the small JSON endpoint
	// its chart fetches range data from on every preset click or
	// drag-select (never on a timer, NFR1).
	mux.HandleFunc("/sensors/{sensor_id}/history", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSensorHistory)))
	mux.HandleFunc("/sensors/{sensor_id}/history/data", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSensorHistoryData)))
	// handleAdminBoards/handleReassignBoardOwner/handleClearBoardOwner
	// (#1777: FR11-FR14) -- the admin-only ownership correction screen.
	// Wrapped in the same auth chain as every other route here; the real
	// admin-only enforcement is server-side requireAdmin on the four
	// backing RPCs (NFR1), not this wrapper.
	mux.HandleFunc("/admin/boards", app.auth.RequireAuthFunc(app.withAccessToken(app.handleAdminBoards)))
	mux.HandleFunc("POST /admin/boards/{board_id}/reassign", app.auth.RequireAuthFunc(app.withAccessToken(app.handleReassignBoardOwner)))
	mux.HandleFunc("POST /admin/boards/{board_id}/clear", app.auth.RequireAuthFunc(app.withAccessToken(app.handleClearBoardOwner)))
	// Admin support access (M16-03): pick one user, enter a reason and start
	// a 60-minute view-only access, and end an active one.
	mux.HandleFunc("GET /admin/support", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportAccessPage)))
	mux.HandleFunc("POST /admin/support", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportAccessStart)))
	mux.HandleFunc("POST /admin/support/{id}/end", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportAccessEnd)))
	// Support views (M16-06): view-only pages of one user's content under
	// /support/{access_id}. Only these handlers attach the support-access
	// metadata; ordinary pages in the same session never do.
	mux.HandleFunc("GET /support/{access_id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewHome)))
	mux.HandleFunc("GET /support/{access_id}/boards", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewBoards)))
	mux.HandleFunc("GET /support/{access_id}/boards/{board_id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewBoardDetail)))
	mux.HandleFunc("GET /support/{access_id}/boards/{board_id}/events", app.auth.RequireAuthFunc(app.handleSupportViewBoardEvents))
	mux.HandleFunc("GET /support/{access_id}/boards/{board_id}/dashboard", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewBoardDashboard)))
	mux.HandleFunc("GET /support/{access_id}/boards/{board_id}/timeline", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewSensorTimeline)))
	mux.HandleFunc("GET /support/{access_id}/sensors/{sensor_id}/history", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewSensorHistory)))
	mux.HandleFunc("GET /support/{access_id}/sensors/{sensor_id}/history/data", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewSensorHistoryData)))
	mux.HandleFunc("GET /support/{access_id}/regions", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewRegions)))
	mux.HandleFunc("GET /support/{access_id}/regions/{region_id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewRegionDetail)))
	mux.HandleFunc("GET /support/{access_id}/regions/{region_id}/dashboard", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewRegionDashboard)))
	mux.HandleFunc("GET /support/{access_id}/dashboards/types", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewSensorTypePicker)))
	mux.HandleFunc("GET /support/{access_id}/dashboards/types/{sensor_type}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportViewSensorTypeDashboard)))
	// handleRegions/handleRegionDetail (#2317: FR6) -- the regions screen:
	// the whole forest at "/regions", one region's subtree at
	// "/regions/{region_id}" (drill-down). Both renders are exactly what
	// GetRegionTree returned, counts included, nothing recomputed locally.
	// handleCreateRegion/handleRenameRegion/handleReparentRegion (#2317:
	// FR1, FR2, FR3, FR5) -- the three write paths' POST targets. Owner
	// authz is enforced server-side by the backing RPCs (NFR2); RegionTreeNode
	// carries no ownership signal, so this UI adds no local ownership check
	// and renders the forms for every region.
	// API tokens (handlers_apitokens.go): the signed-in user's own tokens for
	// dev_ota and CI. The page and revoke need only a signed-in user; the
	// store scopes every read and write to that user's sub.
	mux.HandleFunc("/tokens", app.auth.RequireAuthFunc(app.handleAPITokens))
	mux.HandleFunc("POST /tokens", app.auth.RequireAuthFunc(app.handleCreateAPIToken))
	mux.HandleFunc("POST /tokens/{id}/revoke", app.auth.RequireAuthFunc(app.handleRevokeAPIToken))
	mux.HandleFunc("POST /tokens/{id}/change-access/withdraw", app.auth.RequireAuthFunc(app.handleWithdrawAPITokenChangeAccess))
	mux.HandleFunc("GET /agents", app.auth.RequireAuthFunc(app.handleAgentCredentials))
	mux.HandleFunc("POST /agents/{id}/revoke", app.auth.RequireAuthFunc(app.handleRevokeAgentCredential))
	mux.HandleFunc("POST /agents/{id}/change-access/grant", app.auth.RequireAuthFunc(app.handleGrantAgentChangeAccess))
	mux.HandleFunc("POST /agents/{id}/change-access/withdraw", app.auth.RequireAuthFunc(app.handleWithdrawAgentChangeAccess))
	mux.HandleFunc("GET /notebooks", app.auth.RequireAuthFunc(app.handleNotebookCredentials))
	mux.HandleFunc("POST /notebooks", app.auth.RequireAuthFunc(app.handleCreateNotebookCredential))
	mux.HandleFunc("POST /notebooks/{id}/revoke", app.auth.RequireAuthFunc(app.handleRevokeNotebookCredential))
	if app.grantConsent != nil {
		mux.HandleFunc("GET "+app.grantConsent.CallbackPath, app.grantConsent.HandleCallback)
	}
	if app.mcpProvider != nil {
		app.mcpProvider.Mount(mux)
	} else if app.grantsUnavailable {
		// Without these, "/" would answer an agent's sign-in with the home page.
		for _, path := range []string{"/authorize", "/token", "/register"} {
			mux.HandleFunc(path, handleAgentAccessUnavailable)
		}
	}
	mux.HandleFunc("GET /support-trail", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSupportTrail)))
	mux.HandleFunc("/settings", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSettings)))
	mux.HandleFunc("POST /settings/time-zone", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetUserTimeZone)))
	mux.HandleFunc("POST /settings/setup-agent-changes", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetSetupAgentChanges)))
	mux.HandleFunc("/regions", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRegions)))
	mux.HandleFunc("/regions/{region_id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRegionDetail)))
	mux.HandleFunc("GET /regions/{region_id}/dashboard", app.auth.RequireAuthFunc(app.withAccessToken(app.handleLocationDashboard)))
	mux.HandleFunc("POST /regions/create", app.auth.RequireAuthFunc(app.withAccessToken(app.handleCreateRegion)))
	mux.HandleFunc("POST /regions/{region_id}/rename", app.auth.RequireAuthFunc(app.withAccessToken(app.handleRenameRegion)))
	mux.HandleFunc("POST /regions/{region_id}/reparent", app.auth.RequireAuthFunc(app.withAccessToken(app.handleReparentRegion)))
	mux.HandleFunc("GET /dashboards/types", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSensorTypePicker)))
	mux.HandleFunc("GET /dashboards/types/{sensor_type}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSensorTypeDashboard)))
	// Browser flash page (handlers_browser_flash.go): the page and its own
	// assets, plus the JSON/bytes endpoints that proxy the browser flash RPCs.
	mux.HandleFunc("GET /flash", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashPage)))
	mux.HandleFunc("GET /flash/assets/{name}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashAsset)))
	mux.HandleFunc("GET /flash/release", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashRelease)))
	mux.HandleFunc("GET /flash/part", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashPart)))
	mux.HandleFunc("GET /flash/board", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashBoard)))
	mux.HandleFunc("GET /flash/checkin", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashCheckIn)))
	mux.HandleFunc("POST /flash/enrolment-code", app.auth.RequireAuthFunc(app.withAccessToken(app.handleBrowserFlashEnrolmentCode)))
	// Models page assets (handlers_model_assets.go): versioned, self-hosted
	// files; no RPC is called, so no access token is attached.
	mux.HandleFunc("GET /models/assets/{version}/{name}", app.auth.RequireAuthFunc(app.handleModelAsset))
	// Model pages (handlers_models.go): the list and one model's page. The
	// access token is only for the shared layout's support notice.
	mux.HandleFunc("GET /models", app.auth.RequireAuthFunc(app.withAccessToken(app.handleModels)))
	mux.HandleFunc("GET /models/{id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleModelDetail)))
	mux.HandleFunc("GET /models/licences", app.auth.RequireAuthFunc(app.withAccessToken(app.handleModelLicences)))
	// Setup help page (handlers_setup_help.go).
	mux.HandleFunc("GET /help/setup", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetupHelpPage)))
	mux.HandleFunc("POST /help/setup/messages", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetupHelpSend)))
	mux.HandleFunc("GET /help/setup/turn", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetupHelpTurn)))
	// Setup change proposal approval page (handlers_setup_proposals.go).
	mux.HandleFunc("GET /help/setup/changes/{id}", app.auth.RequireAuthFunc(app.withAccessToken(app.handleSetupProposalPage)))
	mux.HandleFunc("POST /help/setup/changes/{id}/approve", app.auth.RequireAuthFunc(app.withAccessToken(app.handleApproveSetupProposal)))
	mux.HandleFunc("POST /help/setup/changes/{id}/decline", app.auth.RequireAuthFunc(app.withAccessToken(app.handleDeclineSetupProposal)))
}

func handleAgentAccessUnavailable(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, apitoken.AgentAccessUnavailableMsg, http.StatusServiceUnavailable)
}

func (app *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `{"status":"ok"}`)
}

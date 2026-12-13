package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"

	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxbase"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
	"github.com/whale-net/everything/manmanv2/events"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

//go:embed favicon.ico
var faviconIco []byte

// Config holds the application configuration
type Config struct {
	Host     string
	Port     string
	AuthMode string

	// OIDC Configuration (optional, only for oidc mode)
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string

	// Session
	SessionSecret string

	// MCP OAuth authorization server (optional): the UI's public URL and the
	// MCP's, so /register, /authorize and /token are served here.
	UIPublicURL  string
	MCPPublicURL string

	// whagent-net identity linking (optional, needs the MCP OAuth settings):
	// whagent-net's JWKS URL and public URL (the link assertion issuer).
	WhagentUIJWKSURL string
	WhagentUIIssuer  string

	// Control API (gRPC)
	ControlAPIURL string

	// Log Processor (gRPC)
	LogProcessorURL string

	// gRPC auth mode for forwarding user tokens
	GRPCAuthMode string

	// Database (optional; enables DB-backed sessions with automatic token refresh)
	DatabaseURL string

	// RabbitMQURL backs the SSE hub's live-status consumer (manmanv2.htmxsse
	// exchange, see initializeSSEHub). Unset or unreachable degrades to
	// sseHub == nil rather than failing boot (NFR3/NFR8) -- see
	// initializeSSEHub's doc comment.
	RabbitMQURL string

	// SSE hub tuning, named with the MANMANV2_SSE_ prefix mirroring
	// app-registry's APP_REGISTRY_SSE_* (tools/app_registry/ui/main.go).
	// SSEHeartbeatInterval must stay > SSEAdvertisedRetryInterval/2, or
	// initializeSSEHub falls back to htmxsse.DefaultConfig() -- see its doc
	// comment and ENV.md.
	SSEHeartbeatInterval       time.Duration
	SSEMaxStreamLifetime       time.Duration
	SSESubscriberBufferDepth   int
	SSEAdvertisedRetryInterval time.Duration
}

// LoadConfig loads configuration from environment variables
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
		UIPublicURL:      getEnv("UI_PUBLIC_URL", ""),
		MCPPublicURL:     getEnv("MCP_PUBLIC_URL", ""),

		WhagentUIJWKSURL: getEnv("WHAGENT_UI_JWKS_URL", ""),
		WhagentUIIssuer:  strings.TrimRight(getEnv("WHAGENT_UI_ISSUER", ""), "/"),
		ControlAPIURL:    getEnv("CONTROL_API_URL", "control-api-dev-service:50051"),
		LogProcessorURL:  getEnv("LOG_PROCESSOR_URL", "log-processor:50053"),
		GRPCAuthMode:     strings.ToLower(getEnv("GRPC_AUTH_MODE", "none")),
		DatabaseURL:      getEnv("PG_DATABASE_URL", ""),
		RabbitMQURL:      getEnv("RABBITMQ_URL", ""),

		SSEHeartbeatInterval:       getEnvDuration("MANMANV2_SSE_HEARTBEAT_INTERVAL", 5*time.Second),
		SSEMaxStreamLifetime:       getEnvDuration("MANMANV2_SSE_MAX_STREAM_LIFETIME", 1*time.Hour),
		SSESubscriberBufferDepth:   getEnvInt("MANMANV2_SSE_SUBSCRIBER_BUFFER_DEPTH", 100),
		SSEAdvertisedRetryInterval: getEnvDuration("MANMANV2_SSE_ADVERTISED_RETRY_INTERVAL", 2*time.Second),
	}
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvDuration parses key via time.ParseDuration (e.g. "5s", "1m"). An
// unset or unparseable value falls back to defaultValue rather than failing
// boot -- mirrors tools/app_registry/ui/main.go's own getEnvDuration.
func getEnvDuration(key string, defaultValue time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		log.Printf("invalid %s=%q (expected a duration like \"5s\"); using default %v", key, value, defaultValue)
		return defaultValue
	}
	return parsed
}

// getEnvInt parses key via strconv.Atoi. An unset or unparseable value falls
// back to defaultValue rather than failing boot.
func getEnvInt(key string, defaultValue int) int {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		log.Printf("invalid %s=%q (expected an integer); using default %d", key, value, defaultValue)
		return defaultValue
	}
	return parsed
}

// App holds the application state
type App struct {
	config       *Config
	auth         *htmxauth.Authenticator
	pool         *pgxpool.Pool // nil without PG_DATABASE_URL
	grpc         *ControlClient
	logProcessor manmanpb.LogProcessorClient
	userAuthOpt  grpc.DialOption
	// sseHub backs /api/live/deployments (handlers_sessions_live.go). nil
	// when RABBITMQ_URL is unset or the broker was unreachable at startup
	// (initializeSSEHub) -- the route handler must degrade to 503 rather
	// than dereference a nil hub (NFR3/NFR8).
	sseHub *htmxsse.Hub

	// deploymentActionTimeout overrides boundDeploymentRPC's bound around
	// Stop/Restart/Start's own outbound StopSession/StartSession RPC call
	// (#1664 defense-in-depth, hardened and extended to Start by #1668,
	// well under main.go's 15s WriteTimeout). Zero value means "use the
	// production default" -- see handlers_deployment_actions.go's
	// deploymentActionBound -- so only tests that need a fast timeout set
	// this.
	deploymentActionTimeout time.Duration
}

// NewApp creates a new application instance
func NewApp(ctx context.Context, config *Config) (*App, error) {
	// Determine auth mode
	var authMode htmxauth.AuthMode
	switch config.AuthMode {
	case "none", "":
		authMode = htmxauth.AuthModeNone
		log.Println("⚠️  Running in NO-AUTH mode (development only)")
	case "oidc":
		authMode = htmxauth.AuthModeOIDC
		log.Println("Running in OIDC mode")
	default:
		return nil, fmt.Errorf("invalid AUTH_MODE: %s (must be 'none' or 'oidc')", config.AuthMode)
	}

	// Configure authenticator
	authConfig := htmxauth.Config{
		Mode:             authMode,
		SessionSecret:    config.SessionSecret,
		SessionName:      "manmanv2_ui_session",
		OIDCIssuer:       config.OIDCIssuer,
		OIDCClientID:     config.OIDCClientID,
		OIDCClientSecret: config.OIDCClientSecret,
		OIDCRedirectURL:  config.OIDCRedirectURL,
	}

	var auth *htmxauth.Authenticator
	var pool *pgxpool.Pool
	if config.DatabaseURL != "" {
		log.Println("Using DB-backed sessions (token refresh enabled)")
		var err error
		pool, err = db.NewPool(ctx, config.DatabaseURL)
		if err != nil {
			return nil, fmt.Errorf("failed to connect to session DB: %w", err)
		}
		store, err := htmxauth.NewDBSessionManager(ctx, pool, config.SessionSecret, "manmanv2_ui_session")
		if err != nil {
			return nil, fmt.Errorf("failed to initialize session store: %w", err)
		}
		auth, err = htmxauth.NewAuthenticatorWithDB(ctx, authConfig, store)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize authenticator: %w", err)
		}
	} else {
		log.Println("Using cookie-backed sessions (no DATABASE_URL set; access tokens will not refresh)")
		var err error
		auth, err = htmxauth.NewAuthenticator(ctx, authConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize authenticator: %w", err)
		}
	}

	// Create user token dial option for forwarding per-request tokens
	userAuthOpt := grpcauth.NewUserTokenDialOption(grpcauth.AuthMode(config.GRPCAuthMode))

	// Initialize gRPC client
	grpcClient, err := NewControlClient(ctx, config.ControlAPIURL, userAuthOpt)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize gRPC client: %w", err)
	}

	// Initialize log-processor gRPC client
	logProcessorConn, err := grpcclient.NewClient(ctx, config.LogProcessorURL, userAuthOpt)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to log-processor: %w", err)
	}
	logProcessorClient := manmanpb.NewLogProcessorClient(logProcessorConn.GetConnection())

	sseHub := initializeSSEHub(ctx, config)

	return &App{
		config:       config,
		auth:         auth,
		pool:         pool,
		grpc:         grpcClient,
		logProcessor: logProcessorClient,
		userAuthOpt:  userAuthOpt,
		sseHub:       sseHub,
	}, nil
}

// initializeSSEHub dials RabbitMQ and builds the Hub backing
// /api/live/deployments (FR6-FR8). Mirrors
// tools/app_registry/ui/main.go's initializeSSEHub.
//
// RABBITMQ_URL unset or the broker unreachable must not prevent the UI from
// starting or serving /sessions (NFR3/NFR8 degradation): this returns nil
// in that case, logged as a WARNING, and handleDeploymentsLiveSSE responds
// 503 so the client's reconnect loop retries. Attach is lazy in htmxsse
// (Hub.Subscribe triggers it), so an unreachable-but-configured broker
// already degrades correctly on its own once a connection is returned here.
func initializeSSEHub(ctx context.Context, config *Config) *htmxsse.Hub {
	if config.RabbitMQURL == "" {
		log.Printf("WARNING: RABBITMQ_URL not set; live deployment updates (/api/live/deployments) disabled")
		return nil
	}

	conn, err := rmq.NewConnectionFromURL(config.RabbitMQURL)
	if err != nil {
		log.Printf("WARNING: failed to connect to RabbitMQ at %s; live deployment updates (/api/live/deployments) disabled: %v", config.RabbitMQURL, err)
		return nil
	}

	// events.DeclareArgs() matches htmxsse.DefaultAttachFunc's own hardcoded
	// declare call byte-for-byte (topic/durable=true/autoDelete=false/
	// internal=false/noWait=false/args=nil) -- see events.go's doc comment --
	// so the library's default attach func is used directly rather than a
	// local copy that could drift.
	attachFunc := htmxsse.DefaultAttachFunc(events.ExchangeName, conn)

	hubConfig := htmxsse.DefaultConfig()
	hubConfig.ExchangeName = events.ExchangeName
	hubConfig.HeartbeatInterval = config.SSEHeartbeatInterval
	hubConfig.MaxStreamLifetime = config.SSEMaxStreamLifetime
	hubConfig.SubscriberBufferDepth = config.SSESubscriberBufferDepth
	hubConfig.AdvertisedRetryInterval = config.SSEAdvertisedRetryInterval

	if hubConfig.HeartbeatInterval <= 0 {
		// time.NewTicker (htmxsse.Handler's heartbeat ticker) panics for
		// d<=0 -- see tools/app_registry/ui/main.go's identical guard.
		log.Printf("invalid MANMANV2_SSE_HEARTBEAT_INTERVAL=%q (must be positive); using default %v", os.Getenv("MANMANV2_SSE_HEARTBEAT_INTERVAL"), htmxsse.DefaultConfig().HeartbeatInterval)
		hubConfig.HeartbeatInterval = htmxsse.DefaultConfig().HeartbeatInterval
	}
	if err := hubConfig.Validate(); err != nil {
		log.Printf("invalid SSE hub config (%v); falling back to library defaults", err)
		hubConfig = htmxsse.DefaultConfig()
		hubConfig.ExchangeName = events.ExchangeName
	}

	return htmxsse.NewHub(attachFunc, hubConfig)
}

// Close cleans up application resources
func (app *App) Close() error {
	if app.sseHub != nil {
		if err := app.sseHub.Close(); err != nil {
			log.Printf("Error closing SSE hub: %v", err)
		}
	}
	if app.grpc != nil {
		return app.grpc.Close()
	}
	return nil
}

func main() {
	log.Println("Starting ManManV2 Management UI...")

	// Load configuration
	config := LoadConfig()

	ctx := context.Background()

	logging.Configure(logging.Config{
		ServiceName:   "manmanv2-ui",
		Domain:        "manmanv2",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	defer logging.Shutdown(ctx) //nolint:errcheck

	// Create application
	app, err := NewApp(ctx, config)
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	defer app.Close()

	// Setup HTTP server
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	root, err := app.mountMCPAuth(ctx, mux)
	if err != nil {
		log.Fatalf("Failed to set up MCP authorization server: %v", err)
	}

	// Create server — wrap mux with otelhttp so every HTTP request gets a span.
	addr := fmt.Sprintf("%s:%s", config.Host, config.Port)
	server := &http.Server{
		Addr:         addr,
		Handler:      otelhttp.NewHandler(root, "manmanv2-ui"),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	log.Printf("Server listening on %s", addr)
	log.Printf("Control API: %s", config.ControlAPIURL)
	if err := server.ListenAndServe(); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}

// Note: withAccessToken was hoisted to htmxauth.Authenticator.WithAccessToken
// (convergence spike, #998 FR9 point 1) — it was byte-for-byte identical to
// tools/app_registry/ui's copy. Call sites use app.auth.WithAccessToken.

func (app *App) setupRoutes(mux *http.ServeMux) {
	// Public routes
	mux.HandleFunc("/favicon.ico", htmxbase.FaviconHandler(faviconIco))
	mux.HandleFunc("/health", app.handleHealth)
	mux.HandleFunc("/auth/login", app.auth.HandleLogin)
	mux.HandleFunc("/auth/callback", app.auth.HandleCallback)
	mux.HandleFunc("/auth/logout", app.auth.HandleLogout)

	// Server selection endpoint
	mux.HandleFunc("/select-server", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSelectServer)))

	// "/" redirects to the Games tree, which replaces the Dashboard.
	mux.HandleFunc("/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleRootRedirect)))
	// "/sessions" retired to a redirect onto "/activity" (task #2372, FR17)
	// -- "/sessions/" (the detail page and its sub-routes) is untouched;
	// see handlers_navigation_redirects.go's doc comment for why.
	mux.HandleFunc("/sessions", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionsRedirect)))
	mux.HandleFunc("/sessions/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionDetail)))
	// Registered ahead of (and more specific than) the "/sessions/" catch-all
	// above: Go's ServeMux dispatches on longest-matching-pattern, so
	// "/sessions/deployments/" wins over "/sessions/" for these paths and
	// never reaches handleSessionDetail, which parses path segments
	// positionally and would otherwise try (and fail) to parse
	// "deployments" as a session id (#1627).
	mux.HandleFunc("/sessions/deployments/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeploymentAction)))
	mux.HandleFunc("/sessions/start", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionStart)))
	mux.HandleFunc("/api/sessions/check-active", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleCheckActiveSession)))
	mux.HandleFunc("/api/sessions/historical-logs", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleHistoricalLogs)))
	mux.HandleFunc("/api/sessions/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSessionStdin)))
	// "/api/deployments/" is a distinct prefix from "/api/sessions/" above
	// (handleSessionStdin's catch-all), so the row's self-polling GET
	// (#1628) never collides with it under Go's ServeMux
	// longest-pattern-wins dispatch.
	mux.HandleFunc("/api/deployments/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeploymentRowFragment)))
	// SSE route for live per-deployment row updates (FR6, FR7, FR8,
	// handlers_sessions_live.go). Deliberately a fresh "/api/live/" prefix,
	// distinct from "/api/sessions/" and "/api/deployments/" above, so it
	// never depends on ServeMux precedence against either catch-all.
	// Wrapped with RequireAuthFunc only, never WithAccessToken -- the latter
	// redirects (or sends HX-Redirect + 401) on a stale token, which would
	// corrupt an established SSE stream; the token is re-acquired per
	// delivery inside the fragment instead.
	mux.HandleFunc("/api/live/deployments", app.auth.RequireAuthFunc(app.handleDeploymentsLiveSSE))

	// Note: Log streaming endpoint is handled by handleSessionDetail which routes to handleSessionLogsStream

	// Activity: fleet-wide Live now/History view (FR14, task #2271). A
	// fresh top-level path -- no collision with "/sessions/", "/sgc/" or
	// "/games/"'s catch-alls, so it carries none of those routes'
	// longest-pattern-wins precedence concerns (see the "/sessions/
	// deployments/" comment above for the shape of that bite).
	mux.HandleFunc("/activity", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleActivity)))
	// SSE route for Activity's fleet-wide live status (FR15, NFR10;
	// handlers_activity_live.go, #2277). Option (b) of the issue's two
	// choices: a sibling "/api/live/" route reusing app.sseHub and
	// htmxsse.Handler with a fleet-wide topic derivation, rather than
	// overloading "/api/live/deployments"'s server-scoped one. Wrapped with
	// RequireAuthFunc only, never WithAccessToken -- same reason as
	// "/api/live/deployments" above.
	mux.HandleFunc("/api/live/activity", app.auth.RequireAuthFunc(app.handleActivityLiveSSE))

	// Protected routes - Games
	mux.HandleFunc("/games", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleGamesTree)))
	mux.HandleFunc("/games/new", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleGameNew)))
	mux.HandleFunc("/games/create", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleGameCreate)))
	mux.HandleFunc("/games/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleGameDetail)))

	// Note: Config routes are handled within handleGameDetail based on URL parsing
	// Note: Action management routes are also handled within handleGameDetail and handleGameConfigDetail

	// Documentation routes
	mux.HandleFunc("/docs/config-strategies", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleConfigStrategiesDocs)))

	// Protected routes - Servers: retired to redirects onto Infrastructure
	// (task #2372, FR16) -- "/servers/<id>" preserves the host id as
	// "?manage=<id>" (Infrastructure has no per-host route of its own); see
	// handlers_navigation_redirects.go's doc comment.
	mux.HandleFunc("/servers", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleServersRedirect)))
	mux.HandleFunc("/servers/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleServerDetailRedirect)))

	// Protected routes - Infrastructure (#2369, M6 FR1/FR2/FR3/FR4, C29):
	// now the nav-facing surface "/servers" redirects onto (task #2372,
	// FR16). "/infrastructure/{id}/update-address" and
	// "/infrastructure/{id}/ports/*" (task #2372) fold in the host
	// public-address and allowed-port-ranges management that
	// pages/server_detail.templ used to own, before that page retired --
	// see pages.InfrastructureHost's doc comment.
	mux.HandleFunc("/infrastructure", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleInfrastructure)))
	mux.HandleFunc("/infrastructure/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleInfrastructureAction)))

	// Protected routes - Workshop
	// "/workshop" (task #2362, FR6/FR7): the redesigned top-level page.
	// "/workshop/library" retired to a redirect onto it (task #2372, FR16)
	// -- every other "/workshop/*" sub-route below stays exactly as
	// registered (NFR6); see handlers_navigation_redirects.go's doc
	// comment for why "/workshop/library" is the one Workshop entry point
	// that redirects.
	mux.HandleFunc("/workshop", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopPage)))
	mux.HandleFunc("/workshop/library", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopLibraryRedirect)))
	mux.HandleFunc("/workshop/search", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopSearch)))
	mux.HandleFunc("/workshop/addon", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopAddonDetail)))
	mux.HandleFunc("/workshop/library-detail", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleLibraryDetail)))
	mux.HandleFunc("/workshop/create-library", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleCreateLibrary)))
	mux.HandleFunc("/workshop/delete-library", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeleteLibrary)))
	mux.HandleFunc("/workshop/add-addon-to-library", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAddAddonToLibrary)))
	mux.HandleFunc("/workshop/remove-addon-from-library", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleRemoveAddonFromLibrary)))
	mux.HandleFunc("/workshop/add-library-reference", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAddLibraryReference)))
	mux.HandleFunc("/workshop/remove-library-reference", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleRemoveLibraryReference)))
	mux.HandleFunc("/workshop/installations", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopInstallations)))
	mux.HandleFunc("/workshop/install", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleInstallAddon)))
	mux.HandleFunc("/workshop/remove", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleRemoveInstallation)))
	mux.HandleFunc("/workshop/reset", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleResetInstallation)))
	mux.HandleFunc("/workshop/fetch-metadata", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleFetchAddonMetadata)))
	mux.HandleFunc("/workshop/create-addon", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleCreateAddon)))
	mux.HandleFunc("/workshop/update-addon-details", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleUpdateAddonDetails)))
	mux.HandleFunc("/workshop/update-library", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleUpdateLibrary)))
	mux.HandleFunc("/workshop/delete-addon", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeleteAddon)))
	mux.HandleFunc("/workshop/api/available-addons", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAvailableAddons)))
	mux.HandleFunc("/workshop/api/available-libraries", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleAvailableLibraries)))
	mux.HandleFunc("/workshop/api/presets-for-game", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handlePresetsForGame)))
	mux.HandleFunc("/workshop/batch-status", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopBatchStatus)))
	mux.HandleFunc("/workshop/cache", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopCache)))
	// Cache Blade fragment (task #2362, FR7 C35): opened via hx-get from
	// "/workshop" so cache-backed install is executable without navigating
	// to "/workshop/cache" (see handleWorkshopCacheBlade's doc comment).
	mux.HandleFunc("/workshop/cache-blade", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopCacheBlade)))
	mux.HandleFunc("/workshop/cache/verify", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopCacheVerify)))
	mux.HandleFunc("/workshop/cache/evict", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopCacheEvict)))
	mux.HandleFunc("/workshop/bulk-add-collection", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBulkAddCollection)))
	mux.HandleFunc("/workshop/batch-create-addons", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBatchCreateAddons)))
	// FR12/US6 conflict resolution (task #2368): the Server-Manager-facing
	// half of the SGC->GameConfig library migration (#2365 shipped
	// detection). See handlers_workshop_conflicts.go's doc comments for
	// the union/override resolution shape.
	mux.HandleFunc("/workshop/conflicts", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleWorkshopLibraryConflicts)))
	mux.HandleFunc("/workshop/conflicts/resolve", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleResolveLibraryMigrationConflict)))

	// "/backups" (root plan #2777, task #2812 -- FR1, FR3, FR4): the
	// fleet-wide backup management surface, following "/workshop"'s shape
	// above -- one top-level page, no new authorization axis (NFR3, same
	// RequireAuthFunc/WithAccessToken wrapper as every other route here).
	// "/backups/runs" is the "Backup runs" tab's htmx fragment (filter
	// submit and "Load more" pagination, NFR4) -- see
	// handlers_backups_fleet.go and pages/backups.templ. "/backups/configs"
	// is the "Backup configs" tab's own htmx fragment (task #2816 --
	// FR9-FR11).
	mux.HandleFunc("/backups", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupsPage)))
	mux.HandleFunc("/backups/runs", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupRunsFragment)))
	mux.HandleFunc("/backups/configs", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupConfigsFragment)))
	// "/backups/trigger-form" and "/backups/trigger" (task #2813, FR5): the
	// fleet-wide "trigger a backup run" entry point -- a picker (GET, listing
	// every BackupConfig plus, once one is chosen, its eligible deployments)
	// and the submit target (POST, calling the existing TriggerBackup RPC).
	// Same auth wrapper as every other "/backups" route (NFR3).
	mux.HandleFunc("/backups/trigger-form", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupTriggerForm)))
	mux.HandleFunc("/backups/trigger", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupTrigger)))
	// "/backups/runs/{backup_id}" (task #2814, FR6) is a single run's detail
	// view; "/backups/runs/{backup_id}/delete" (task #2815, FR7/FR8) deletes
	// it. Both are trailing-slash subtree matches under the same
	// "/backups/runs/" pattern -- net/http.ServeMux forbids registering the
	// same pattern twice, so both live behind one registration here and
	// handleBackupRunRoute (handlers_backups_fleet.go) fans out to whichever
	// of handleBackupRunDetail / handleBackupRunDelete actually owns the
	// request, distinct from the exact-match "/backups/runs" fragment route.
	mux.HandleFunc("/backups/runs/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupRunRoute)))
	// "/backups/configs/{backup_config_id}/actions[/add|remove|reorder]"
	// (task #2817, FR12-FR15): the pre-backup Action ordering panel opened
	// from a BackupConfig row on the "Backup configs" tab -- attachments and
	// ordering only, never a BackupConfig or Action-definition create/edit/
	// delete control (FR11, C30). A trailing-slash subtree match, distinct
	// from the exact-match "/backups/configs" fragment route above, mirroring
	// "/backups/runs/"'s own exact-vs-subtree split; same auth wrapper as
	// every other "/backups" route (NFR3).
	mux.HandleFunc("/backups/configs/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupConfigActionsRoute)))

	// Protected routes - SGC detail. The "/sgc/" and "/sgc/<id>" pages
	// themselves retired (task #2279, FR16): handleSGCRoutes' fallback now
	// redirects rather than rendering a page (see its doc comment below).
	// The three SGC-scoped library routes that used to be registered here
	// (/sgc/add-library, /sgc/remove-library, /sgc/api/available-libraries)
	// retired with sgc_workshop_libraries (M6 #2370, NFR1): library
	// attachment is now managed from the Games page panel (#2367). Any
	// stale request to those paths now falls through to the "/sgc/"
	// catch-all below and redirects there via handleSGCRoutes' fallback
	// rather than 404ing.
	mux.HandleFunc("/sgc/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleSGCRoutes)))

	// Deployment-first redirect routes (task #2279, amendment A3): the new
	// deployment-first names for the two retired SGC pages above. Both
	// carry the identical redirect behaviour as their "/sgc/..." equivalent
	// (handlers_deployment_redirects.go) -- registered under their own
	// prefix, distinct from "/api/deployments/" (handleDeploymentRowFragment)
	// and from the existing "/sgc/" and "/games/" catch-alls, per
	// main.go:384-392's precedence note above.
	mux.HandleFunc("/deployments", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeploymentsListRedirect)))
	mux.HandleFunc("/deployments/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeploymentDetailRedirectRoute)))

	// Protected routes - Deployment Settings blade lazy fetch (task
	// #2274, FR11/FR2). Deliberately a separate top-level prefix, not
	// nested under /sgc/: this URL is embedded directly in the Games
	// page's initial render (the blade's placeholder,
	// pages.DeploymentSettingsEnvPlaceholder's hx-get), and FR2 forbids
	// "SGC" appearing in any display text that page renders -- including
	// a URL a user could read in devtools.
	mux.HandleFunc("/deployment-settings/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDeploymentSettingsRoutes)))

	// Backup config management
	mux.HandleFunc("/backup-configs/create", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupConfigCreate)))
	mux.HandleFunc("/backup-configs/", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleBackupConfigDelete)))

	// API endpoints for HTMX partial updates
	mux.HandleFunc("/api/dashboard-summary", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDashboardSummary)))
	mux.HandleFunc("/api/dashboard-sessions", app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleDashboardSessions)))
}

// handleSGCRoutes dispatches /sgc/* routes. The write endpoints nested
// under /sgc/{id}/... below are untouched by #2279's page retirement -- the
// Deployment Settings blade's env writes
// (pages/deployment_settings.templ) still post to /sgc/{id}/env/set and
// /sgc/{id}/env/remove, so this dispatch table must keep working exactly as
// it did before. Only the fallback case -- no recognized sub-path, i.e. the
// bare "/sgc/" list or a bare "/sgc/{id}" detail request -- changed: it used
// to render a page (handleSGCDetail) and now redirects
// (handlers_deployment_redirects.go), per FR16 and amendment A1.
func (app *App) handleSGCRoutes(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	// /sgc/{id}/backup/trigger
	if len(pathParts) >= 4 && pathParts[2] == "backup" && pathParts[3] == "trigger" {
		app.handleTriggerBackup(w, r)
		return
	}
	// /sgc/{id}/update-ports
	if len(pathParts) >= 3 && pathParts[2] == "update-ports" {
		app.handleSGCUpdatePorts(w, r, pathParts[1])
		return
	}
	// /sgc/{id}/random-port (task #2098, FR13): one random in-range,
	// not-in-use host port for the ports editor's random affordance.
	if len(pathParts) >= 3 && pathParts[2] == "random-port" {
		app.handleSGCRandomPort(w, r, pathParts[1])
		return
	}
	// /sgc/{id}/env/set, /sgc/{id}/env/remove, /sgc/{id}/env/edit
	// (task #2090: deployment-level environment overrides, FR2/FR4).
	if len(pathParts) >= 4 && pathParts[2] == "env" {
		switch pathParts[3] {
		case "set":
			app.handleSGCEnvSet(w, r, pathParts[1])
			return
		case "remove":
			app.handleSGCEnvRemove(w, r, pathParts[1])
			return
		case "edit":
			app.handleSGCEnvEdit(w, r, pathParts[1])
			return
		}
	}
	// Fallback: no recognized action sub-path. A bare "/sgc/" (no id
	// segment) is the retired deployment-list page; "/sgc/{id}" with
	// nothing else after it is the retired SGC detail page. Both redirect
	// now (FR16, A1) instead of rendering.
	if len(pathParts) < 2 || pathParts[1] == "" {
		app.handleDeploymentsListRedirect(w, r)
		return
	}
	app.handleSGCDetailRedirect(w, r, pathParts[1])
}

func (app *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `{"status":"ok"}`)
}

func (app *App) handleSelectServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	serverIDStr := strings.TrimSpace(r.FormValue("server_id"))
	if serverIDStr == "" {
		http.Error(w, "Missing server_id", http.StatusBadRequest)
		return
	}

	_, err := strconv.ParseInt(serverIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid server_id", http.StatusBadRequest)
		return
	}

	// Set cookie for selected server (expires in 30 days)
	http.SetCookie(w, &http.Cookie{
		Name:     "selected_server_id",
		Value:    serverIDStr,
		Path:     "/",
		MaxAge:   30 * 24 * 60 * 60,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	// Redirect back to referer or home
	referer := r.Header.Get("Referer")
	if referer == "" {
		referer = "/"
	}

	// Handle HTMX redirect
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", referer)
		w.WriteHeader(http.StatusOK)
	} else {
		http.Redirect(w, r, referer, http.StatusSeeOther)
	}
}

// getSelectedServerID retrieves the selected server ID from cookie, falling back to default
func (app *App) getSelectedServerID(r *http.Request, servers []*manmanpb.Server) int64 {
	// Try cookie first
	if cookie, err := r.Cookie("selected_server_id"); err == nil {
		if serverID, err := strconv.ParseInt(cookie.Value, 10, 64); err == nil {
			// Verify server exists
			for _, s := range servers {
				if s.ServerId == serverID {
					return serverID
				}
			}
		}
	}

	// Fall back to default server
	for _, s := range servers {
		if s.IsDefault {
			return s.ServerId
		}
	}

	// Last resort: first server
	if len(servers) > 0 {
		return servers[0].ServerId
	}

	return 0
}

// getSelectedServer returns the selected server object
func (app *App) getSelectedServer(r *http.Request, servers []*manmanpb.Server) *manmanpb.Server {
	selectedID := app.getSelectedServerID(r, servers)
	for _, s := range servers {
		if s.ServerId == selectedID {
			return s
		}
	}
	return nil
}

// buildTemplLayoutData builds components.LayoutData for templ pages
func (app *App) buildTemplLayoutData(r *http.Request, title, active string, user *htmxauth.UserInfo, breadcrumbs []components.Breadcrumb) (components.LayoutData, error) {
	servers, err := app.grpc.ListServers(r.Context())
	if err != nil {
		log.Printf("Error fetching servers for layout: %v", err)
		servers = []*manmanpb.Server{}
	}

	selectedServer := app.getSelectedServer(r, servers)

	return components.LayoutData{
		Title:          title,
		Active:         active,
		User:           user,
		Servers:        servers,
		SelectedServer: selectedServer,
		Breadcrumbs:    breadcrumbs,
	}, nil
}

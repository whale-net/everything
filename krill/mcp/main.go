// Command mcp is krill's MCP surface: the only MCP-capable way any harness
// (Claude Code today) reaches the FR5-FR9 scoped-slice query
// (//krill/slice) and, as of issue #2547, the FR1-FR10 design-session
// surface (//krill/mcp/tools' design.go), with no krill-specific harness
// code. See ../ARCHITECTURE.md "The MCP spec surface" and "The
// design-session MCP surface" for the two-front-door design this mirrors
// from audience_score_system/mcp and whagent_net/mcp.
//
// `mcp` mounts four pre-filtered tool surfaces, each on its own
// *mcp.Server and its own mount point (server/transport.go's
// specMountPath, designMountPath, workMountPath, and opsMountPath): the
// FR5-FR8 read-only spec surface at /mcp/spec (unchanged since M1), the
// design-scoped write/read surface at /mcp/design -- design-session
// authoring, milestone status, and delivery -- the work-axis task-
// lifecycle surface at /mcp/work (create_task, declare_task_dependencies,
// claim_task, heartbeat_task, complete_task, record_note,
// transition_note_lifecycle; init_session, get_task, list_tasks, and
// abandon_task also mount here, see below), and the Swarm Operator-only
// surface at /mcp/ops: the console queries and the operator task actions.
// Both front doors (auth/human, whagent-net/agent) apply to all four mounts
// identically. Each mount's tool set is declared by one bundle in ./tools:
// RegisterAll, RegisterDesignSurface, RegisterWorkAll, RegisterOpsSurface.
//
// server.WithEndpoint adds /mcp in front of them: one endpoint offering every
// tool, narrowed by ?personas= and ?mode=readonly, that accepts only a token
// bound to the exact URL requested. See ../ARCHITECTURE/38-filtered-mcp-endpoint.md.
//
// workMountPath is a deliberate split from designMountPath (originally
// the work axis rode on /mcp/design entirely): the krill-design and
// krill-work Claude Code plugins each need a distinct write surface --
// krill-design's producer/architect/reviewer/stakeholder personas never
// touch a task's lifecycle, and krill-work's planner/worker/validator
// personas have no business authoring design sessions or milestones --
// so each plugin's own .mcp.json now points at spec+design or spec+work
// respectively, instead of both plugins pointing at both. init_session
// (every work-axis write tool needs a krill_session_id, and a
// krill-work-only caller has no other MCP-reachable way to mint one),
// get_task (ungated read, NFR6), list_tasks (ungated discovery), and
// abandon_task (PersonaAgent-gated cleanup) are registered on BOTH
// designMountPath and workMountPath: krill-design keeps ad hoc task
// discovery/inspection/unwinding even though no design persona's
// instructions call any of them today.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcp/tools"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/libs/go/whagent"
)

// config holds `mcp`'s configuration, loaded entirely from environment
// variables -- no config files (see ../ENV.md).
type config struct {
	// MCPAddr is the address this binary's streamable-HTTP MCP surface
	// listens on.
	MCPAddr string

	// DatabaseURL is PG_DATABASE_URL -- the same pool //krill/slice's
	// Querier reads from (empty defers to libs/go/db.NewPool's own
	// PG_DATABASE_URL fallback).
	DatabaseURL string

	// MCPPublicURL is this instance's own externally reachable URL
	// (KRILL_MCP_PUBLIC_URL) -- passed as
	// server.ResourceMetadataConfig.Resource, as the audience every
	// whagent Claim presented at the original mounts must carry, and as the
	// base of every URL a /mcp token is bound to.
	MCPPublicURL string

	// OAuthIssuer is the auth front door's OAuth2 authorization
	// server's issuer identifier (KRILL_MCP_OAUTH_ISSUER) -- the
	// authorization_servers entry this instance's protected-resource
	// metadata advertises. Left unset skips serving RFC 9728 metadata
	// entirely (server.ResourceMetadataConfig.enabled).
	OAuthIssuer string

	// WhagentJWKSURL and WhagentIssuer (KRILL_MCP_WHAGENT_JWKS_URL /
	// KRILL_MCP_WHAGENT_ISSUER) are whagent-net's own JWKS endpoint and
	// issuer identifier -- both required to enable the agent front door
	// (server.WhagentAuthConfig). Left unset, `mcp` mounts only the
	// auth door (server.NewHTTPHandler), same as
	// audience_score_system/mcp's own pre-FR12(a) fallback.
	WhagentJWKSURL string
	WhagentIssuer  string
	// RoleOperator and RoleReader (KRILL_ROLE_OPERATOR / KRILL_ROLE_READER)
	// are the realm roles that resolve to the operator and reader
	// personas. Unset means no identity holds that persona.
	RoleOperator string
	RoleReader   string
}

func loadConfig() config {
	return config{
		MCPAddr:        getEnv("KRILL_MCP_ADDR", ":8080"),
		DatabaseURL:    os.Getenv("PG_DATABASE_URL"),
		MCPPublicURL:   os.Getenv("KRILL_MCP_PUBLIC_URL"),
		OAuthIssuer:    os.Getenv("KRILL_MCP_OAUTH_ISSUER"),
		WhagentJWKSURL: os.Getenv("KRILL_MCP_WHAGENT_JWKS_URL"),
		WhagentIssuer:  os.Getenv("KRILL_MCP_WHAGENT_ISSUER"),
		RoleOperator:   os.Getenv("KRILL_ROLE_OPERATOR"),
		RoleReader:     os.Getenv("KRILL_ROLE_READER"),
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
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
		ServiceName:   "krill-mcp",
		Domain:        "krill",
		Level:         slog.LevelInfo,
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	ctx := context.Background()
	defer logging.Shutdown(ctx) //nolint:errcheck

	logger := logging.Get("main")

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()

	entities := store.New(pool)
	sessions := store.NewSessionStore(pool)
	querier := slice.NewQuerier(entities)
	assembler := work.NewAssembler(entities.Tasks(), querier)

	mounted := newMounts(entities, sessions, querier, assembler)
	specSrv, designSrv, workSrv, opsSrv := mounted.spec, mounted.design, mounted.work, mounted.ops

	// The auth (human) front door's CredentialStore preflights the
	// consuming domain's credential table at boot -- exactly like
	// audience_score_system/mcp/main.go's own NewCredentialStore call.
	// krill has not yet shipped that migration (no later M1 task numbers
	// one in ../ARCHITECTURE.md's migration table as of this task) --
	// until it does, this degrades to an always-reject store rather than
	// a fatal boot error, mirroring whagent_net/mcp/main.go's
	// initializeAuthDeps degrade-and-log convention for every other
	// optional dependency: the agent front door below never depends on
	// this succeeding.
	credentials, err := auth.NewCredentialStore(ctx, auth.StoreConfig{Pool: pool, PersonaColumn: "persona"})
	if err != nil {
		logger.Warn("auth credential store unavailable; the auth (human) front door will reject every call until its migration is applied", "error", err)
		credentials = rejectingCredentialStore{}
	}

	resourceMeta := server.ResourceMetadataConfig{
		Resource:            cfg.MCPPublicURL,
		AuthorizationServer: cfg.OAuthIssuer,
		ResourceName:        "krill MCP",
	}

	// Mount the agent (whagent-net) front door ALONGSIDE the auth one
	// -- never in place of it -- whenever it's configured (NFR1: "both
	// front doors at the same mount point, each env-gated"). Both
	// KRILL_MCP_WHAGENT_JWKS_URL and KRILL_MCP_WHAGENT_ISSUER unset falls
	// back to the auth-only handler, exactly mirroring
	// audience_score_system/mcp/main.go's own FR12(a) fallback.
	var handler http.Handler
	var whagentVerifier *whagent.Verifier // nil when not configured
	if cfg.WhagentJWKSURL != "" && cfg.WhagentIssuer != "" {
		whagentVerifier, err = whagent.NewVerifier(ctx, cfg.WhagentJWKSURL, cfg.WhagentIssuer)
		if err != nil {
			return fmt.Errorf("whagent verifier: %w", err)
		}
		specSrv.AddReceivingMiddleware(server.WhagentPersonaMiddleware())
		designSrv.AddReceivingMiddleware(server.WhagentPersonaMiddleware())
		workSrv.AddReceivingMiddleware(server.WhagentPersonaMiddleware())
		opsSrv.AddReceivingMiddleware(server.WhagentPersonaMiddleware())
		handler = server.NewDualAuthHTTPHandler(specSrv, designSrv, workSrv, opsSrv, credentials, server.WhagentAuthConfig{
			Verifier: whagentVerifier,
			Audience: cfg.MCPPublicURL,
			Issuer:   cfg.WhagentIssuer,
		}, resourceMeta)
	} else {
		handler = server.NewHTTPHandler(specSrv, designSrv, workSrv, opsSrv, credentials, resourceMeta)
	}

	catalog := tools.NewCatalog(entities, sessions, assembler, querier)
	endpoint := newEndpointConfig(ctx, cfg, pool, catalog, logger)
	endpoint.Whagent, endpoint.WhagentIssuer = whagentVerifier, cfg.WhagentIssuer
	handler = server.WithEndpoint(handler, endpoint)

	httpServer := newHTTPServer(cfg.MCPAddr, handler)

	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("listening", "addr", cfg.MCPAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed { //nolint:errorlint // net/http documents this exact sentinel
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

// newEndpointConfig wires the filtered /mcp endpoint, except for its whagent
// door. Without the bound-token table the endpoint refuses every sign-in
// token, and without a usable public URL it refuses every token.
func newEndpointConfig(ctx context.Context, cfg config, pool *pgxpool.Pool, catalog *tools.Catalog, logger *slog.Logger) server.EndpointConfig {
	credentials, err := auth.NewBoundCredentialStore(ctx, auth.BoundStoreConfig{Pool: pool, RequireExpiry: true})
	if err != nil {
		logger.Warn("bound credential store unavailable; /mcp will reject every sign-in token until its migration is applied", "error", err)
	}
	urls, err := mcpurl.New(cfg.MCPPublicURL)
	if err != nil {
		logger.Warn("KRILL_MCP_PUBLIC_URL is unusable; /mcp will reject every token", "error", err)
	}
	return server.EndpointConfig{
		Servers:             catalog.Server,
		Credentials:         credentials,
		URLs:                urls,
		AuthorizationServer: cfg.OAuthIssuer,
		ResourceName:        "krill MCP",
	}
}

// mounts holds the *mcp.Server behind each of the four original mount points.
type mounts struct {
	spec, design, work, ops *mcp.Server
}

// newMounts builds the four servers. Registration is per server, so a tool is
// reachable from a mount only if that mount's bundle in ./tools registers it.
func newMounts(entities *store.Store, sessions store.SessionStore, querier *slice.Querier, assembler *work.Assembler) mounts {
	m := mounts{spec: server.New(), design: server.New(), work: server.New(), ops: server.New()}
	tools.RegisterAll(server.NewRegistry(m.spec), querier)
	tools.RegisterDesignSurface(server.NewRegistry(m.design), entities, sessions, assembler, querier)
	tools.RegisterWorkAll(server.NewRegistry(m.work), entities, sessions, assembler, querier)
	tools.RegisterOpsSurface(server.NewRegistry(m.ops), entities, sessions, assembler)
	return m
}

// newHTTPServer builds the http.Server `mcp` listens on, wrapped in the
// mcpobs.NewHTTPHandler, which gives every streamable-HTTP request a server
// span that its tool calls nest under.
//
// WriteTimeout is deliberately left unset. net/http applies it as an
// absolute deadline measured from when the request header was read, not
// as a per-write budget, so any non-zero value silently breaks the
// transport's long-lived `GET <mount>` listening stream (MCP §2.1.3):
// every server->client notification written after that deadline fails
// with i/o timeout while the handler keeps hanging, so the client sees a
// stream that accepts connections and then goes deaf. Stream lifetime
// belongs to the transport, not to this server.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:        addr,
		Handler:     mcpobs.NewHTTPHandler(handler, "krill-mcp"),
		ReadTimeout: 15 * time.Second,
		IdleTimeout: 60 * time.Second,
	}
}

// rejectingCredentialStore is a auth.CredentialStore of last resort:
// every call fails with the same opaque "invalid or revoked credential"
// auth.TokenVerifier already produces for any other Verify failure, so
// a caller presenting an auth-shaped credential against a
// not-yet-migrated krill deployment gets a clean 401 instead of `mcp`
// panicking on a nil CredentialStore interface value.
type rejectingCredentialStore struct{}

func (rejectingCredentialStore) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, fmt.Errorf("auth: credential store not configured")
}

func (rejectingCredentialStore) Verify(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, fmt.Errorf("auth: credential store not configured")
}

func (rejectingCredentialStore) Revoke(context.Context, uuid.UUID, string) error {
	return fmt.Errorf("auth: credential store not configured")
}

func (rejectingCredentialStore) List(context.Context, string) ([]auth.Credential, error) {
	return nil, fmt.Errorf("auth: credential store not configured")
}

var _ auth.CredentialStore = rejectingCredentialStore{}

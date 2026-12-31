// Command mcp is krill's MCP server. It serves one endpoint, /mcp, which
// offers every krill tool, narrowed by ?personas= and ?mode=readonly, and
// accepts only a token for the exact URL requested. The tool sets behind
// the filters are declared in ./tools; the endpoint itself is in ./server. See
// ../ARCHITECTURE/38-filtered-mcp-endpoint.md.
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

	"github.com/jackc/pgx/v5/pgxpool"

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
	// (KRILL_MCP_PUBLIC_URL), the base of every URL a token is bound to.
	MCPPublicURL string

	// OAuthIssuer is the OAuth2 authorization server's issuer identifier
	// (KRILL_MCP_OAUTH_ISSUER), named in the protected-resource metadata.
	// Unset serves no metadata.
	OAuthIssuer string

	// WhagentJWKSURL and WhagentIssuer (KRILL_MCP_WHAGENT_JWKS_URL /
	// KRILL_MCP_WHAGENT_ISSUER) are whagent-net's JWKS endpoint and issuer.
	// Unless both are set, /mcp refuses every agent token.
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

	catalog := tools.NewCatalog(entities, sessions, assembler, querier)
	endpoint := newEndpointConfig(ctx, cfg, pool, catalog, logger)
	if cfg.WhagentJWKSURL != "" && cfg.WhagentIssuer != "" {
		endpoint.Whagent, err = whagent.NewVerifier(ctx, cfg.WhagentJWKSURL, cfg.WhagentIssuer)
		if err != nil {
			return fmt.Errorf("whagent verifier: %w", err)
		}
		endpoint.WhagentIssuer = cfg.WhagentIssuer
	}
	handler := server.NewHandler(endpoint)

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

// newHTTPServer builds the http.Server `mcp` listens on, wrapped in the
// mcpobs.NewHTTPHandler, which gives every streamable-HTTP request a server
// span that its tool calls nest under.
//
// WriteTimeout is deliberately left unset. net/http applies it as an
// absolute deadline measured from when the request header was read, not
// as a per-write budget, so any non-zero value silently breaks the
// transport's long-lived `GET /mcp` listening stream (MCP §2.1.3):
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

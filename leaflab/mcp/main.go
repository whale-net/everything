// Command leaflab-mcp is the stateless read-only MCP server for LeafLab.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
	"github.com/whale-net/everything/libs/go/grpcclient"
	"github.com/whale-net/everything/libs/go/logging"
)

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func loadConfig() Config {
	return Config{
		Addr:               getEnv("LEAFLAB_MCP_ADDR", ":8082"),
		DatabaseURL:        os.Getenv("PG_DATABASE_URL"),
		APIURL:             getEnv("LEAFLAB_API_URL", "leaflab-api:50051"),
		GRPCAuthMode:       strings.ToLower(getEnv("GRPC_AUTH_MODE", "none")),
		PublicURL:          strings.TrimRight(getEnv("MCP_PUBLIC_URL", ""), "/"),
		AuthServerURL:      strings.TrimRight(getEnv("MCP_AUTH_SERVER_URL", ""), "/"),
		OIDCIssuer:         strings.TrimRight(getEnv("OIDC_ISSUER", ""), "/"),
		LogLevel:           strings.ToLower(getEnv("LOG_LEVEL", "info")),
		GrantClientID:      firstEnv("GRANT_OIDC_CLIENT_ID", grantflow.EnvClientID),
		GrantClientSecret:  firstEnv("GRANT_OIDC_CLIENT_SECRET", grantflow.EnvClientSecret),
		GrantRedirectURI:   getEnv(grantflow.EnvRedirectURI, ""),
		GrantEncryptionKey: getEnv(grantflow.EnvEncryptionKey, ""),
		GRPCOIDCClientID:   getEnv("GRPC_OIDC_CLIENT_ID", ""),
	}
}

func getEnv(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}

func parseLogLevel(raw string) slog.Level {
	switch raw {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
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
		ServiceName:   "leaflab-mcp",
		Domain:        "leaflab",
		Level:         parseLogLevel(cfg.LogLevel),
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	ctx := context.Background()
	defer logging.Shutdown(ctx) //nolint:errcheck

	logger := logging.Get("main")

	if cfg.DatabaseURL == "" {
		return fmt.Errorf("PG_DATABASE_URL is required")
	}

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()

	tokenStore, err := apitoken.NewStore(ctx, pool)
	if err != nil {
		return fmt.Errorf("init api token store: %w", err)
	}

	conn, err := grpcclient.NewClient(ctx, cfg.APIURL, grpcauth.NewUserTokenDialOption(grpcauth.AuthMode(cfg.GRPCAuthMode)))
	if err != nil {
		return fmt.Errorf("connect to leaflab-api: %w", err)
	}
	defer conn.Close()

	var exchanger TokenExchanger
	if cfg.OIDCIssuer != "" && (cfg.GrantClientID != "" || cfg.GrantClientSecret != "" || cfg.GrantRedirectURI != "" || cfg.GrantEncryptionKey != "") {
		grantComponents, err := grantflow.Build(ctx, grantflow.Config{
			Issuer:              cfg.OIDCIssuer,
			ClientID:            cfg.GrantClientID,
			ClientSecret:        cfg.GrantClientSecret,
			RedirectURI:         cfg.GrantRedirectURI,
			EncryptionKeySecret: cfg.GrantEncryptionKey,
		}, pool)
		if err != nil {
			return fmt.Errorf("init grantflow: %w", err)
		}
		audience := cfg.GRPCOIDCClientID
		if audience == "" {
			audience = cfg.GrantClientID
		}
		verifier, err := grpcauth.NewOIDCVerifier(ctx, cfg.OIDCIssuer, audience)
		if err != nil {
			return fmt.Errorf("init grant token verifier: %w", err)
		}
		exchanger = grantflow.Exchanger{
			Source:   grantComponents.Source,
			Grant:    grantflow.DefaultGrant,
			Verifier: verifier,
		}
	}

	handler, err := NewMCPHandlerWithOptions(cfg, leaflabapipb.NewLeafLabAPIClient(conn.GetConnection()), NewStoreTokenVerifier(tokenStore), exchanger)
	if err != nil {
		return fmt.Errorf("init mcp handler: %w", err)
	}

	httpServer := &http.Server{
		Addr:         cfg.Addr,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("server failed: %w", err)
		}
		return nil
	case <-shutdownCtx.Done():
		logger.Info("shutdown signal received, draining in-flight requests")
		drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(drainCtx); err != nil {
			logger.Warn("graceful shutdown did not complete cleanly", "error", err)
		}
		return nil
	}
}

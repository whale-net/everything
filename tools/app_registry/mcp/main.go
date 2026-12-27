// Command mcp is the app-registry MCP server: tools over app-registry-api
// that act as the calling user via their forwarded Keycloak token.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/tools/app_registry/mcp/server"
	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
)

func main() {
	logging.Configure(logging.Config{
		ServiceName:   "app-registry-mcp",
		Domain:        "app-registry",
		AppType:       "external-api",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	logger := logging.Get("app_registry/mcp")
	err := run(logger)
	if err != nil {
		logger.Error("app-registry mcp exited", "error", err)
	}
	// os.Exit skips defers, so flush spans and logs first.
	_ = logging.Shutdown(context.Background())
	if err != nil {
		os.Exit(1)
	}
}

func getEnv(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}

func run(logger *slog.Logger) error {
	issuer, clientID := getEnv("OIDC_ISSUER", ""), getEnv("OIDC_CLIENT_ID", "")
	if issuer == "" || clientID == "" {
		return errors.New("OIDC_ISSUER and OIDC_CLIENT_ID are required: the MCP server has no unauthenticated mode")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	verifier, err := grpcauth.NewOIDCVerifier(ctx, issuer, clientID)
	if err != nil {
		return fmt.Errorf("oidc verifier: %w", err)
	}
	reg, err := server.NewRegistryClient(ctx, getEnv("REGISTRY_API_URL", "app-registry-api:50051"))
	if err != nil {
		return err
	}
	defer reg.Close()

	uiBaseURL := getEnv("APP_REGISTRY_UI_URL", "")
	if uiBaseURL == "" {
		logger.Warn("APP_REGISTRY_UI_URL unset: tool output carries no web UI links")
	}
	confirmer, err := confirm.New([]byte(os.Getenv("CONFIRM_SIGNING_KEY")), confirm.MinValidity)
	if err != nil {
		return fmt.Errorf("CONFIRM_SIGNING_KEY: %w", err)
	}

	srv := server.NewServer(reg, uiBaseURL, confirmer, logging.Tracer("app_registry/mcp"), logging.Get("app_registry/mcp/tools"))
	// Stateless: no Mcp-Session-Id, so any replica can serve any request (the
	// chart runs several; confirm tokens are already replica-independent).
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true})
	publicURL := getEnv("MCP_PUBLIC_URL", "")
	if publicURL == "" {
		logger.Warn("MCP_PUBLIC_URL unset: no protected-resource metadata served, clients cannot discover OAuth")
	}
	handler := server.NewHandler(mcpHandler, verifier, issuer, publicURL)

	httpSrv := &http.Server{
		Addr:              ":" + getEnv("PORT", "8001"),
		Handler:           mcpobs.NewHTTPHandler(handler, "app-registry-mcp"),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()
	logger.Info("app-registry mcp listening", "addr", httpSrv.Addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

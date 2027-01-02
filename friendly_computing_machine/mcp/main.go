// Command queue_mcp serves FCM's queue tools over MCP. It reads queue data only
// through FCM's Python queue API, for the person verified from the whagent-net token.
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

	"github.com/whale-net/everything/friendly_computing_machine/mcp/server"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/libs/go/whagent"
)

func main() {
	logging.Configure(logging.Config{
		ServiceName:   "fcm-queue-mcp",
		Domain:        "friendly-computing-machine",
		AppType:       "internal-api",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	logger := logging.Get("fcm/mcp")
	err := run(logger)
	if err != nil {
		logger.Error("fcm queue mcp exited", "error", err)
	}
	// os.Exit skips defers, so flush spans and logs first.
	_ = logging.Shutdown(context.Background())
	if err != nil {
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := server.LoadConfig(os.LookupEnv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	verifier, err := whagent.NewVerifier(ctx, cfg.WhagentJWKSURL, cfg.WhagentIssuer)
	if err != nil {
		return fmt.Errorf("whagent verifier: %w", err)
	}

	// No tools registered yet; later tasks add them via server.ToolSpec.
	srv := mcp.NewServer(&mcp.Implementation{Name: "fcm-queue-mcp", Version: "0.1.0"}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/", whagent.HTTPMiddleware(verifier, cfg.Audience)(mcpobs.NewStreamableHandler(srv)))

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           mcpobs.NewHTTPHandler(mux, "fcm-queue-mcp"),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()
	logger.Info("fcm queue mcp listening", "addr", httpSrv.Addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

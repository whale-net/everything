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

	queue := server.NewQueueClient(cfg.QueueAPIURL, cfg.QueueAPIToken)
	registry, err := server.NewRegistry(toolSpecs(queue), logging.Get("fcm/mcp/tools"), logging.Tracer("fcm/mcp/tools"))
	if err != nil {
		return fmt.Errorf("tool registry: %w", err)
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "fcm-queue-mcp", Version: "0.1.0"}, nil)
	registry.Install(srv)

	auth := server.Auth{Verifier: verifier, Audience: cfg.Audience, Logger: logging.Get("fcm/mcp/auth")}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/", auth.Wrap(mcpobs.NewStreamableHandler(srv)))

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           mcpobs.NewHTTPHandler(mux, "fcm-queue-mcp"),
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()
	logger.Info("fcm queue mcp listening", "addr", httpSrv.Addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Wait for in-flight calls to finish, so their spans are flushed with the rest.
	<-shutdownDone
	return nil
}

// toolSpecs returns the server's tools. Later tasks append their ToolSpec
// here; each one reads queue data through queue.
func toolSpecs(queue *server.QueueClient) []server.ToolSpec {
	return []server.ToolSpec{
		server.ListQueuesTool(queue),
		server.JoinQueueTool(queue),
		server.DeclineQueueTool(queue),
	}
}

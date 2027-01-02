// Command server is calling's HTTP service. It serves /health only, with
// clean shutdown on SIGTERM/SIGINT.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/whale-net/everything/libs/go/logging"
)

// run owns the logging lifecycle: the deferred Shutdown runs before main's os.Exit.
func run() error {
	logging.Configure(logging.Config{
		ServiceName:   "calling-server",
		Domain:        "calling",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	ctx := context.Background()
	defer logging.Shutdown(ctx) //nolint:errcheck

	logger := logging.Get("main")
	addr := getEnv("CALLING_SERVER_ADDR", ":8080")

	httpServer := &http.Server{
		Addr: addr,
		// newMux mounts the operator page only when given its app; nil
		// serves health on its own.
		Handler:      otelhttp.NewHandler(newMux(nil), "calling-server"),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed { //nolint:errorlint // net/http documents this sentinel
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-shutdownCtx.Done():
		logger.Info("shutting down")
		timeoutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(timeoutCtx)
	case err := <-errCh:
		if err != nil {
			logger.Error("server failed", "error", err)
		}
		return err
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

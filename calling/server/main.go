// Command server is calling's HTTP service: /health and the signed-in
// operator page, with clean shutdown on SIGTERM/SIGINT.
package main

import (
	"context"
	"errors"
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
	cfg, err := loadConfig()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		return err
	}
	if cfg.AuthMode == "" || cfg.AuthMode == "none" {
		logger.Warn("AUTH_MODE=none — calling-server is running without Keycloak sign-in (development only)")
	}
	if cfg.FakeTwilio || cfg.FakeWhagent {
		logger.Warn("fake calling dependencies enabled (development only)",
			"fake_twilio", cfg.FakeTwilio, "fake_whagent", cfg.FakeWhagent)
	}

	runtime, err := buildServerApp(ctx, cfg)
	if err != nil {
		logger.Error("failed to initialize application", "error", err)
		return err
	}
	defer runtime.Close()

	sweepCtx, stopSweep := context.WithCancel(context.Background())
	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		runtime.ender.RunSweep(sweepCtx)
	}()
	defer func() {
		stopSweep()
		<-sweepDone
	}()

	httpServer := &http.Server{
		Addr: cfg.Addr,
		// newMux mounts the operator page and Twilio callbacks alongside
		// the health endpoint, which stays exempt from the operator check.
		Handler:      otelhttp.NewHandler(newMux(runtime.app, runtime.callbacks.Register, runtime.live.Register), "calling-server"),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Addr)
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
		return errors.Join(runtime.live.Shutdown(timeoutCtx), httpServer.Shutdown(timeoutCtx))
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

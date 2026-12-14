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

	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/logging"
)

func main() {
	code := run()
	logging.Shutdown(context.Background()) //nolint:errcheck
	os.Exit(code)
}

func run() int {
	logging.Configure(logging.Config{
		ServiceName:   "leaflab-device-api",
		Domain:        "leaflab",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	logger := logging.Get("main")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, getEnv("PG_DATABASE_URL", ""))
	if err != nil {
		logger.Error("database connect failed", "error", err)
		return 1
	}
	defer pool.Close()

	signer, err := newSigner()
	if err != nil {
		logger.Error("signer init failed", "error", err)
		return 1
	}
	cfg := TokenConfig{
		Issuer:           getEnv("TOKEN_ISSUER", "leaflab-device-api"),
		ResourceServerID: getEnv("MQTT_RESOURCE_SERVER_ID", "rabbitmq"),
		Vhost:            getEnv("MQTT_VHOST", "*"),
	}

	srv := &http.Server{
		Addr:              fmt.Sprintf("%s:%s", getEnv("HOST", "0.0.0.0"), getEnv("PORT", "8080")),
		Handler:           NewServer(NewPostgresStore(pool), signer, cfg).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	logger.Info("leaflab-device-api listening", "addr", srv.Addr)

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("serve failed", "error", err)
			return 1
		}
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}
	return 0
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// newSigner picks OpenBao transit when OPENBAO_ADDR is set, else an
// in-process dev signer (keys regenerate on restart).
func newSigner() (Signer, error) {
	if addr := os.Getenv("OPENBAO_ADDR"); addr != "" {
		return &TransitSigner{
			Addr:  addr,
			Token: os.Getenv("OPENBAO_TOKEN"),
			Mount: getEnv("OPENBAO_TRANSIT_MOUNT", "transit"),
			Key:   getEnv("OPENBAO_TRANSIT_KEY", "leaflab-mqtt-jwt"),
		}, nil
	}
	logging.Get("main").Warn("OPENBAO_ADDR unset: using in-process dev signer")
	return NewLocalSigner()
}

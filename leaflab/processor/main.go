package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	logging.Configure(logging.Config{
		ServiceName:   "leaflab-processor",
		Domain:        "leaflab",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	defer logging.Shutdown(context.Background()) //nolint:errcheck

	logger := logging.Get("main")
	logger.Info("starting leaflab-processor", "queue", cfg.QueueName)

	dbPool, err := db.NewPool(context.Background(), cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	defer dbPool.Close()
	logger.Info("database connection established")

	rmqConn, err := rmq.NewConnectionFromURL(cfg.RabbitMQURL)
	if err != nil {
		return fmt.Errorf("failed to connect to RabbitMQ: %w", err)
	}
	defer rmqConn.Close()
	logger.Info("rabbitmq connection established")

	consumer, err := rmq.NewConsumer(rmqConn, cfg.QueueName)
	if err != nil {
		return fmt.Errorf("failed to create consumer: %w", err)
	}
	defer consumer.Close() //nolint:errcheck
	consumer.SetRetryPolicy(processorRetryPolicy)

	// FR9: leaflab-processor publishes its own corrective DeviceConfig
	// pushes directly to the device's config topic, entirely within this
	// process -- no RPC to leaflab-api. Same one-line construction
	// leaflab/api/main.go:69 already uses.
	publisher, err := rmq.NewPublisher(rmqConn)
	if err != nil {
		return fmt.Errorf("failed to create publisher: %w", err)
	}
	defer publisher.Close() //nolint:errcheck

	// RabbitMQ MQTT plugin routes MQTT topics to amq.topic exchange,
	// replacing '/' with '.' in routing keys.
	// leaflab/<device>/sensor/<name> → leaflab.<device>.sensor.<name>
	// leaflab/<device>/manifest      → leaflab.<device>.manifest
	if err := consumer.BindExchange("amq.topic", []string{"leaflab.#"}); err != nil {
		return fmt.Errorf("failed to bind exchange: %w", err)
	}

	repo := NewRepository(dbPool)
	cache := NewSensorCache()

	// Pre-warm the cache from the DB so readings are accepted immediately,
	// even if the device connected and sent its manifest before this process started.
	if entries, err := repo.LoadSensorCache(context.Background()); err != nil {
		logger.Warn("failed to pre-load sensor cache", "err", err)
	} else {
		cache.Load(entries)
		logger.Info("sensor cache pre-loaded", "devices", len(entries))
	}

	if versions, err := repo.LoadConfigVersionCache(context.Background()); err != nil {
		logger.Warn("failed to pre-load config version cache", "err", err)
	} else {
		cache.LoadConfigVersions(versions)
		logger.Info("config version cache pre-loaded", "devices", len(versions))
	}

	handler := NewMessageHandler(logger, repo, cache, publisher)
	handler.sharedUsername = cfg.SharedMQTTUsername
	// Board events only refresh open pages, so ingest runs without them.
	if events, err := rmq.NewPublisherWithExchange(rmqConn, sensorchange.EventsExchange); err != nil {
		logger.Warn("board events are not published", "err", err)
	} else {
		defer events.Close() //nolint:errcheck
		handler.events = events
	}
	consumer.RegisterHandler("leaflab.#", handler.Handle)

	appCtx, appCancel := context.WithCancel(context.Background())
	defer appCancel()

	if err := consumer.Start(appCtx); err != nil {
		return fmt.Errorf("failed to start consumer: %w", err)
	}
	logger.Info("consuming messages", "exchange", "amq.topic", "routing_key", "leaflab.#")

	go handler.RunPendingResend(appCtx, pendingResendInterval)

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigChan:
		logger.Info("received shutdown signal", "signal", sig)
	case <-appCtx.Done():
	}

	logger.Info("shutdown complete")
	return nil
}

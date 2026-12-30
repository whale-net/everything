package lifecycle

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/whale-net/everything/libs/go/rmq"
)

// SessionLifecycleEvent represents a session lifecycle event
type SessionLifecycleEvent struct {
	SessionID int64  `json:"session_id"`
	SGCID     int64  `json:"sgc_id"`
	Status    string `json:"status"`
	ExitCode  *int   `json:"exit_code,omitempty"`
}

// ConsumerManager interface for managing session consumers
type ConsumerManager interface {
	CreateConsumerForSession(ctx context.Context, sessionID int64) error
	DeleteConsumerForSession(sessionID int64) error
}

// Handler handles session lifecycle events
type Handler struct {
	consumer        *rmq.Consumer
	consumerManager ConsumerManager
}

// NewHandler creates a new lifecycle handler
func NewHandler(conn *rmq.Connection, consumerManager ConsumerManager) (*Handler, error) {
	// Create consumer for lifecycle events from external exchange
	// No message limits needed for lifecycle events (low volume)
	consumer, err := rmq.NewConsumerWithOpts(conn, "log-processor-lifecycle", true, false, 0, 0)
	if err != nil {
		return nil, err
	}

	// Bind to session lifecycle events
	if err := consumer.BindExchange("external", []string{
		"manman.session.running",
		"manman.session.stopped",
		"manman.session.crashed",
	}); err != nil {
		consumer.Close()
		return nil, err
	}

	// A retried "running" event must not overtake the session's "stopped".
	consumer.SetRetryPolicy(rmq.RetryPolicy{PreserveOrder: true})

	return &Handler{
		consumer:        consumer,
		consumerManager: consumerManager,
	}, nil
}

// Start starts consuming lifecycle events
func (h *Handler) Start(ctx context.Context) error {
	h.consumer.RegisterHandler("#", func(ctx context.Context, msg rmq.Message) error {
		var event SessionLifecycleEvent
		if err := json.Unmarshal(msg.Body, &event); err != nil {
			slog.Warn("failed to unmarshal lifecycle event", "error", err)
			return nil // Don't retry on unmarshal errors
		}

		slog.Info("received lifecycle event", "session_id", event.SessionID, "status", event.Status)

		switch event.Status {
		case "running":
			// Create queue and consumer for this session
			if err := h.consumerManager.CreateConsumerForSession(ctx, event.SessionID); err != nil {
				slog.Warn("failed to create consumer for session", "session_id", event.SessionID, "error", err)
				return err // Retry on error
			}

		case "stopped", "crashed":
			// Delete queue and close consumer
			if err := h.consumerManager.DeleteConsumerForSession(event.SessionID); err != nil {
				slog.Warn("failed to delete consumer for session", "session_id", event.SessionID, "error", err)
				return err // Retry on error
			}

		case "lost":
			// Do nothing - session may recover
			slog.Info("session marked as lost, keeping queue alive", "session_id", event.SessionID)
		}

		return nil
	})

	return h.consumer.Start(ctx)
}

// Close closes the lifecycle handler
func (h *Handler) Close() error {
	return h.consumer.Close()
}

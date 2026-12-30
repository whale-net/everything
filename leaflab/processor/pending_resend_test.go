package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type pendingListRepo struct {
	stubRepo
	listed chan time.Duration
}

func (r *pendingListRepo) ListBoardsAwaitingAnswer(ctx context.Context, window time.Duration) ([]PendingBoard, error) {
	select {
	case r.listed <- window:
	case <-ctx.Done():
	}
	return nil, nil
}

func TestRunPendingResend_RepeatsUntilCancelled(t *testing.T) {
	repo := &pendingListRepo{listed: make(chan time.Duration)}
	h := NewMessageHandler(slog.Default(), repo, NewSensorCache(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.RunPendingResend(ctx, time.Millisecond)
	}()

	for range 3 {
		select {
		case window := <-repo.listed:
			assert.Equal(t, onlineWindow, window)
		case <-time.After(5 * time.Second):
			t.Fatal("boards awaiting an answer were not listed again")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop on cancel")
	}
}

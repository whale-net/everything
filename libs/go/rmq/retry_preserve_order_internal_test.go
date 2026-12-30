package rmq

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRetry_PreserveOrderHoldsLaterMessagesBehindAFailingOne(t *testing.T) {
	captureRetryLogs(t)
	calls := 0
	var stored []string
	b := newRetryBroker(t, RetryPolicy{PreserveOrder: true, MinDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond},
		func(_ context.Context, m Message) error {
			if string(m.Body) == "first" {
				if calls++; calls <= 5 {
					return errors.New("connection refused")
				}
			}
			stored = append(stored, string(m.Body))
			return nil
		})
	b.publish("sensor.a", "first")
	b.publish("sensor.a", "second")
	b.run()

	if want := []string{"first", "second"}; !slices.Equal(stored, want) {
		t.Errorf("stored = %v, want %v", stored, want)
	}
	if b.requeues != 5 || len(b.delays) != 0 || len(b.drops) != 0 {
		t.Errorf("requeues = %d, delayed = %d, drops = %d, want 5, 0, 0", b.requeues, len(b.delays), len(b.drops))
	}
	if b.consumer.held != 0 {
		t.Errorf("held = %d after success, want 0", b.consumer.held)
	}
}

func TestRetry_PreserveOrderStillDeadLettersPermanentFailure(t *testing.T) {
	captureRetryLogs(t)
	b := newRetryBroker(t, RetryPolicy{PreserveOrder: true}, func(context.Context, Message) error {
		return &PermanentError{Err: errors.New("cannot decode")}
	})
	b.publish("sensor.a", "bad")
	b.run()

	if len(b.drops) != 1 || b.requeues != 0 {
		t.Errorf("drops = %d, requeues = %d, want 1, 0", len(b.drops), b.requeues)
	}
}

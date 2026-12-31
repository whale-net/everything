package rmq

import (
	"bytes"
	"context"
	"errors"
	"log"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const retryTestQueue = "retry-test-queue"

// retryBroker stands in for RabbitMQ with a single in-flight slot and a
// virtual clock: a delayed retry is redelivered only once its delay has passed.
type retryBroker struct {
	t        *testing.T
	consumer *Consumer
	now      time.Duration
	ready    []amqp.Delivery
	delayed  []delayedDelivery
	delays   []time.Duration
	acks     int
	drops    []amqp.Delivery // Nacked without requeue (DLQ or discard)
	requeues int

	scheduleErr  error
	republishErr error
	current      amqp.Delivery
}

type delayedDelivery struct {
	due time.Duration
	d   amqp.Delivery
}

func newRetryBroker(t *testing.T, policy RetryPolicy, handler MessageHandler) *retryBroker {
	b := &retryBroker{t: t}
	b.consumer = &Consumer{queue: retryTestQueue, handlers: map[string]MessageHandler{"sensor.#": handler}}
	b.consumer.SetRetryPolicy(policy)
	b.consumer.scheduleRetry = func(_ context.Context, queue string, delay time.Duration, msg amqp.Publishing) error {
		if b.scheduleErr != nil {
			return b.scheduleErr
		}
		if queue != retryTestQueue {
			t.Errorf("retry scheduled for queue %q, want %q", queue, retryTestQueue)
		}
		b.delays = append(b.delays, delay)
		b.delayed = append(b.delayed, delayedDelivery{due: b.now + delay, d: amqp.Delivery{
			Acknowledger: b,
			Headers:      msg.Headers,
			RoutingKey:   queue, // the broker addresses a returned message to the queue
			Body:         msg.Body,
		}})
		return nil
	}
	b.consumer.republish = func(_ context.Context, queue string, msg amqp.Publishing) error {
		if b.republishErr != nil {
			return b.republishErr
		}
		b.ready = append(b.ready, amqp.Delivery{Acknowledger: b, Headers: msg.Headers, RoutingKey: queue, Body: msg.Body})
		return nil
	}
	return b
}

func (b *retryBroker) Ack(uint64, bool) error { b.acks++; return nil }

func (b *retryBroker) Nack(_ uint64, _, requeue bool) error {
	if requeue {
		b.requeues++
		b.ready = slices.Insert(b.ready, 0, b.current) // RabbitMQ requeues at the head
	} else {
		b.drops = append(b.drops, b.current)
	}
	return nil
}

func (b *retryBroker) Reject(tag uint64, requeue bool) error { return b.Nack(tag, false, requeue) }

func (b *retryBroker) publish(key, body string) {
	b.ready = append(b.ready, amqp.Delivery{Acknowledger: b, RoutingKey: key, Body: []byte(body)})
}

// run delivers until nothing is ready or delayed.
func (b *retryBroker) run() {
	for steps := 0; len(b.ready)+len(b.delayed) > 0; steps++ {
		if steps > 1000 {
			b.t.Fatal("broker did not drain: a message is being retried forever")
		}
		if len(b.ready) == 0 {
			next := 0
			for i, p := range b.delayed {
				if p.due < b.delayed[next].due {
					next = i
				}
			}
			b.now = max(b.now, b.delayed[next].due)
			b.ready = append(b.ready, b.delayed[next].d)
			b.delayed = slices.Delete(b.delayed, next, next+1)
		}
		b.current, b.ready = b.ready[0], b.ready[1:]
		b.consumer.handleMessage(context.Background(), b.current)
	}
}

// captureRetryLogs collects slog output for the duration of a test.
func captureRetryLogs(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	prev, out, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		log.SetOutput(out)
		log.SetFlags(flags)
	})
	return &buf
}

func TestRetry_PermanentFailureIsBoundedThenDeadLetteredWithoutBlocking(t *testing.T) {
	logs := captureRetryLogs(t)
	var handled []string
	var goodAt time.Duration
	var b *retryBroker
	b = newRetryBroker(t, RetryPolicy{MaxPermanentAttempts: 3}, func(_ context.Context, m Message) error {
		handled = append(handled, string(m.Body))
		if m.RoutingKey != "sensor.board1" {
			t.Errorf("routing key = %q, want the original sensor.board1", m.RoutingKey)
		}
		if string(m.Body) == "bad" {
			return &PermanentError{Err: errors.New("cannot decode")}
		}
		goodAt = b.now
		return nil
	})
	b.publish("sensor.board1", "bad")
	b.publish("sensor.board1", "good")
	b.run()

	if want := []string{"bad", "good", "bad", "bad"}; !slices.Equal(handled, want) {
		t.Errorf("handled = %v, want %v", handled, want)
	}
	if goodAt >= time.Minute {
		t.Errorf("good message handled after %s, want under a minute", goodAt)
	}
	if len(b.drops) != 1 || string(b.drops[0].Body) != "bad" || b.requeues != 0 {
		t.Errorf("drops = %d, requeues = %d, want only the bad message dead-lettered once", len(b.drops), b.requeues)
	}
	out := logs.String()
	if n := strings.Count(out, "level=ERROR"); n != 1 {
		t.Fatalf("ERROR logs = %d, want 1:\n%s", n, out)
	}
	for _, want := range []string{"routing_key=sensor.board1", "cannot decode", "attempts=3"} {
		if !strings.Contains(out, want) {
			t.Errorf("error log lacks %q:\n%s", want, out)
		}
	}
}

func TestRetry_DefaultPolicyDeadLettersPermanentFailureImmediately(t *testing.T) {
	captureRetryLogs(t)
	calls := 0
	b := newRetryBroker(t, RetryPolicy{}, func(context.Context, Message) error {
		calls++
		return &PermanentError{Err: errors.New("bad")}
	})
	b.publish("sensor.a", "x")
	b.run()

	if calls != 1 || len(b.drops) != 1 || len(b.delays) != 0 {
		t.Errorf("calls = %d, drops = %d, retries = %d, want 1, 1, 0", calls, len(b.drops), len(b.delays))
	}
}

func TestRetry_TransientFailureOutlastsAttemptBoundAndSucceeds(t *testing.T) {
	logs := captureRetryLogs(t)
	const outage = 10 * time.Minute
	var b *retryBroker
	calls, goodBeforeRecovery := 0, false
	var stored []string
	b = newRetryBroker(t, RetryPolicy{MaxPermanentAttempts: 3}, func(_ context.Context, m Message) error {
		if string(m.Body) == "good" {
			goodBeforeRecovery = b.now < time.Minute
		} else {
			calls++
			if b.now < outage {
				return errors.New("connection refused")
			}
		}
		stored = append(stored, string(m.Body))
		return nil
	})
	b.publish("sensor.a", "during-outage")
	b.publish("sensor.a", "good")
	b.run()

	if want := []string{"good", "during-outage"}; !slices.Equal(stored, want) {
		t.Errorf("stored = %v, want %v", stored, want)
	}
	if !goodBeforeRecovery {
		t.Error("good message waited behind the failing one")
	}
	if len(b.drops) != 0 || b.requeues != 0 {
		t.Errorf("drops = %d, requeues = %d, want 0", len(b.drops), b.requeues)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	if got := b.delays[:len(want)]; !slices.Equal(got, want) {
		t.Errorf("delays = %v, want %v", got, want)
	}
	out := logs.String()
	if strings.Contains(out, "level=ERROR") {
		t.Errorf("transient failures logged at ERROR:\n%s", out)
	}
	if n, limit := strings.Count(out, "level=WARN"), 1+calls/retryWarnEvery; n > limit {
		t.Errorf("WARNING logs = %d over %d attempts, want at most %d", n, calls, limit)
	}
}

func TestRetry_TransientFailuresDoNotUseThePermanentBudget(t *testing.T) {
	captureRetryLogs(t)
	calls := 0
	b := newRetryBroker(t, RetryPolicy{MaxPermanentAttempts: 2}, func(context.Context, Message) error {
		calls++
		if calls <= 5 {
			return errors.New("timeout")
		}
		return &PermanentError{Err: errors.New("constraint violation")}
	})
	b.publish("sensor.a", "x")
	b.run()

	if calls != 7 || len(b.drops) != 1 {
		t.Errorf("calls = %d, drops = %d, want 5 transient + 2 permanent then 1 drop", calls, len(b.drops))
	}
}

func TestRetry_ExpiredMessageIsNotRetriedPastItsDeadline(t *testing.T) {
	logs := captureRetryLogs(t)
	b := newRetryBroker(t, RetryPolicy{}, func(context.Context, Message) error { return errors.New("down") })
	b.ready = append(b.ready, amqp.Delivery{Acknowledger: b, RoutingKey: "sensor.a", Expiration: "500"})
	b.run()

	if len(b.delays) != 0 || len(b.drops) != 1 {
		t.Errorf("retries = %d, drops = %d, want 0, 1", len(b.delays), len(b.drops))
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Error("discarding an expired message should warn")
	}
}

func TestRetry_UnschedulableRetryKeepsTransientAndDeadLettersPermanent(t *testing.T) {
	logs := captureRetryLogs(t)
	policy := RetryPolicy{MaxPermanentAttempts: 3, MinDelay: time.Millisecond, MaxDelay: time.Millisecond}

	var b *retryBroker
	calls := 0
	b = newRetryBroker(t, policy, func(context.Context, Message) error {
		calls++
		if calls < 3 {
			return errors.New("down")
		}
		return nil
	})
	b.scheduleErr = errors.New("access refused")
	b.republishErr = errors.New("channel closed")
	b.publish("sensor.a", "x")
	b.run()
	if b.requeues != 2 || len(b.drops) != 0 || b.acks != 1 {
		t.Errorf("transient: requeues = %d, drops = %d, acks = %d, want 2, 0, 1", b.requeues, len(b.drops), b.acks)
	}
	logs.Reset()

	b = newRetryBroker(t, policy, func(context.Context, Message) error {
		return &PermanentError{Err: errors.New("bad")}
	})
	b.scheduleErr = errors.New("access refused")
	b.publish("sensor.a", "x")
	b.run()
	if b.requeues != 0 || len(b.drops) != 1 {
		t.Errorf("permanent: requeues = %d, drops = %d, want 0, 1", b.requeues, len(b.drops))
	}
	if n := strings.Count(logs.String(), "level=ERROR"); n != 1 {
		t.Errorf("ERROR logs = %d, want 1", n)
	}
}

func TestRetry_UnschedulableRetryDoesNotBlockTheQueue(t *testing.T) {
	var handled []string
	failures := 0
	b := newRetryBroker(t, RetryPolicy{MinDelay: time.Millisecond, MaxDelay: time.Hour}, func(_ context.Context, m Message) error {
		handled = append(handled, m.RoutingKey+" "+string(m.Body))
		if string(m.Body) == "flaky" && failures < 2 {
			failures++
			return errors.New("down")
		}
		return nil
	})
	b.scheduleErr = errors.New("access refused")
	b.publish("sensor.a", "flaky")
	b.publish("sensor.b", "good")
	b.run()

	want := []string{"sensor.a flaky", "sensor.b good", "sensor.a flaky", "sensor.a flaky"}
	if !slices.Equal(handled, want) {
		t.Errorf("handled = %v, want %v", handled, want)
	}
	if b.requeues != 0 || len(b.drops) != 0 {
		t.Errorf("requeues = %d, drops = %d, want 0, 0", b.requeues, len(b.drops))
	}
}

func TestRetry_ReceivedAtIsTheFirstDeliveryAcrossRetries(t *testing.T) {
	var seen []time.Time
	b := newRetryBroker(t, RetryPolicy{}, func(_ context.Context, m Message) error {
		seen = append(seen, m.ReceivedAt)
		if len(seen) < 3 {
			time.Sleep(5 * time.Millisecond)
			return errors.New("down")
		}
		return nil
	})
	b.publish("sensor.a", "x")
	b.run()
	if len(seen) != 3 || seen[0].IsZero() {
		t.Fatalf("seen = %v, want 3 non-zero times", seen)
	}
	for _, at := range seen[1:] {
		if at.UnixMilli() != seen[0].UnixMilli() {
			t.Errorf("ReceivedAt = %v on retry, want %v", at, seen[0])
		}
	}
}

func TestRetryPublishing_KeepsMessageAndStripsDeathHistory(t *testing.T) {
	msg := retryPublishing(amqp.Delivery{
		RoutingKey:    "sensor.a",
		Headers:       amqp.Table{"traceparent": "tp", "x-death": []interface{}{}, "x-first-death-queue": "q"},
		Body:          []byte("body"),
		ReplyTo:       "reply",
		CorrelationId: "corr",
	}, 4, 1, 99)

	want := amqp.Table{
		"traceparent": "tp", HeaderRoutingKey: "sensor.a",
		HeaderAttempts: int64(4), HeaderPermanentAttempts: int64(1), HeaderExpiresAt: int64(99),
	}
	if len(msg.Headers) != len(want) {
		t.Errorf("headers = %v, want %v", msg.Headers, want)
	}
	for k, v := range want {
		if msg.Headers[k] != v {
			t.Errorf("header %s = %v, want %v", k, msg.Headers[k], v)
		}
	}
	if string(msg.Body) != "body" || msg.ReplyTo != "reply" || msg.CorrelationId != "corr" || msg.DeliveryMode != amqp.Persistent {
		t.Errorf("message properties not preserved: %+v", msg)
	}
}

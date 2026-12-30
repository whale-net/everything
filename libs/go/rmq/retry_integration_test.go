//go:build integration

package rmq

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const retryBrokerImage = "rabbitmq:3.13-management@sha256:e582c0bc7766f3342496d8485efb5a1df782b5ce3886ad017e2eaae442311f69"

func startRetryRabbitMQ(t *testing.T) *Connection {
	t.Helper()
	ctx := context.Background()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        retryBrokerImage,
			ExposedPorts: []string{"5672/tcp"},
			WaitingFor:   wait.ForLog("Server startup complete").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start rabbitmq: %v", err)
	}
	endpoint, err := container.PortEndpoint(ctx, "5672/tcp", "amqp")
	if err != nil {
		t.Fatalf("rabbitmq endpoint: %v", err)
	}
	conn, err := NewConnectionFromURL("amqp://guest:guest@" + endpoint[len("amqp://"):] + "/")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestRetryAgainstBroker(t *testing.T) {
	conn := startRetryRabbitMQ(t)

	for _, tc := range []struct {
		name    string
		queue   string
		durable bool
	}{
		{"durable queue with DLQ", "retry-durable", true},
		{"anonymous queue", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			setup, err := conn.Channel()
			if err != nil {
				t.Fatal(err)
			}
			defer setup.Close()
			exchange := "retry-exchange-" + tc.name
			if err := setup.ExchangeDeclare(exchange, "topic", false, true, false, false, nil); err != nil {
				t.Fatal(err)
			}

			consumer, err := NewConsumerWithOpts(conn, tc.queue, tc.durable, false, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer consumer.Close()
			if err := consumer.BindExchange(exchange, []string{"sensor.#"}); err != nil {
				t.Fatal(err)
			}
			consumer.SetRetryPolicy(RetryPolicy{MaxPermanentAttempts: 3, MinDelay: 50 * time.Millisecond, MaxDelay: 200 * time.Millisecond})

			var mu sync.Mutex
			calls := map[string]int{}
			done := make(chan string, 10)
			consumer.RegisterHandler("sensor.#", func(_ context.Context, m Message) error {
				mu.Lock()
				defer mu.Unlock()
				body := string(m.Body)
				calls[body]++
				if m.RoutingKey != "sensor."+body {
					t.Errorf("%s delivered with routing key %q", body, m.RoutingKey)
				}
				switch {
				case body == "bad":
					return &PermanentError{Err: errors.New("cannot decode")}
				case body == "flaky" && calls[body] <= 6:
					return errors.New("connection refused")
				}
				done <- body
				return nil
			})
			if err := consumer.Start(ctx); err != nil {
				t.Fatal(err)
			}
			for _, body := range []string{"bad", "flaky", "good"} {
				if err := setup.PublishWithContext(ctx, exchange, "sensor."+body, false, false, amqp.Publishing{Body: []byte(body)}); err != nil {
					t.Fatal(err)
				}
			}

			for _, want := range []string{"good", "flaky"} {
				select {
				case got := <-done:
					if got != want {
						t.Fatalf("succeeded %q, want %q", got, want)
					}
				case <-time.After(30 * time.Second):
					t.Fatalf("timed out waiting for %q", want)
				}
			}

			if tc.durable {
				var dead amqp.Delivery
				deadline := time.Now().Add(10 * time.Second)
				for ok := false; !ok; {
					if dead, ok, err = setup.Get(tc.queue+"-dlq", true); err != nil {
						t.Fatal(err)
					}
					if time.Now().After(deadline) {
						t.Fatal("bad message never reached the DLQ")
					}
					time.Sleep(20 * time.Millisecond)
				}
				if string(dead.Body) != "bad" || dead.Headers[HeaderRoutingKey] != "sensor.bad" {
					t.Errorf("dead-lettered %q with headers %v", dead.Body, dead.Headers)
				}
			}

			// Longer than MaxDelay, so a further retry would have arrived.
			time.Sleep(time.Second)
			mu.Lock()
			defer mu.Unlock()
			if calls["bad"] != 3 || calls["flaky"] != 7 || calls["good"] != 1 {
				t.Errorf("calls = %v, want bad:3 flaky:7 good:1", calls)
			}
		})
	}
}

// PreserveOrder relies on the broker returning a requeued message ahead of
// those published after it.
func TestRetryPreserveOrderAgainstBroker(t *testing.T) {
	conn := startRetryRabbitMQ(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const queue = "retry-preserve-order"
	consumer, err := NewConsumer(conn, queue)
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	consumer.SetRetryPolicy(RetryPolicy{PreserveOrder: true, MinDelay: 20 * time.Millisecond, MaxDelay: 50 * time.Millisecond})

	bodies := []string{"first", "second", "third"}
	var mu sync.Mutex
	var stored []string
	failures := 0
	done := make(chan struct{})
	consumer.RegisterHandler("#", func(_ context.Context, m Message) error {
		mu.Lock()
		defer mu.Unlock()
		if string(m.Body) == "first" && failures < 5 {
			failures++
			return errors.New("connection refused")
		}
		if stored = append(stored, string(m.Body)); len(stored) == len(bodies) {
			close(done)
		}
		return nil
	})

	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	// Published before consuming starts, so all three are waiting in the queue.
	for _, body := range bodies {
		if err := ch.PublishWithContext(ctx, "", queue, false, false, amqp.Publishing{Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := consumer.Start(ctx); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for all messages")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(stored, bodies) {
		t.Errorf("stored = %v, want %v", stored, bodies)
	}
}

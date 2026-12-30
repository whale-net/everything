//go:build integration

// Board messages that fail, against a real RabbitMQ and Postgres: a message
// that can never succeed is set aside without wedging the queue, and a database
// outage loses nothing.
package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	"github.com/whale-net/everything/libs/go/rmq"
)

const boardFailureBrokerImage = "rabbitmq:3.13-management@sha256:e582c0bc7766f3342496d8485efb5a1df782b5ce3886ad017e2eaae442311f69"

// boardFailureQueue is a processor consumer wired to a throwaway broker.
type boardFailureQueue struct {
	t        *testing.T
	consumer *rmq.Consumer
	ch       *amqp.Channel

	mu       sync.Mutex
	attempts map[string]int // by routing key
}

const boardFailureQueueName = "leaflab-processor-board-failure"

func newBoardFailureQueue(t *testing.T) *boardFailureQueue {
	t.Helper()
	ctx := context.Background()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        boardFailureBrokerImage,
			ExposedPorts: []string{"5672/tcp"},
			WaitingFor:   wait.ForLog("Server startup complete").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)
	endpoint, err := container.PortEndpoint(ctx, "5672/tcp", "")
	require.NoError(t, err)

	conn, err := rmq.NewConnectionFromURL("amqp://guest:guest@" + endpoint + "/")
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	consumer, err := rmq.NewConsumer(conn, boardFailureQueueName)
	require.NoError(t, err)
	t.Cleanup(func() { consumer.Close() })
	require.NoError(t, consumer.BindExchange("amq.topic", []string{"leaflab.#"}))
	ch, err := conn.Channel()
	require.NoError(t, err)
	t.Cleanup(func() { ch.Close() })

	return &boardFailureQueue{t: t, consumer: consumer, ch: ch, attempts: map[string]int{}}
}

func (q *boardFailureQueue) start(h *MessageHandler, policy rmq.RetryPolicy) {
	q.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	q.t.Cleanup(cancel)
	q.consumer.SetRetryPolicy(policy)
	q.consumer.RegisterHandler("leaflab.#", func(ctx context.Context, msg rmq.Message) error {
		q.mu.Lock()
		q.attempts[msg.RoutingKey]++
		q.mu.Unlock()
		return h.Handle(ctx, msg)
	})
	require.NoError(q.t, q.consumer.Start(ctx))
}

func (q *boardFailureQueue) attemptsFor(key string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.attempts[key]
}

func (q *boardFailureQueue) publish(key string, msg proto.Message) {
	q.t.Helper()
	body, err := proto.Marshal(msg)
	require.NoError(q.t, err)
	require.NoError(q.t, q.ch.PublishWithContext(context.Background(), "amq.topic", key, false, false, amqp.Publishing{Body: body}))
}

func (q *boardFailureQueue) deadLetter() (amqp.Delivery, bool) {
	q.t.Helper()
	d, ok, err := q.ch.Get(boardFailureQueueName+"-dlq", true)
	require.NoError(q.t, err)
	return d, ok
}

type boardFailureLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *boardFailureLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *boardFailureLog) errorLines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if strings.Contains(line, `"level":"ERROR"`) {
			out = append(out, line)
		}
	}
	return out
}

// captureBoardFailureLog collects the handler's and the consumer's log lines.
func captureBoardFailureLog(t *testing.T) (*boardFailureLog, *slog.Logger) {
	t.Helper()
	out := &boardFailureLog{}
	logger := slog.New(slog.NewJSONHandler(out, nil))
	previous := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(previous) })
	return out, logger
}

func boardFailureManifest(deviceID string, sensors ...*firmwarepb.SensorDescriptor) *firmwarepb.DeviceManifest {
	return &firmwarepb.DeviceManifest{DeviceId: deviceID, Sensors: sensors}
}

func boardFailureSensor(name, unit string, address uint32) *firmwarepb.SensorDescriptor {
	return &firmwarepb.SensorDescriptor{Name: name, Unit: unit, I2CAddress: address,
		Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE}
}

func registerBoardFailureSensor(t *testing.T, h *MessageHandler, deviceID string) {
	t.Helper()
	body, err := proto.Marshal(boardFailureManifest(deviceID, boardFailureSensor("lux", "lx", 0x23)))
	require.NoError(t, err)
	require.NoError(t, h.Handle(context.Background(),
		rmq.Message{RoutingKey: "leaflab." + deviceID + ".manifest", Body: body}))
}

func boardFailureReadings(pool *pgxpool.Pool, deviceID string) int {
	var n int
	if err := pool.QueryRow(context.Background(), `
		SELECT count(*) FROM sensor_reading r
		JOIN sensor s USING (sensor_id) JOIN board b USING (board_id)
		WHERE b.device_id = $1`, deviceID).Scan(&n); err != nil {
		return -1
	}
	return n
}

func TestConstraintViolatingManifestIsDeadLetteredAndDoesNotWedgeTheQueue(t *testing.T) {
	ctx := context.Background()
	q := newBoardFailureQueue(t)
	pool := newLeafLabTestPool(t)
	logs, logger := captureBoardFailureLog(t)
	h := NewMessageHandler(logger, NewRepository(pool), NewSensorCache(), nil)

	// A test-only unique index, so the violation does not depend on how the
	// processor happens to resolve sensor names.
	_, err := pool.Exec(ctx, `CREATE UNIQUE INDEX board_failure_unit ON sensor (board_id, unit) WHERE unit = 'dup'`)
	require.NoError(t, err)
	registerBoardFailureSensor(t, h, "stuck")
	registerBoardFailureSensor(t, h, "other")

	q.start(h, processorRetryPolicy)
	published := time.Now()
	q.publish("leaflab.stuck.manifest", boardFailureManifest("stuck",
		boardFailureSensor("x", "dup", 0x40), boardFailureSensor("y", "dup", 0x41)))
	q.publish("leaflab.stuck.sensor.lux", &firmwarepb.SensorReading{Value: 1})
	q.publish("leaflab.other.sensor.lux", &firmwarepb.SensorReading{Value: 2})

	require.Eventually(t, func() bool {
		return boardFailureReadings(pool, "stuck") == 1 && boardFailureReadings(pool, "other") == 1
	}, time.Until(published.Add(time.Minute)), 100*time.Millisecond, "later readings were not stored")

	var dead amqp.Delivery
	require.Eventually(t, func() bool {
		var ok bool
		dead, ok = q.deadLetter()
		return ok
	}, time.Minute, 200*time.Millisecond, "the manifest never reached the DLQ")
	assert.Equal(t, "leaflab.stuck.manifest", dead.Headers[rmq.HeaderRoutingKey])

	// Longer than the next backoff step, so a further retry would have arrived.
	time.Sleep(20 * time.Second)
	assert.Equal(t, processorRetryPolicy.MaxPermanentAttempts, q.attemptsFor("leaflab.stuck.manifest"))
	errorLines := logs.errorLines()
	require.Len(t, errorLines, 1, "want exactly one error log")
	assert.Contains(t, errorLines[0], "board stuck")
	assert.Contains(t, errorLines[0], "23505")
}

func TestDatabaseOutagePastTheAttemptBoundIsRetriedUntilStored(t *testing.T) {
	ctx := context.Background()
	q := newBoardFailureQueue(t)
	pool := newLeafLabTestPool(t)
	logs, logger := captureBoardFailureLog(t)

	// The handler's own pool, whose connections can be cut and refused.
	var down atomic.Bool
	cfg := pool.Config()
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if down.Load() {
			return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
		}
		return dial(ctx, network, addr)
	}
	outagePool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(outagePool.Close)

	registerBoardFailureSensor(t, NewMessageHandler(logger, NewRepository(outagePool), NewSensorCache(), nil), "known")
	// A fresh cache, so the reading needs the database for its lookup too.
	h := NewMessageHandler(logger, NewRepository(outagePool), NewSensorCache(), nil)

	down.Store(true)
	outagePool.Reset()

	// The real attempt bound, with shorter delays.
	policy := processorRetryPolicy
	policy.MinDelay, policy.MaxDelay = 100*time.Millisecond, 400*time.Millisecond
	q.start(h, policy)
	q.publish("leaflab.known.sensor.lux", &firmwarepb.SensorReading{Value: 1})
	q.publish("leaflab.fresh.manifest", boardFailureManifest("fresh", boardFailureSensor("lux", "lx", 0x23)))

	require.Eventually(t, func() bool {
		return q.attemptsFor("leaflab.known.sensor.lux") > policy.MaxPermanentAttempts+2 &&
			q.attemptsFor("leaflab.fresh.manifest") > policy.MaxPermanentAttempts+2
	}, time.Minute, 100*time.Millisecond, "messages were not retried past the attempt bound")
	_, dead := q.deadLetter()
	require.False(t, dead, "a message was dead-lettered during the outage")

	down.Store(false)

	require.Eventually(t, func() bool {
		var sensors int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM sensor s JOIN board b USING (board_id)
			WHERE b.device_id = 'fresh'`).Scan(&sensors)
		return err == nil && sensors == 1 && boardFailureReadings(pool, "known") == 1
	}, time.Minute, 100*time.Millisecond, "messages were not stored after the database returned")
	_, dead = q.deadLetter()
	assert.False(t, dead)
	assert.Empty(t, logs.errorLines())
}

//go:build integration

// A database outage longer than the consumer's attempt bound must lose no
// message: real RabbitMQ and Postgres, with the database cut off by a proxy.
package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/libs/go/rmq"
)

const outageBrokerImage = "rabbitmq:3.13-management@sha256:e582c0bc7766f3342496d8485efb5a1df782b5ce3886ad017e2eaae442311f69"

// outageProxy forwards TCP to Postgres until it is taken down.
type outageProxy struct {
	target   string
	listener net.Listener
	mu       sync.Mutex
	down     bool
	conns    []net.Conn
}

func startOutageProxy(t *testing.T, target string) *outageProxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &outageProxy{target: target, listener: l}
	t.Cleanup(func() {
		l.Close()
		p.setDown(true)
	})
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			p.forward(client)
		}
	}()
	return p
}

func (p *outageProxy) forward(client net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		client.Close()
		return
	}
	server, err := net.Dial("tcp", p.target)
	if err != nil {
		client.Close()
		return
	}
	p.conns = append(p.conns, client, server)
	go func() { _, _ = io.Copy(server, client); server.Close() }()
	go func() { _, _ = io.Copy(client, server); client.Close() }()
}

func (p *outageProxy) setDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
	if down {
		for _, c := range p.conns {
			c.Close()
		}
		p.conns = nil
	}
}

func startOutageRabbitMQ(t *testing.T) *rmq.Connection {
	t.Helper()
	ctx := context.Background()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        outageBrokerImage,
			ExposedPorts: []string{"5672/tcp"},
			WaitingFor:   wait.ForLog("Server startup complete").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start rabbitmq: %v", err)
	}
	endpoint, err := container.PortEndpoint(ctx, "5672/tcp", "")
	if err != nil {
		t.Fatalf("rabbitmq endpoint: %v", err)
	}
	conn, err := rmq.NewConnectionFromURL("amqp://guest:guest@" + endpoint + "/")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

type outagePublisher struct{}

func (outagePublisher) Publish(context.Context, string, string, interface{}) error { return nil }

func TestDatabaseOutageLongerThanAttemptBoundLosesNoMessage(t *testing.T) {
	const (
		device   = "outage-board"
		queue    = "outage-processor"
		readings = 5
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool := newLeafLabTestPool(t)

	cfg := pool.Config().Copy()
	proxy := startOutageProxy(t, net.JoinHostPort(cfg.ConnConfig.Host, strconv.Itoa(int(cfg.ConnConfig.Port))))
	addr := proxy.listener.Addr().(*net.TCPAddr)
	cfg.ConnConfig.Host, cfg.ConnConfig.Port = "127.0.0.1", uint16(addr.Port)
	cfg.ConnConfig.Fallbacks = nil
	proxied, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer proxied.Close()

	conn := startOutageRabbitMQ(t)
	consumer, err := rmq.NewConsumer(conn, queue)
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	if err := consumer.BindExchange("amq.topic", []string{"leaflab.#"}); err != nil {
		t.Fatal(err)
	}
	// The processor's real attempt bound, with shorter delays.
	policy := processorRetryPolicy
	policy.MinDelay, policy.MaxDelay = 50*time.Millisecond, 250*time.Millisecond
	consumer.SetRetryPolicy(policy)

	handler := NewMessageHandler(slog.Default(), NewRepository(proxied), NewSensorCache(), outagePublisher{})
	var mu sync.Mutex
	failures := map[string]int{}
	consumer.RegisterHandler("leaflab.#", func(ctx context.Context, msg rmq.Message) error {
		err := handler.Handle(ctx, msg)
		if err != nil {
			mu.Lock()
			failures[msg.RoutingKey+"/"+string(msg.Body)]++
			mu.Unlock()
		}
		return err
	})
	if err := consumer.Start(ctx); err != nil {
		t.Fatal(err)
	}

	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	publish := func(key string, m proto.Message) {
		t.Helper()
		body, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := ch.PublishWithContext(ctx, "amq.topic", key, false, false, amqp.Publishing{Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	eventually := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(time.Minute); !cond(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	manifest := func(id string) *firmwarepb.DeviceManifest {
		return &firmwarepb.DeviceManifest{Sensors: []*firmwarepb.SensorDescriptor{
			{Name: id + "-light", Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx"},
		}}
	}

	// The sensor is registered before the outage.
	publish("leaflab."+device+".manifest", manifest(device))
	eventually("the first manifest", func() bool { return count(`SELECT count(*) FROM sensor`) == 1 })

	proxy.setDown(true)
	for i := 1; i <= readings; i++ {
		publish("leaflab."+device+".sensor."+device+"-light", &firmwarepb.SensorReading{Value: float32(i)})
	}
	publish("leaflab.second-board.manifest", manifest("second-board"))
	publish("leaflab."+device+".firmware.report", &firmwarepb.FirmwareReport{HardwareTarget: "esp32"})
	publish("leaflab."+device+".config", &configpb.DeviceConfig{Version: 1})
	publish("leaflab."+device+".config.ack", &configpb.DeviceConfigAck{AppliedVersion: 1, Accepted: true})
	const published = readings + 4

	eventually("every message to fail well past the attempt bound", func() bool {
		mu.Lock()
		defer mu.Unlock()
		past := 0
		for _, n := range failures {
			if n > 3*policy.MaxPermanentAttempts {
				past++
			}
		}
		// The pre-outage manifest may still be in flight and fail too.
		return past >= published
	})
	proxy.setDown(false)

	eventually("every message to be processed", func() bool {
		return count(`SELECT count(DISTINCT value) FROM sensor_reading`) == readings &&
			count(`SELECT count(*) FROM sensor`) == 2 &&
			count(`SELECT count(*) FROM board_firmware_report`) >= 1 &&
			count(`SELECT count(*) FROM device_config WHERE version = 1 AND accepted`) == 1
	})
	dlq, err := ch.QueueInspect(queue + "-dlq")
	if err != nil {
		t.Fatal(err)
	}
	if dlq.Messages != 0 {
		t.Errorf("dead-lettered %d messages during the outage, want none", dlq.Messages)
	}
}

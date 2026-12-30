//go:build integration

// A queue and board left stuck by an earlier processor: a queue declared with
// its long-standing arguments holding a manifest that moved a sensor name, and a
// board holding a newer config version than any LeafLab recorded.
package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/libs/go/rmq"
)

func TestStuckQueueAndBoardRecoverOnStartWithoutIntervention(t *testing.T) {
	const (
		device = "stuck-board"
		queue  = "stuck-processor"
		sensor = "light"
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool := newLeafLabTestPool(t)
	conn := startOutageRabbitMQ(t)
	repo := NewRepository(pool)
	handler := func(p correctivePublisher) *MessageHandler {
		return NewMessageHandler(slog.Default(), repo, NewSensorCache(), p)
	}
	marshal := func(m proto.Message) []byte {
		t.Helper()
		body, err := proto.Marshal(m)
		require.NoError(t, err)
		return body
	}
	manifest := func(address uint32) []byte {
		return marshal(&firmwarepb.DeviceManifest{Sensors: []*firmwarepb.SensorDescriptor{
			{Name: sensor, Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE, Unit: "lx", I2CAddress: address},
		}})
	}

	// State left behind: the sensor at its old wiring, an accepted config far
	// behind the board, and a newer one still awaiting its answer.
	require.NoError(t, handler(outagePublisher{}).Handle(ctx,
		rmq.Message{RoutingKey: "leaflab." + device + ".manifest", Body: manifest(0x23)}))
	_, err := pool.Exec(ctx, `
		INSERT INTO device_config (board_id, version, config_json, accepted, acked_at)
		SELECT board_id, v.version, '{"sensors":[{"name":"light","i2cAddress":35}]}', v.accepted,
		       CASE WHEN v.accepted THEN NOW() END
		FROM board, (VALUES (3, TRUE), (9, FALSE)) AS v(version, accepted)
		WHERE device_id = $1`, device)
	require.NoError(t, err)
	held := uint64(time.Now().Add(72 * time.Hour).UnixMilli())

	ch, err := conn.Channel()
	require.NoError(t, err)
	defer ch.Close()
	_, err = ch.QueueDeclare(queue+"-dlq", true, false, false, false, nil)
	require.NoError(t, err)
	_, err = ch.QueueDeclare(queue, true, false, false, false,
		amqp.Table{"x-dead-letter-exchange": "", "x-dead-letter-routing-key": queue + "-dlq"})
	require.NoError(t, err)
	require.NoError(t, ch.QueueBind(queue, "leaflab.#", "amq.topic", false, nil))
	publish := func(suffix string, body []byte) {
		t.Helper()
		require.NoError(t, ch.PublishWithContext(ctx, "amq.topic", "leaflab."+device+"."+suffix, false, false,
			amqp.Publishing{Body: body, DeliveryMode: amqp.Persistent}))
	}
	backlog := []struct {
		suffix string
		body   []byte
	}{
		{"manifest", manifest(0x5c)}, // same name, new wiring
		{"manifest", []byte{0xff, 0xff}},
		{"sensor." + sensor, marshal(&firmwarepb.SensorReading{Value: 42})},
		{"config.ack", marshal(&configpb.DeviceConfigAck{AppliedVersion: 9, Reason: desiredstate.StaleVersion})},
	}
	for _, m := range backlog {
		publish(m.suffix, m.body)
	}

	// The board: rejects anything not above what it holds.
	boardQueue, err := ch.QueueDeclare("", false, true, true, false, nil)
	require.NoError(t, err)
	require.NoError(t, ch.QueueBind(boardQueue.Name, "leaflab."+device+".config", "amq.topic", false, nil))
	offers, err := ch.Consume(boardQueue.Name, "", true, true, false, false, nil)
	require.NoError(t, err)
	accepted := make(chan *configpb.DeviceConfig, 1)
	boardCh, err := conn.Channel()
	require.NoError(t, err)
	defer boardCh.Close()
	go func() {
		for offer := range offers {
			var cfg configpb.DeviceConfig
			if err := proto.Unmarshal(offer.Body, &cfg); err != nil {
				t.Errorf("board cannot decode config: %v", err)
				return
			}
			ack := &configpb.DeviceConfigAck{AppliedVersion: cfg.Version, Accepted: cfg.Version > held}
			if !ack.Accepted {
				ack.Reason = desiredstate.StaleVersion
			}
			body, _ := proto.Marshal(ack)
			if err := boardCh.PublishWithContext(ctx, "amq.topic", "leaflab."+device+".config.ack", false, false,
				amqp.Publishing{Body: body}); err != nil {
				return
			}
			if ack.Accepted {
				accepted <- &cfg
			}
		}
	}()

	// Deploy: the processor starts as main does.
	consumer, err := rmq.NewConsumer(conn, queue)
	require.NoError(t, err)
	defer consumer.Close()
	waiting, err := ch.QueueInspect(queue)
	require.NoError(t, err)
	require.Equal(t, len(backlog), waiting.Messages, "starting must not purge the existing queue")
	policy := processorRetryPolicy
	policy.MinDelay, policy.MaxDelay = 50*time.Millisecond, 250*time.Millisecond
	consumer.SetRetryPolicy(policy)
	publisher, err := rmq.NewPublisher(conn)
	require.NoError(t, err)
	defer publisher.Close()
	require.NoError(t, consumer.BindExchange("amq.topic", []string{"leaflab.#"}))
	consumer.RegisterHandler("leaflab.#", handler(publisher).Handle)
	require.NoError(t, consumer.Start(ctx))

	var got *configpb.DeviceConfig
	select {
	case got = <-accepted:
	case <-time.After(time.Minute):
		t.Fatal("the board never accepted a config")
	}
	require.Len(t, got.Sensors, 1)
	assert.Equal(t, sensor, got.Sensors[0].Name)
	assert.Equal(t, uint32(0x5c), got.Sensors[0].I2CAddress)

	count := func(query string, args ...any) (n int) {
		t.Helper()
		require.NoError(t, pool.QueryRow(ctx, query, args...).Scan(&n))
		return n
	}
	assert.Eventually(t, func() bool {
		dlq, err := ch.QueueInspect(queue + "-dlq")
		return err == nil && dlq.Messages == 1 &&
			count(`SELECT count(*) FROM sensor_reading WHERE value = 42`) == 1 &&
			count(`SELECT count(*) FROM device_config WHERE accepted AND version = $1`, int64(got.Version)) == 1
	}, time.Minute, 100*time.Millisecond, "backlog drained, one dead letter, accepted config recorded")
	assert.Equal(t, 1, count(`SELECT count(*) FROM sensor`), "the moved sensor keeps its identity")
}

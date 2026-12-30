//go:build integration

package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startOAuthBroker runs RabbitMQ (MQTT + oauth2 backend) trusting the
// signer's public key, and returns its MQTT address.
func startOAuthBroker(t *testing.T, sg *LocalSigner, cfg TokenConfig) string {
	t.Helper()
	ctx := context.Background()
	der, err := x509.MarshalPKIXPublicKey(&sg.keys[sg.latest].PublicKey)
	require.NoError(t, err)
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	kid := sg.prefix + "v1"
	conf := fmt.Sprintf(`auth_backends.1 = oauth2
auth_oauth2.resource_server_id = %s
auth_oauth2.default_key = %s
auth_oauth2.signing_keys.%s = /etc/rabbitmq/jwt_pub.pem
mqtt.allow_anonymous = false
`, cfg.ResourceServerID, kid, kid)

	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "rabbitmq:4.4",
			ExposedPorts: []string{"1883/tcp"},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(conf), ContainerFilePath: "/etc/rabbitmq/conf.d/10-test.conf", FileMode: 0o644},
				{Reader: strings.NewReader(string(pubPEM)), ContainerFilePath: "/etc/rabbitmq/jwt_pub.pem", FileMode: 0o644},
				{Reader: strings.NewReader("[rabbitmq_mqtt,rabbitmq_auth_backend_oauth2].\n"), ContainerFilePath: "/etc/rabbitmq/enabled_plugins", FileMode: 0o644},
			},
			WaitingFor: wait.ForListeningPort("1883/tcp").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(ctx) })
	if cfg.LoginVhost != "" {
		code, _, err := c.Exec(ctx, []string{"rabbitmqctl", "await_startup"})
		require.NoError(t, err)
		require.Zero(t, code)
		code, _, err = c.Exec(ctx, []string{"rabbitmqctl", "add_vhost", cfg.LoginVhost})
		require.NoError(t, err)
		require.Zero(t, code)
	}
	host, err := c.Host(ctx)
	require.NoError(t, err)
	port, err := c.MappedPort(ctx, "1883/tcp")
	require.NoError(t, err)
	return fmt.Sprintf("tcp://%s:%s", host, port.Port())
}

func connectBoard(t *testing.T, addr string, sg Signer, cfg TokenConfig, id string) (mqtt.Client, error) {
	t.Helper()
	tok, _, err := mintToken(context.Background(), sg, cfg, id, time.Now())
	require.NoError(t, err)
	c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(addr).SetClientID(id).
		SetUsername(cfg.mqttUsername(id)).SetPassword(tok).SetAutoReconnect(false).SetCleanSession(true).
		SetConnectTimeout(10 * time.Second))
	tk := c.Connect()
	if !tk.WaitTimeout(15*time.Second) || tk.Error() != nil {
		return nil, fmt.Errorf("connect: %v", tk.Error())
	}
	t.Cleanup(func() { c.Disconnect(100) })
	return c, nil
}

// refused reports whether the broker rejected the operation (error or no ack).
func refused(tk mqtt.Token) bool {
	if !tk.WaitTimeout(8*time.Second) || tk.Error() != nil {
		return true
	}
	// A refused SUBSCRIBE is a SUBACK with failure code 0x80, not an error.
	if st, ok := tk.(*mqtt.SubscribeToken); ok {
		for _, qos := range st.Result() {
			if qos == 0x80 {
				return true
			}
		}
	}
	return false
}

func TestBrokerConfinesBoardToOwnTopics(t *testing.T) {
	t.Run("default vhost", func(t *testing.T) {
		testBrokerConfinement(t, TokenConfig{Issuer: "test", ResourceServerID: "rabbitmq", Vhost: "*"})
	})
	t.Run("named vhost", func(t *testing.T) {
		testBrokerConfinement(t, TokenConfig{Issuer: "test", ResourceServerID: "rabbitmq", Vhost: "leaf-lab-test", LoginVhost: "leaf-lab-test"})
	})
}

func testBrokerConfinement(t *testing.T, cfg TokenConfig) {
	sg, err := NewLocalSigner()
	require.NoError(t, err)
	addr := startOAuthBroker(t, sg, cfg)
	const a, b = "leaflab-aaaaaaaaaaaa", "leaflab-bbbbbbbbbbbb"

	// Board B listens on its own config topic; A must never reach it.
	bc, err := connectBoard(t, addr, sg, cfg, b)
	require.NoError(t, err)
	got := make(chan string, 4)
	require.False(t, refused(bc.Subscribe("leaflab/"+b+"/config", 1, func(_ mqtt.Client, m mqtt.Message) {
		got <- string(m.Payload())
	})), "board must subscribe to its own topics")

	t.Run("own topics allowed", func(t *testing.T) {
		ac, err := connectBoard(t, addr, sg, cfg, a)
		require.NoError(t, err)
		assert.False(t, refused(ac.Publish("leaflab/"+a+"/sensor/light", 1, false, "1")))
		assert.False(t, refused(ac.Subscribe("leaflab/"+a+"/config", 1, nil)))
	})

	for _, topic := range []string{"leaflab/" + b + "/config", "leaflab/" + b + "/sensor/light", "leaflab/" + b + "/status"} {
		t.Run("publish refused "+topic, func(t *testing.T) {
			ac, err := connectBoard(t, addr, sg, cfg, a)
			require.NoError(t, err)
			assert.True(t, refused(ac.Publish(topic, 1, false, "intruder")))
		})
		t.Run("subscribe refused "+topic, func(t *testing.T) {
			ac, err := connectBoard(t, addr, sg, cfg, a)
			require.NoError(t, err)
			assert.True(t, refused(ac.Subscribe(topic, 1, nil)))
		})
	}

	select {
	case m := <-got:
		t.Fatalf("board B received a message published by board A: %q", m)
	case <-time.After(2 * time.Second):
	}

	t.Run("expired login refused", func(t *testing.T) {
		tok, _, err := mintToken(context.Background(), sg, cfg, a, time.Now().Add(-48*time.Hour))
		require.NoError(t, err)
		c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(addr).SetClientID(a).SetUsername(a).SetPassword(tok).SetAutoReconnect(false))
		tk := c.Connect()
		tk.WaitTimeout(15 * time.Second)
		assert.Error(t, tk.Error())
	})
}

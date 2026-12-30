package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadBrokerEndpointEnv(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		want    BrokerEndpoint
		wantErr bool
	}{
		{
			name: "host unset leaves endpoint empty",
			env:  map[string]string{},
			want: BrokerEndpoint{},
		},
		{
			name: "host only uses defaults",
			env:  map[string]string{"MQTT_BROKER_HOST": "rmq.leaflab.example"},
			want: BrokerEndpoint{Host: "rmq.leaflab.example", Port: 8883, TLS: true},
		},
		{
			name: "explicit port and tls false are preserved",
			env: map[string]string{
				"MQTT_BROKER_HOST": "rmq.leaflab.example",
				"MQTT_BROKER_PORT": "1883",
				"MQTT_BROKER_TLS":  "false",
			},
			want: BrokerEndpoint{Host: "rmq.leaflab.example", Port: 1883, TLS: false},
		},
		{
			name: "port above range is rejected",
			env: map[string]string{
				"MQTT_BROKER_HOST": "rmq.leaflab.example",
				"MQTT_BROKER_PORT": "65536",
			},
			wantErr: true,
		},
		{
			name: "port zero is rejected",
			env: map[string]string{
				"MQTT_BROKER_HOST": "rmq.leaflab.example",
				"MQTT_BROKER_PORT": "0",
			},
			wantErr: true,
		},
		{
			name: "non-numeric port is rejected",
			env: map[string]string{
				"MQTT_BROKER_HOST": "rmq.leaflab.example",
				"MQTT_BROKER_PORT": "mqtt",
			},
			wantErr: true,
		},
		{
			name: "non-boolean tls is rejected",
			env: map[string]string{
				"MQTT_BROKER_HOST": "rmq.leaflab.example",
				"MQTT_BROKER_TLS":  "maybe",
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := loadBrokerEndpoint(func(k string) string { return tc.env[k] })
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

const brokerEndpointTestSecret = "SECRET-CRED-broker-endpoint-7f1c"

func TestTokenAdvertisesConfiguredBrokerEndpoint(t *testing.T) {
	sg, _ := NewLocalSigner()
	srv := NewServer(fakeStore{dev: "dev1", cred: brokerEndpointTestSecret}, sg, testCfg).
		WithBrokerEndpoint(BrokerEndpoint{Host: "rmq.leaflab.example", Port: 1883, TLS: false})
	w := post(srv.Handler(), "dev1", brokerEndpointTestSecret)
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "rmq.leaflab.example", body["mqtt_host"])
	assert.EqualValues(t, 1883, body["mqtt_port"])
	assert.Equal(t, false, body["mqtt_tls"])
	assert.NotContains(t, w.Body.String(), brokerEndpointTestSecret)
}

func TestTokenOmitsBrokerEndpointWhenUnconfigured(t *testing.T) {
	sg, _ := NewLocalSigner()
	srv := NewServer(fakeStore{dev: "dev1", cred: brokerEndpointTestSecret}, sg, testCfg).
		WithBrokerEndpoint(BrokerEndpoint{})
	w := post(srv.Handler(), "dev1", brokerEndpointTestSecret)
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	for _, key := range []string{"mqtt_host", "mqtt_port", "mqtt_tls"} {
		_, present := body[key]
		assert.False(t, present, "unexpected field %q in token response", key)
	}
	assert.NotContains(t, w.Body.String(), brokerEndpointTestSecret)
}

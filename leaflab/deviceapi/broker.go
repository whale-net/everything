package main

import (
	"fmt"
	"os"
	"strconv"
)

// BrokerEndpoint is the MQTT broker a board is told to connect to. It is
// advertised from POST /v1/token so a board needs no provisioned broker
// settings; an empty Host means the endpoint is not advertised at all.
type BrokerEndpoint struct {
	Host string
	Port int
	TLS  bool
}

// loadBrokerEndpoint reads the advertised broker endpoint from the
// environment. MQTT_BROKER_HOST unset leaves the endpoint empty; when it is
// set, MQTT_BROKER_PORT defaults to 8883 and MQTT_BROKER_TLS to true.
func loadBrokerEndpoint(getenv func(string) string) (BrokerEndpoint, error) {
	host := getenv("MQTT_BROKER_HOST")
	if host == "" {
		return BrokerEndpoint{}, nil
	}
	ep := BrokerEndpoint{Host: host, Port: 8883, TLS: true}
	if raw := getenv("MQTT_BROKER_PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return BrokerEndpoint{}, fmt.Errorf("MQTT_BROKER_PORT must be an integer in 1..65535, got %q", raw)
		}
		ep.Port = port
	}
	if raw := getenv("MQTT_BROKER_TLS"); raw != "" {
		tls, err := strconv.ParseBool(raw)
		if err != nil {
			return BrokerEndpoint{}, fmt.Errorf("MQTT_BROKER_TLS must be a boolean, got %q", raw)
		}
		ep.TLS = tls
	}
	return ep, nil
}

// loadBrokerEndpointFromEnv is loadBrokerEndpoint over the process environment.
func loadBrokerEndpointFromEnv() (BrokerEndpoint, error) {
	return loadBrokerEndpoint(os.Getenv)
}

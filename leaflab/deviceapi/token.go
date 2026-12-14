package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// TokenTTL is the lifetime of an issued broker login.
const TokenTTL = 24 * time.Hour

// TokenConfig carries the broker-side OAuth2 mapping values.
type TokenConfig struct {
	Issuer           string // iss
	ResourceServerID string // aud, and scope prefix
	Vhost            string // RabbitMQ vhost the scopes apply to
}

// mintToken builds a minimal JWT for the device: scopes confine it to its
// own topics and subscription queues.
func mintToken(ctx context.Context, sg Signer, cfg TokenConfig, deviceID string, now time.Time) (string, time.Time, error) {
	exp := now.Add(TokenTTL)
	rs := cfg.ResourceServerID
	topic := cfg.Vhost + "/amq.topic/leaflab." + deviceID + ".*"
	// The MQTT plugin creates, binds and consumes this per-client queue.
	queue := cfg.Vhost + "/mqtt-subscription-" + deviceID + "qos*"
	claims := map[string]any{
		"iss": cfg.Issuer,
		"sub": deviceID,
		"aud": rs,
		"iat": now.Unix(),
		"exp": exp.Unix(),
		"scope": strings.Join([]string{
			rs + ".read:" + topic,
			rs + ".write:" + topic,
			rs + ".configure:" + queue,
			rs + ".write:" + queue,
			rs + ".read:" + queue,
		}, " "),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	tok, err := sg.Sign(ctx, payload)
	return tok, exp, err
}

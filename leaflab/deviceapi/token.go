package main

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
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
	LoginVhost       string // vhost boards connect to; "" means the broker default
}

// A board ID is spliced into broker permission patterns, so it may only hold
// characters with no meaning there. The length is the firmware's device_id limit.
var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,31}$`)

var errInvalidDeviceID = errors.New("invalid device ID")

func validDeviceID(id string) bool { return deviceIDPattern.MatchString(id) }

// mintToken builds a minimal JWT for the device: scopes confine it to its
// own topics and subscription queues.
func mintToken(ctx context.Context, sg Signer, cfg TokenConfig, deviceID string, now time.Time) (string, time.Time, error) {
	if !validDeviceID(deviceID) {
		return "", time.Time{}, errInvalidDeviceID
	}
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

// mqttUsername is the username a board logs in with. RabbitMQ's MQTT plugin
// reads a "vhost:user" prefix as the vhost to connect to.
func (c TokenConfig) mqttUsername(deviceID string) string {
	if c.LoginVhost == "" {
		return deviceID
	}
	return c.LoginVhost + ":" + deviceID
}

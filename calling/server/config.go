package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/whale-net/everything/calling/keycloak"
	"github.com/whale-net/everything/calling/ui"
)

const (
	// sessionCookieName is the browser cookie carrying htmxauth's opaque
	// database session id. Both replicas share ui_sessions, never memory.
	sessionCookieName = "calling_operator_session"

	defaultTwilioBaseURL = "https://api.twilio.com"
	defaultFakeNumber    = "+15550001234"
	defaultRingSeconds   = 30
	defaultMaxSeconds    = 600
	defaultRedirectURL   = "http://localhost:8086/auth/callback"
	defaultSessionSecret = "dev-secret-key-change-in-production"
)

// serverConfig is everything calling-server reads from the environment.
type serverConfig struct {
	Addr        string
	DatabaseURL string

	AuthMode         string
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	SessionSecret    string
	OperatorRole     string

	KeycloakNumberAttribute string

	FakeTwilio          bool
	TwilioBaseURL       string
	TwilioAccountSID    string
	TwilioAuthToken     string
	FakeWhagent         bool
	FakeTesterNumber    string
	WhagentAddr         string
	WhagentAuthMode     string
	WhagentTokenURL     string
	WhagentClientID     string
	WhagentClientSecret string

	AgentID                 string
	FromNumber              string
	CallbackBaseURL         string
	TwimlURL                string
	RingSeconds             int
	MaxSeconds              int
	DailyMaxCalls           int
	DailyMaxReservedSeconds int
}

// loadConfig reads serverConfig from the environment, refusing values that
// cannot be parsed rather than silently using a default.
func loadConfig() (serverConfig, error) {
	cfg := serverConfig{
		Addr:                getEnv("CALLING_SERVER_ADDR", ":8080"),
		DatabaseURL:         getEnv("PG_DATABASE_URL", ""),
		AuthMode:            strings.ToLower(getEnv("AUTH_MODE", "none")),
		OIDCIssuer:          getEnv("CALLING_OIDC_ISSUER", ""),
		OIDCClientID:        getEnv("CALLING_OIDC_CLIENT_ID", ""),
		OIDCClientSecret:    getEnv("CALLING_OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:     getEnv("CALLING_OIDC_REDIRECT_URI", defaultRedirectURL),
		SessionSecret:       getEnv("SECRET_KEY", defaultSessionSecret),
		OperatorRole:        getEnv("CALLING_OPERATOR_ROLE", ui.DefaultOperatorRole),
		FakeTwilio:          envBool("CALLING_FAKE_TWILIO"),
		TwilioBaseURL:       getEnv("CALLING_TWILIO_BASE_URL", defaultTwilioBaseURL),
		TwilioAccountSID:    getEnv("CALLING_TWILIO_ACCOUNT_SID", ""),
		TwilioAuthToken:     getEnv("CALLING_TWILIO_AUTH_TOKEN", ""),
		FakeWhagent:         envBool("CALLING_FAKE_WHAGENT"),
		FakeTesterNumber:    getEnv("CALLING_FAKE_TESTER_NUMBER", defaultFakeNumber),
		WhagentAddr:         getEnv("CALLING_WHAGENT_ADDR", ""),
		WhagentAuthMode:     strings.ToLower(getEnv("CALLING_WHAGENT_AUTH_MODE", "none")),
		WhagentTokenURL:     getEnv("CALLING_WHAGENT_TOKEN_URL", ""),
		WhagentClientID:     getEnv("CALLING_WHAGENT_CLIENT_ID", ""),
		WhagentClientSecret: getEnv("CALLING_WHAGENT_CLIENT_SECRET", ""),
		AgentID:             getEnv("CALLING_AGENT_ID", ""),
		FromNumber:          getEnv("CALLING_FROM_NUMBER", ""),
		CallbackBaseURL:     getEnv("CALLING_CALLBACK_BASE_URL", ""),
		TwimlURL:            getEnv("CALLING_TWIML_URL", ""),
	}

	cfg.KeycloakNumberAttribute = getEnv("CALLING_KEYCLOAK_NUMBER_ATTRIBUTE", keycloak.DefaultNumberAttribute)

	var err error
	if cfg.RingSeconds, err = envInt("CALLING_RING_SECONDS", defaultRingSeconds); err != nil {
		return serverConfig{}, err
	}
	if cfg.MaxSeconds, err = envInt("CALLING_MAX_SECONDS", defaultMaxSeconds); err != nil {
		return serverConfig{}, err
	}
	if cfg.DailyMaxCalls, err = envInt("CALLING_DAILY_MAX_CALLS", 0); err != nil {
		return serverConfig{}, err
	}
	if cfg.DailyMaxReservedSeconds, err = envInt("CALLING_DAILY_MAX_RESERVED_SECONDS", 0); err != nil {
		return serverConfig{}, err
	}
	return cfg, nil
}

// envBool reads a boolean environment variable; unset is false.
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(getEnv(key, ""))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// envInt reads an integer environment variable, or def when unset/empty.
func envInt(key string, def int) (int, error) {
	raw := strings.TrimSpace(getEnv(key, ""))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return n, nil
}

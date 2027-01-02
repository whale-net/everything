package main

import (
	"context"
	"strings"
	"testing"

	"github.com/whale-net/everything/calling/ui"
)

// clearCallingServerEnv unsets every variable loadConfig reads so a test sees
// only what it sets itself.
func clearCallingServerEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"CALLING_SERVER_ADDR", "PG_DATABASE_URL", "AUTH_MODE",
		"CALLING_OIDC_ISSUER", "CALLING_OIDC_CLIENT_ID",
		"CALLING_OIDC_CLIENT_SECRET", "CALLING_OIDC_REDIRECT_URI",
		"SECRET_KEY", "CALLING_OPERATOR_ROLE",
		"CALLING_KEYCLOAK_NUMBER_ATTRIBUTE",
		"CALLING_FAKE_TWILIO", "CALLING_TWILIO_BASE_URL",
		"CALLING_TWILIO_ACCOUNT_SID", "CALLING_TWILIO_AUTH_TOKEN",
		"CALLING_FAKE_WHAGENT", "CALLING_FAKE_TESTER_NUMBER",
		"CALLING_WHAGENT_ADDR", "CALLING_WHAGENT_AUTH_MODE",
		"CALLING_WHAGENT_TOKEN_URL", "CALLING_WHAGENT_CLIENT_ID",
		"CALLING_WHAGENT_CLIENT_SECRET",
		"CALLING_AGENT_ID", "CALLING_FROM_NUMBER",
		"CALLING_CALLBACK_BASE_URL", "CALLING_TWIML_URL",
		"CALLING_RING_SECONDS", "CALLING_MAX_SECONDS",
		"CALLING_DAILY_MAX_CALLS", "CALLING_DAILY_MAX_RESERVED_SECONDS",
	}
	for _, key := range keys {
		t.Setenv(key, "")
	}
}

func TestCallingServerLoadConfigDefaults(t *testing.T) {
	clearCallingServerEnv(t)

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q, want :8080", cfg.Addr)
	}
	if cfg.AuthMode != "none" {
		t.Errorf("AuthMode = %q, want none", cfg.AuthMode)
	}
	if cfg.OperatorRole != ui.DefaultOperatorRole {
		t.Errorf("OperatorRole = %q, want %q", cfg.OperatorRole, ui.DefaultOperatorRole)
	}
	if cfg.KeycloakNumberAttribute != "calling_phone_number" {
		t.Errorf("KeycloakNumberAttribute = %q, want calling_phone_number", cfg.KeycloakNumberAttribute)
	}
	if cfg.OIDCRedirectURL != defaultRedirectURL {
		t.Errorf("OIDCRedirectURL = %q, want %q", cfg.OIDCRedirectURL, defaultRedirectURL)
	}
	if cfg.SessionSecret != defaultSessionSecret {
		t.Errorf("SessionSecret = %q, want default", cfg.SessionSecret)
	}
	if cfg.TwilioBaseURL != defaultTwilioBaseURL {
		t.Errorf("TwilioBaseURL = %q, want %q", cfg.TwilioBaseURL, defaultTwilioBaseURL)
	}
	if cfg.FakeTwilio || cfg.FakeWhagent {
		t.Errorf("fake flags = %v/%v, want false", cfg.FakeTwilio, cfg.FakeWhagent)
	}
	if cfg.FakeTesterNumber != defaultFakeNumber {
		t.Errorf("FakeTesterNumber = %q, want %q", cfg.FakeTesterNumber, defaultFakeNumber)
	}
	if cfg.RingSeconds != defaultRingSeconds || cfg.MaxSeconds != defaultMaxSeconds {
		t.Errorf("timing = %d/%d, want %d/%d", cfg.RingSeconds, cfg.MaxSeconds, defaultRingSeconds, defaultMaxSeconds)
	}
	if cfg.DailyMaxCalls != 0 || cfg.DailyMaxReservedSeconds != 0 {
		t.Errorf("daily limits = %d/%d, want 0/0", cfg.DailyMaxCalls, cfg.DailyMaxReservedSeconds)
	}
}

func TestCallingServerLoadConfigLocalFakeStack(t *testing.T) {
	clearCallingServerEnv(t)
	t.Setenv("PG_DATABASE_URL", "postgres://postgres:password@localhost:5432/calling")
	t.Setenv("AUTH_MODE", "NONE")
	t.Setenv("SECRET_KEY", "dev-secret-key")
	t.Setenv("CALLING_OIDC_ISSUER", "dev-issuer")
	t.Setenv("CALLING_OPERATOR_ROLE", "calling-operator")
	t.Setenv("CALLING_KEYCLOAK_NUMBER_ATTRIBUTE", "test-phone-attribute")
	t.Setenv("CALLING_FAKE_TWILIO", "true")
	t.Setenv("CALLING_FAKE_WHAGENT", "true")
	t.Setenv("CALLING_FAKE_TESTER_NUMBER", "+447700900123")
	t.Setenv("CALLING_AGENT_ID", "calling-test-agent")
	t.Setenv("CALLING_FROM_NUMBER", "+15550001111")
	t.Setenv("CALLING_CALLBACK_BASE_URL", "http://localhost:8086")
	t.Setenv("CALLING_TWIML_URL", "http://localhost:8086/twiml")
	t.Setenv("CALLING_RING_SECONDS", "20")
	t.Setenv("CALLING_MAX_SECONDS", "300")
	t.Setenv("CALLING_DAILY_MAX_CALLS", "20")
	t.Setenv("CALLING_DAILY_MAX_RESERVED_SECONDS", "12600")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.DatabaseURL == "" || cfg.OIDCIssuer != "dev-issuer" || cfg.OperatorRole != "calling-operator" {
		t.Errorf("sign-in config = %+v", cfg)
	}
	if cfg.AuthMode != "none" {
		t.Errorf("AuthMode = %q, want none", cfg.AuthMode)
	}
	if cfg.KeycloakNumberAttribute != "test-phone-attribute" {
		t.Errorf("KeycloakNumberAttribute = %q, want test-phone-attribute", cfg.KeycloakNumberAttribute)
	}
	if !cfg.FakeTwilio || !cfg.FakeWhagent {
		t.Errorf("fake flags = %v/%v, want true", cfg.FakeTwilio, cfg.FakeWhagent)
	}
	if cfg.FakeTesterNumber != "+447700900123" || cfg.AgentID != "calling-test-agent" {
		t.Errorf("fake/dial config = %q/%q", cfg.FakeTesterNumber, cfg.AgentID)
	}
	if cfg.RingSeconds != 20 || cfg.MaxSeconds != 300 || cfg.DailyMaxCalls != 20 || cfg.DailyMaxReservedSeconds != 12600 {
		t.Errorf("limits = ring %d max %d calls %d reserved %d",
			cfg.RingSeconds, cfg.MaxSeconds, cfg.DailyMaxCalls, cfg.DailyMaxReservedSeconds)
	}
}

func TestCallingServerLoadConfigRejectsNonInteger(t *testing.T) {
	clearCallingServerEnv(t)
	t.Setenv("CALLING_RING_SECONDS", "thirty")

	_, err := loadConfig()
	if err == nil {
		t.Fatal("loadConfig accepted a non-integer ring time")
	}
	if !strings.Contains(err.Error(), "CALLING_RING_SECONDS") {
		t.Errorf("error = %v, want it to name CALLING_RING_SECONDS", err)
	}
}

func TestCallingServerBuildAppRejectsUnsafeConfig(t *testing.T) {
	cases := []struct {
		name    string
		cfg     serverConfig
		wantErr string
	}{
		{
			name:    "unknown auth mode",
			cfg:     serverConfig{AuthMode: "bogus", DatabaseURL: "postgres://example"},
			wantErr: "AUTH_MODE",
		},
		{
			name:    "missing database URL",
			cfg:     serverConfig{AuthMode: "oidc"},
			wantErr: "PG_DATABASE_URL",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildServerApp(context.Background(), tc.cfg)
			if err == nil {
				t.Fatal("buildServerApp succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want it to mention %s", err, tc.wantErr)
			}
		})
	}
}

package setuphelp

import (
	"testing"
)

func clearSetupHelpEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvEnabled,
		EnvWhagentAddress,
		EnvAgentID,
		EnvClientID,
		EnvClientSecret,
		EnvTokenURL,
		EnvDailyMessageLimit,
	} {
		t.Setenv(name, "")
	}
}

func TestSetupHelpConfigDefaultsOffAndFiniteLimit(t *testing.T) {
	clearSetupHelpEnv(t)

	cfg := ConfigFromEnv()
	if cfg.Enabled {
		t.Fatalf("Enabled = true, want false by default")
	}
	if cfg.DailyMessageLimit != DefaultDailyMessageLimit {
		t.Fatalf("DailyMessageLimit = %d, want %d", cfg.DailyMessageLimit, DefaultDailyMessageLimit)
	}
}

func TestSetupHelpConfigLimitNeverUnbounded(t *testing.T) {
	for _, raw := range []string{"", "not-a-number", "0", "-4", "  "} {
		t.Run("limit="+raw, func(t *testing.T) {
			clearSetupHelpEnv(t)
			t.Setenv(EnvDailyMessageLimit, raw)

			if got := ConfigFromEnv().DailyMessageLimit; got != DefaultDailyMessageLimit {
				t.Fatalf("DailyMessageLimit(%q) = %d, want %d", raw, got, DefaultDailyMessageLimit)
			}
		})
	}

	clearSetupHelpEnv(t)
	t.Setenv(EnvDailyMessageLimit, "37")
	if got := ConfigFromEnv().DailyMessageLimit; got != 37 {
		t.Fatalf("DailyMessageLimit = %d, want 37", got)
	}
}

func TestSetupHelpConfigEnabledParsing(t *testing.T) {
	for _, raw := range []string{"1", "true", "TRUE", "yes", "on", " On "} {
		t.Run("on/"+raw, func(t *testing.T) {
			clearSetupHelpEnv(t)
			t.Setenv(EnvEnabled, raw)
			if !ConfigFromEnv().Enabled {
				t.Fatalf("Enabled(%q) = false, want true", raw)
			}
		})
	}
	for _, raw := range []string{"", "0", "false", "no", "off", "garbage"} {
		t.Run("off/"+raw, func(t *testing.T) {
			clearSetupHelpEnv(t)
			t.Setenv(EnvEnabled, raw)
			if ConfigFromEnv().Enabled {
				t.Fatalf("Enabled(%q) = true, want false", raw)
			}
		})
	}
}

func TestSetupHelpConfigReadsWhagentFields(t *testing.T) {
	clearSetupHelpEnv(t)
	t.Setenv(EnvEnabled, "true")
	t.Setenv(EnvWhagentAddress, " whagent-net-api:9090 ")
	t.Setenv(EnvAgentID, " leaflab-setup-help ")
	t.Setenv(EnvClientID, "leaflab-ui")
	t.Setenv(EnvClientSecret, "client-secret")
	t.Setenv(EnvTokenURL, "https://keycloak/token")

	cfg := ConfigFromEnv()
	if !cfg.Enabled {
		t.Fatalf("Enabled = false, want true")
	}
	if cfg.WhagentAddress != "whagent-net-api:9090" {
		t.Fatalf("WhagentAddress = %q", cfg.WhagentAddress)
	}
	if cfg.AgentID != "leaflab-setup-help" {
		t.Fatalf("AgentID = %q", cfg.AgentID)
	}
	if cfg.ClientID != "leaflab-ui" || cfg.ClientSecret != "client-secret" ||
		cfg.TokenURL != "https://keycloak/token" {
		t.Fatalf("client credentials fields not read from env")
	}
}

package server

import (
	"strings"
	"testing"
)

// queueMCPFullEnv is a complete, valid set of settings for LoadConfig.
var queueMCPFullEnv = map[string]string{
	"FCM_MCP_AUDIENCE":         "http://friendly-computing-machine-queue-mcp-dev-service.ns.svc.cluster.local:8000/",
	"FCM_MCP_WHAGENT_JWKS_URL": "http://whagent-net-api.ns.svc.cluster.local:8090/.well-known/jwks.json",
	"FCM_MCP_WHAGENT_ISSUER":   "whagent-net",
	"FCM_MCP_LINK_HELP":        "Link your Slack account from the web page.",
	"FCM_QUEUE_API_URL":        "http://friendly-computing-machine-web-dev-service.ns.svc.cluster.local:8000",
	"FCM_QUEUE_API_TOKEN":      "queue-token-value",
}

func queueMCPLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadConfigReadsEverySettingAndDefaultsPort(t *testing.T) {
	cfg, err := LoadConfig(queueMCPLookup(queueMCPFullEnv))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Port != "8000" {
		t.Errorf("Port = %q, want default 8000", cfg.Port)
	}
	if cfg.Audience != queueMCPFullEnv["FCM_MCP_AUDIENCE"] {
		t.Errorf("Audience = %q, want it verbatim (trailing slash kept)", cfg.Audience)
	}
	if cfg.WhagentIssuer != "whagent-net" || cfg.QueueAPIToken != "queue-token-value" {
		t.Errorf("issuer/token not read: %+v", cfg)
	}
}

func TestLoadConfigHonoursPortOverride(t *testing.T) {
	env := map[string]string{"FCM_MCP_PORT": "9123"}
	for k, v := range queueMCPFullEnv {
		env[k] = v
	}
	cfg, err := LoadConfig(queueMCPLookup(env))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Port != "9123" {
		t.Errorf("Port = %q, want 9123", cfg.Port)
	}
}

// Each required setting, absent or empty, is refused and named in the error.
func TestLoadConfigNamesEachMissingSetting(t *testing.T) {
	required := []string{
		"FCM_MCP_AUDIENCE",
		"FCM_MCP_WHAGENT_JWKS_URL",
		"FCM_MCP_WHAGENT_ISSUER",
		"FCM_MCP_LINK_HELP",
		"FCM_QUEUE_API_URL",
		"FCM_QUEUE_API_TOKEN",
	}
	for _, key := range required {
		t.Run("absent "+key, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range queueMCPFullEnv {
				if k != key {
					env[k] = v
				}
			}
			_, err := LoadConfig(queueMCPLookup(env))
			if err == nil {
				t.Fatalf("LoadConfig without %s: want error", key)
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("error %q does not name %s", err, key)
			}
		})
		t.Run("empty "+key, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range queueMCPFullEnv {
				env[k] = v
			}
			env[key] = ""
			_, err := LoadConfig(queueMCPLookup(env))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("LoadConfig with empty %s: error %v, want it named", key, err)
			}
		})
	}
}

func TestLoadConfigNamesAllMissingSettingsAtOnce(t *testing.T) {
	_, err := LoadConfig(queueMCPLookup(map[string]string{}))
	if err == nil {
		t.Fatal("LoadConfig with nothing set: want error")
	}
	for _, key := range []string{"FCM_MCP_AUDIENCE", "FCM_QUEUE_API_TOKEN", "FCM_MCP_WHAGENT_ISSUER"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error %q does not name %s", err, key)
		}
	}
}

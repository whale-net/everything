package conformance

import (
	"encoding/json"
	"strings"
	"testing"
)

// Streamable-HTTP MCP entries the plugin wires, keyed by server name. Hosts
// follow the repo's dev-mcp.<domain>.whalenet.dev / mcp.<domain>.whalenet.app
// convention.
var wantMCPURLs = map[string]string{
	"app-registry-mcp-dev":  "https://dev-mcp.app-registry.whalenet.dev",
	"app-registry-mcp-prod": "https://mcp.app-registry.whalenet.app",
}

// Each entry's OAuth client is the per-environment Keycloak client named after
// the server entry (app-registry-mcp-<env>); dev and prod share one realm.
const (
	mcpOAuthClientIDPattern = "app-registry-mcp-<env>"
	mcpOAuthCallbackPort    = 8766
)

type mcpServerEntry struct {
	Type      string            `json:"type"`
	URL       string            `json:"url"`
	ServerURL string            `json:"serverUrl"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	OAuth     *struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		CallbackPort int    `json:"callbackPort"`
	} `json:"oauth"`
}

func mustParseMCPConfig(t *testing.T, rel string) map[string]mcpServerEntry {
	t.Helper()
	var cfg struct {
		MCPServers map[string]mcpServerEntry `json:"mcpServers"`
	}
	dec := json.NewDecoder(strings.NewReader(mustReadFile(t, rel)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("%s is not a valid MCP config: %v", rel, err)
	}
	if len(cfg.MCPServers) == 0 {
		t.Fatalf("%s has no mcpServers", rel)
	}
	return cfg.MCPServers
}

// TestPluginMCPConfig_ClaudeCode checks .mcp.json's streamable-HTTP entries:
// URL, http transport, and the public PKCE client DEPLOY.md documents.
func TestPluginMCPConfig_ClaudeCode(t *testing.T) {
	servers := mustParseMCPConfig(t, ".mcp.json")
	for name, want := range wantMCPURLs {
		e, ok := servers[name]
		if !ok {
			t.Errorf(".mcp.json: missing server %q", name)
			continue
		}
		if e.Type != "http" {
			t.Errorf(".mcp.json %s: type = %q, want \"http\"", name, e.Type)
		}
		if e.URL != want {
			t.Errorf(".mcp.json %s: url = %q, want %q", name, e.URL, want)
		}
		if e.OAuth == nil {
			t.Errorf(".mcp.json %s: missing oauth block", name)
			continue
		}
		if e.OAuth.ClientID != name {
			t.Errorf(".mcp.json %s: oauth.clientId = %q, want %q", name, e.OAuth.ClientID, name)
		}
		if e.OAuth.CallbackPort != mcpOAuthCallbackPort {
			t.Errorf(".mcp.json %s: oauth.callbackPort = %d, want %d", name, e.OAuth.CallbackPort, mcpOAuthCallbackPort)
		}
		if e.OAuth.ClientSecret != "" {
			t.Errorf(".mcp.json %s: oauth.clientSecret must not be committed (public PKCE client)", name)
		}
	}
}

// TestPluginMCPConfig_AGY checks mcp_config.json carries the same servers as
// .mcp.json, with serverUrl matching for the HTTP entries.
func TestPluginMCPConfig_AGY(t *testing.T) {
	agy := mustParseMCPConfig(t, "mcp_config.json")
	cc := mustParseMCPConfig(t, ".mcp.json")
	for name := range cc {
		if _, ok := agy[name]; !ok {
			t.Errorf("mcp_config.json: missing server %q present in .mcp.json", name)
		}
	}
	for name := range agy {
		if _, ok := cc[name]; !ok {
			t.Errorf(".mcp.json: missing server %q present in mcp_config.json", name)
		}
	}
	for name, want := range wantMCPURLs {
		if got := agy[name].ServerURL; got != want {
			t.Errorf("mcp_config.json %s: serverUrl = %q, want %q", name, got, want)
		}
	}
}

// TestPluginMCPConfig_NoCommittedSecrets requires non-local database URIs to
// come from environment references, never literal credentials.
func TestPluginMCPConfig_NoCommittedSecrets(t *testing.T) {
	for _, rel := range []string{".mcp.json", "mcp_config.json"} {
		for name, e := range mustParseMCPConfig(t, rel) {
			for k, v := range e.Env {
				if strings.HasPrefix(v, "${") || strings.Contains(v, "@localhost:") {
					continue
				}
				t.Errorf("%s %s: env %s is a literal value; use a ${VAR} reference", rel, name, k)
			}
		}
	}
}

// TestPluginMCPConfig_MatchesDeployDoc ties the pinned OAuth client and
// callback port to the Keycloak setup in DEPLOY.md.
func TestPluginMCPConfig_MatchesDeployDoc(t *testing.T) {
	deploy := mustReadFile(t, "DEPLOY.md")
	for _, s := range []string{
		"Client ID `" + mcpOAuthClientIDPattern + "`",
		"http://localhost:8766/callback",
	} {
		if !strings.Contains(deploy, s) {
			t.Errorf("DEPLOY.md does not mention %q; keep it in sync with .mcp.json's oauth block", s)
		}
	}
}

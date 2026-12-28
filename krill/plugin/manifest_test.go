package plugin_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	prodBase = "https://mcp.krill.whalenet.app"
	// envBase is prodBase unless KRILL_MCP_URL names another server.
	envBase = "${KRILL_MCP_URL:-" + prodBase + "}"
)

// manifestServers returns each connection's URL from a .mcp.json (url) or an
// mcp_config.json (serverUrl). A connection with anything else, such as a
// header carrying a credential, fails the test.
func manifestServers(t *testing.T, rel string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(repoFile(t, rel))
	require.NoError(t, err)
	var manifest struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(raw, &manifest))

	urls := map[string]string{}
	for name, server := range manifest.Servers {
		key := "serverUrl"
		if filepath.Base(rel) == ".mcp.json" {
			key = "url"
			assert.Equal(t, "http", server["type"], "%s: %s", rel, name)
			delete(server, "type")
		}
		url, _ := server[key].(string)
		require.NotEmpty(t, url, "%s: %s has no %s", rel, name, key)
		delete(server, key)
		assert.Empty(t, server, "%s: %s must carry only its address", rel, name)
		urls[name] = url
	}
	return urls
}

// Claude Code expands a variable with a default in a plugin's server URL.
// Antigravity does not, so its manifest names prod.
func TestManifests_OneConnectionAndOneVariable(t *testing.T) {
	for dir, path := range map[string]string{
		"user": "/mcp",
	} {
		assert.Equal(t, map[string]string{"krill": envBase + path}, manifestServers(t, "krill/plugin/"+dir+"/.mcp.json"))
		assert.Equal(t, map[string]string{"krill": prodBase + path}, manifestServers(t, "krill/plugin/"+dir+"/mcp_config.json"))
	}
}

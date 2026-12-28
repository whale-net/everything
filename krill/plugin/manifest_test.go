package plugin_test

import (
	"encoding/json"
	"io/fs"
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
		"user":     "/mcp",
		"readonly": "/mcp?mode=readonly",
	} {
		assert.Equal(t, map[string]string{"krill": envBase + path}, manifestServers(t, "krill/plugin/"+dir+"/.mcp.json"))
		assert.Equal(t, map[string]string{"krill": prodBase + path}, manifestServers(t, "krill/plugin/"+dir+"/mcp_config.json"))
	}
}

func TestReadonlyPlugin_IsOnlyManifestsAndOffersNoWrite(t *testing.T) {
	root := filepath.Join(pluginRoot(t), "readonly")
	var files []string
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, rel)
		}
		return err
	}))
	assert.ElementsMatch(t, []string{".claude-plugin/plugin.json", ".mcp.json", "mcp_config.json", "plugin.json"}, files)

	offered := servedTools(t, "mode=readonly")
	assert.Contains(t, offered, "get_product_slice")
	assert.NotContains(t, offered, "init_session", "nothing it offers needs a krill session")
	assert.NotContains(t, offered, "create_task")
}

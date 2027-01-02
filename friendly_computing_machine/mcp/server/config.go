package server

import (
	"fmt"
	"strings"
)

// Config holds the queue MCP server's settings, read from the environment.
type Config struct {
	Port           string
	Audience       string
	WhagentJWKSURL string
	WhagentIssuer  string
	LinkHelp       string
	QueueAPIURL    string
	QueueAPIToken  string
}

// LoadConfig reads every setting via lookup and names each required one that is missing.
func LoadConfig(lookup func(string) (string, bool)) (Config, error) {
	var missing []string
	required := func(key string) string {
		v, ok := lookup(key)
		if !ok || v == "" {
			missing = append(missing, key)
		}
		return v
	}
	cfg := Config{
		Audience:       required("FCM_MCP_AUDIENCE"),
		WhagentJWKSURL: required("FCM_MCP_WHAGENT_JWKS_URL"),
		WhagentIssuer:  required("FCM_MCP_WHAGENT_ISSUER"),
		LinkHelp:       required("FCM_MCP_LINK_HELP"),
		QueueAPIURL:    required("FCM_QUEUE_API_URL"),
		QueueAPIToken:  required("FCM_QUEUE_API_TOKEN"),
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required settings: %s", strings.Join(missing, ", "))
	}
	cfg.Port = "8000"
	if v, ok := lookup("FCM_MCP_PORT"); ok && v != "" {
		cfg.Port = v
	}
	return cfg, nil
}

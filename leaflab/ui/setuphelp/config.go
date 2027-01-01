// Package setuphelp is leaflab-ui's setup help backend: it delegates each
// turn to whagent-net's SessionService as leaflab-ui's own service account on
// behalf of the signed-in user, persists each user's whagent session id and
// next turn number, and enforces the shared daily message limit.
package setuphelp

import (
	"os"
	"strconv"
	"strings"
)

// Environment variables read by ConfigFromEnv; documented in
// leaflab/ui/ENV.md.
const (
	EnvEnabled           = "LEAFLAB_SETUP_HELP_ENABLED"
	EnvWhagentAddress    = "LEAFLAB_SETUP_HELP_WHAGENT_ADDRESS"
	EnvAgentID           = "LEAFLAB_SETUP_HELP_AGENT_ID"
	EnvClientID          = "LEAFLAB_SETUP_HELP_CLIENT_ID"
	EnvClientSecret      = "LEAFLAB_SETUP_HELP_CLIENT_SECRET"
	EnvTokenURL          = "LEAFLAB_SETUP_HELP_TOKEN_URL"
	EnvDailyMessageLimit = "LEAFLAB_SETUP_HELP_DAILY_MESSAGE_LIMIT"
)

// DefaultDailyMessageLimit caps setup help messages per day across all users
// when LEAFLAB_SETUP_HELP_DAILY_MESSAGE_LIMIT is unset or not a positive
// integer, so the limit is always finite.
const DefaultDailyMessageLimit = 200

// Config holds the setup help backend configuration.
type Config struct {
	// Enabled is the feature switch. Off means no whagent-net call and no new
	// turn. Must stay off in any real deployment until whagent-net enforces
	// the transcript read restriction (147a868c).
	Enabled bool
	// WhagentAddress is whagent-net api's gRPC address.
	WhagentAddress string
	// AgentID is the whagent agent definition id (leaflab-setup-help).
	AgentID string
	// ClientID, ClientSecret and TokenURL are leaflab-ui's own Keycloak
	// service account for the client-credentials grant to whagent-net.
	ClientID     string
	ClientSecret string
	TokenURL     string
	// DailyMessageLimit is the shared daily message cap; always > 0.
	DailyMessageLimit int
}

// ConfigFromEnv loads Config from the process environment, applying
// DefaultDailyMessageLimit when the limit variable is unset or invalid.
func ConfigFromEnv() Config {
	limit, err := strconv.Atoi(strings.TrimSpace(os.Getenv(EnvDailyMessageLimit)))
	if err != nil || limit <= 0 {
		limit = DefaultDailyMessageLimit
	}
	return Config{
		Enabled:           parseBool(os.Getenv(EnvEnabled)),
		WhagentAddress:    strings.TrimSpace(os.Getenv(EnvWhagentAddress)),
		AgentID:           strings.TrimSpace(os.Getenv(EnvAgentID)),
		ClientID:          os.Getenv(EnvClientID),
		ClientSecret:      os.Getenv(EnvClientSecret),
		TokenURL:          os.Getenv(EnvTokenURL),
		DailyMessageLimit: limit,
	}
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

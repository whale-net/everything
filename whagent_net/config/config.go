// Package config documents whagent-net's agent-definition row shape
// (issue #2121, LB5/NFR6; ARCHITECTURE.md "Domain-owned MCP servers and
// the tool contract"): agents.yaml (embedded below, so the binary carries
// its own copy rather than reading a mounted path at runtime -- mirrors
// firmware/sensor/catalog's chips.yaml precedent) plus the Go shape Load
// decodes it into. whagent_net/migrate registers Load's result on each
// deploy, creating only agents that never existed; whagent_net/api/main.go
// also uses it for RequiredRoles/DevRoles below.
//
// Load and Validate check the config's shape only, no I/O: the
// model-catalogue check (an unserved model, checked against
// llm.Catalog.Supports, a network call) is deliberately not done here --
// there is currently no caller that performs it.
package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed agents.yaml
var agentsYAML []byte

// ToolsNone is the `tools` value an agent sets to declare it intentionally
// has no tool_set (a base-prompt-only agent, e.g. the Shitposter writer and reflector).
// An agent with an empty tool_set and no declaration is still rejected.
const ToolsNone = "none"

// ToolServerRefConfig is agents.yaml's tool_set entry shape -- decodes
// 1:1 into whagent_net/session.ToolServerRef.
type ToolServerRefConfig struct {
	ServerURL    string   `yaml:"server_url"`
	AllowedTools []string `yaml:"allowed_tools"`
}

// ProviderPreferencesConfig is a model_definitions entry's `provider`
// block -- decodes 1:1 into whagent_net/session.ProviderPreferences
// (OpenRouter's own provider-routing object shape,
// https://openrouter.ai/docs/features/provider-routing).
type ProviderPreferencesConfig struct {
	Only              []string `yaml:"only"`
	Ignore            []string `yaml:"ignore"`
	Order             []string `yaml:"order"`
	Quantizations     []string `yaml:"quantizations"`
	Sort              string   `yaml:"sort"`
	AllowFallbacks    *bool    `yaml:"allow_fallbacks"`
	RequireParameters *bool    `yaml:"require_parameters"`
	DataCollection    string   `yaml:"data_collection"`
}

// ModelDefinitionConfig is agents.yaml's top-level model_definitions entry
// shape -- decodes into whagent_net/session.ModelDefinition minus
// ID/CreatedAt, which the database assigns. A named, reusable
// model + provider-routing bundle an AgentDefinitionConfig can reference
// by name (AgentDefinitionConfig.ModelDefinition) instead of naming a
// model directly, so more than one agent can share identical routing
// preferences without repeating them.
type ModelDefinitionConfig struct {
	Name     string                    `yaml:"name"`
	Model    string                    `yaml:"model"`
	Provider ProviderPreferencesConfig `yaml:"provider"`
}

// maxCostUSDCeiling mirrors session.MaxCostUSDCeiling; config does not import session.
const maxCostUSDCeiling = 10.0

// maxWebSearchMaxSearches mirrors session.MaxWebSearchMaxSearches.
const maxWebSearchMaxSearches = 5

// AgentDefinitionConfig is agents.yaml's per-agent entry shape -- decodes
// into whagent_net/session.AgentDefinition minus the id and timestamps the
// database assigns.
//
// Scope is optional: the one grant-scope this agent definition belongs
// to, when set. Every tool_set entry below is understood to belong to
// that same scope, by construction -- ToolServerRefConfig carries no
// scope field of its own, and there is no "spans more than one scope"
// rule to enforce, because there is only ever one Scope per definition to
// begin with. Scope is the sole input whagent_net/grantkey.ForScope may
// derive a delegated-grant key from (FR4). Left unset, the agent
// definition carries no delegated-grant scoping at all -- it still runs
// with whatever ToolSet is configured below, just without a cross-domain
// grant key derived or checked.
//
// Exactly one of Model and ModelDefinition is set (Validate enforces
// this): Model names an OpenRouter model id directly, with OpenRouter's
// default full-pool routing; ModelDefinition instead names a
// model_definitions entry above by its Name, and is preferred when set --
// the effective model and provider-routing preferences come from that
// entry, not from Model (which stays empty in that case).
type AgentDefinitionConfig struct {
	AgentID         string                `yaml:"agent_id"`
	Scope           *string               `yaml:"scope,omitempty"`
	Model           string                `yaml:"model"`
	ModelDefinition string                `yaml:"model_definition"`
	ToolSet         []ToolServerRefConfig `yaml:"tool_set"`
	MaxTurns        int                   `yaml:"max_turns"`
	MaxCostUSD      float64               `yaml:"max_cost_usd"`
	// IdleTimeout is a Go duration string (e.g. "24h") decoding into
	// session.AgentDefinition.IdleTimeoutSeconds. Empty means the platform
	// default applies; Validate rejects unparseable, zero, or negative values.
	IdleTimeout string `yaml:"idle_timeout,omitempty"`
	// Tools is the explicit no-tools declaration: "none" means the agent
	// has no tool_set and Validate accepts that; empty means tool_set must
	// be non-empty. Any other value, or "none" alongside a tool_set, fails.
	Tools string `yaml:"tools,omitempty"`
	// MaxToolIterations bounds the inner tool-call loop's model calls within
	// a single turn (worker/caps.go's defaultMaxToolIterations applies when
	// left at the zero value) -- same level as MaxTurns/MaxCostUSD above.
	MaxToolIterations int    `yaml:"max_tool_iterations"`
	RequiredRole      string `yaml:"required_role"`
	// ToolLoadingMode decodes 1:1 into
	// whagent_net/session.AgentDefinition.ToolLoadingMode (FR1): "" or
	// "bulk" means the session loads its full ToolSet up front (the
	// only behavior before M4); "search" is the FR3/FR4 opt-in to
	// search-based tool discovery. Validate rejects any other value.
	ToolLoadingMode string `yaml:"tool_loading_mode"`
	// ToolResultOffloadMode decodes 1:1 into
	// whagent_net/session.AgentDefinition.ToolResultOffloadMode (LB5): "" or
	// "threshold" offloads results above WHAGENT_TOOL_RESULT_OFFLOAD_BYTES,
	// "off" keeps all results inline, and "always" offloads every result to S3.
	ToolResultOffloadMode string `yaml:"tool_result_offload_mode,omitempty"`
	// SystemPrompt decodes 1:1 into
	// whagent_net/session.AgentDefinition.SystemPrompt (migration 015):
	// optional system-role instruction text for a session using this
	// definition. Left empty, the definition carries no system prompt at
	// all -- the historical, still-default behavior. Prepended to every
	// model call as a RoleSystem message when set (worker/activities.go
	// CallModel).
	SystemPrompt string `yaml:"system_prompt,omitempty"`
	// WebSearch lets the agent's answers draw on the web; off when unset.
	// It needs no tool_set.
	WebSearch bool `yaml:"web_search,omitempty"`
	// WebSearchMaxSearches is 1..5; unset means 1.
	WebSearchMaxSearches *int `yaml:"web_search_max_searches,omitempty"`
	// CodeExecution enables the built-in sandboxed run_python tool; on when unset (set false to opt out).
	CodeExecution *bool `yaml:"code_execution,omitempty"`
	// PrivateSessions restricts reading this agent's sessions to their user
	// and the delegating client; false when unset.
	PrivateSessions bool `yaml:"private_sessions,omitempty"`
}

// document is agents.yaml's top-level shape.
type document struct {
	ModelDefinitions []ModelDefinitionConfig `yaml:"model_definitions"`
	Agents           []AgentDefinitionConfig `yaml:"agents"`
}

// Load parses the embedded agents.yaml and validates every entry (see
// Validate) before returning -- a malformed config file fails Load
// itself, before whagent_net/api/main.go's config.Load call (the sole
// production caller today) can derive DevRoles from it.
func Load() ([]ModelDefinitionConfig, []AgentDefinitionConfig, error) {
	return Parse(agentsYAML)
}

// Parse decodes and validates agents.yaml-shaped data. Unknown keys are
// rejected (a stale `version:` included) rather than silently ignored.
func Parse(data []byte) ([]ModelDefinitionConfig, []AgentDefinitionConfig, error) {
	var doc document
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("config: parse agents.yaml: %w", err)
	}
	if err := Validate(doc.ModelDefinitions, doc.Agents); err != nil {
		return nil, nil, fmt.Errorf("config: agents.yaml: %w", err)
	}
	return doc.ModelDefinitions, doc.Agents, nil
}

// RequiredRoles returns the deduplicated, non-empty RequiredRole values
// across agents, in stable (first-seen) order. whagent_net/api/main.go
// uses this to derive grpcauth.ServerConfig.DevRoles from the seeded
// agent definitions instead of hand-listing service roles (issue #2154,
// FR9) -- so a new agent definition with a new required_role stays
// coverable under GRPC_AUTH_MODE=none without a main.go change. Pure, no
// I/O, same shape as Validate.
func RequiredRoles(agents []AgentDefinitionConfig) []string {
	seen := make(map[string]struct{}, len(agents))
	roles := make([]string, 0, len(agents))
	for _, a := range agents {
		if a.RequiredRole == "" {
			continue
		}
		if _, dup := seen[a.RequiredRole]; dup {
			continue
		}
		seen[a.RequiredRole] = struct{}{}
		roles = append(roles, a.RequiredRole)
	}
	return roles
}

// ValidateIdleTimeout checks a Go duration string the way session.ParseIdleTimeout
// does (positive, whole seconds, fits the stored INT column); config does not
// import session, so the rule is repeated here. field names the input in errors.
func ValidateIdleTimeout(field, raw string) error {
	d, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("%s must be a Go duration string such as \"24h\": got %q", field, raw)
	}
	if d <= 0 {
		return fmt.Errorf("%s must be > 0: got %q", field, raw)
	}
	if d%time.Second != 0 {
		return fmt.Errorf("%s must be a whole number of seconds: got %q", field, raw)
	}
	if d/time.Second > math.MaxInt32 {
		return fmt.Errorf("%s is too large: got %q", field, raw)
	}
	return nil
}

// Validate checks the shape-only rules Load can enforce without I/O: a
// missing agent_id, a missing/ambiguous model reference, a malformed
// model_definitions entry, or a tool_set entry with an empty server_url.
// The model-catalogue check (a model the configured OpenRouter provider
// does not serve) is deliberately not here -- see this package's doc
// comment.
func Validate(modelDefs []ModelDefinitionConfig, agents []AgentDefinitionConfig) error {
	modelDefNames := make(map[string]struct{}, len(modelDefs))
	for i, md := range modelDefs {
		if md.Name == "" {
			return fmt.Errorf("model_definitions[%d]: name is required", i)
		}
		if _, dup := modelDefNames[md.Name]; dup {
			return fmt.Errorf("model_definitions[%d]: duplicate name %q", i, md.Name)
		}
		modelDefNames[md.Name] = struct{}{}
		if md.Model == "" {
			return fmt.Errorf("model_definitions[%d] %q: model is required", i, md.Name)
		}
	}

	seen := make(map[string]struct{}, len(agents))
	for i, a := range agents {
		if a.AgentID == "" {
			return fmt.Errorf("agents[%d]: agent_id is required", i)
		}
		if _, dup := seen[a.AgentID]; dup {
			return fmt.Errorf("agents[%d]: duplicate agent_id %q", i, a.AgentID)
		}
		seen[a.AgentID] = struct{}{}

		// Scope is optional, but when present it must not be blank --
		// it is the sole input whagent_net/grantkey.ForScope may derive
		// a delegated-grant key from, so a set-but-empty scope must fail
		// here, as a config error, rather than surface later as a
		// seeded row with no usable grant key.
		if a.Scope != nil && *a.Scope == "" {
			return fmt.Errorf("agent %q: scope, if set, must not be empty", a.AgentID)
		}

		// Exactly one of model / model_definition -- see
		// AgentDefinitionConfig's doc comment.
		switch {
		case a.Model == "" && a.ModelDefinition == "":
			return fmt.Errorf("agent %q: exactly one of model or model_definition is required", a.AgentID)
		case a.Model != "" && a.ModelDefinition != "":
			return fmt.Errorf("agent %q: model and model_definition are mutually exclusive", a.AgentID)
		case a.ModelDefinition != "":
			if _, ok := modelDefNames[a.ModelDefinition]; !ok {
				return fmt.Errorf("agent %q: model_definition %q is not defined in model_definitions", a.AgentID, a.ModelDefinition)
			}
		}

		switch a.Tools {
		case "":
			if len(a.ToolSet) == 0 {
				return fmt.Errorf("agent %q: tool_set must have at least one entry (or declare tools: none)", a.AgentID)
			}
		case ToolsNone:
			if len(a.ToolSet) > 0 {
				return fmt.Errorf("agent %q: tools: none conflicts with a non-empty tool_set", a.AgentID)
			}
		default:
			return fmt.Errorf("agent %q: tools %q must be %q or unset", a.AgentID, a.Tools, ToolsNone)
		}
		for j, ref := range a.ToolSet {
			if ref.ServerURL == "" {
				return fmt.Errorf("agent %q: tool_set[%d]: server_url is required", a.AgentID, j)
			}
		}

		switch a.ToolLoadingMode {
		case "", "bulk", "search":
		default:
			return fmt.Errorf("agent %q: tool_loading_mode %q must be \"bulk\" or \"search\"", a.AgentID, a.ToolLoadingMode)
		}

		switch a.ToolResultOffloadMode {
		case "", "off", "threshold", "always":
		default:
			return fmt.Errorf("agent %q: tool_result_offload_mode %q must be \"off\", \"threshold\", or \"always\"", a.AgentID, a.ToolResultOffloadMode)
		}

		// 0 means unset (the platform default applies); a negative cap is never valid.
		if a.MaxTurns < 0 {
			return fmt.Errorf("agent %q: max_turns must be >= 1 (or unset): got %d", a.AgentID, a.MaxTurns)
		}
		// Same unset-or-positive rule; the platform ceiling caps the definition value.
		if a.MaxCostUSD < 0 || a.MaxCostUSD > maxCostUSDCeiling {
			return fmt.Errorf("agent %q: max_cost_usd must be > 0 (or unset) and <= %g: got %g (ceiling %g)", a.AgentID, maxCostUSDCeiling, a.MaxCostUSD, maxCostUSDCeiling)
		}
		if n := a.WebSearchMaxSearches; n != nil && (*n < 1 || *n > maxWebSearchMaxSearches) {
			return fmt.Errorf("agent %q: web_search_max_searches must be between 1 and %d (or unset): got %d", a.AgentID, maxWebSearchMaxSearches, *n)
		}
		if a.IdleTimeout != "" {
			if err := ValidateIdleTimeout(fmt.Sprintf("agent %q: idle_timeout", a.AgentID), a.IdleTimeout); err != nil {
				return err
			}
		}
	}
	return nil
}

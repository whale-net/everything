package tools

import (
	"time"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// AgentDefinitionInput is create_agent's and update_agent's argument schema:
// every field api accepts. Only agent_id is schema-required; api validates.
type AgentDefinitionInput struct {
	AgentID               string                 `json:"agent_id" jsonschema:"The agent's ID"`
	Model                 string                 `json:"model,omitempty" jsonschema:"Model name; set exactly one of model or model_definition_id"`
	ModelDefinitionID     *string                `json:"model_definition_id,omitempty" jsonschema:"Model definition UUID; set exactly one of model or model_definition_id"`
	ToolSet               string                 `json:"tool_set,omitempty" jsonschema:"JSON array of tool server refs, encoded as a string"`
	MaxTurns              int32                  `json:"max_turns,omitempty" jsonschema:"Turn cap, at least 1"`
	MaxCostUSD            float64                `json:"max_cost_usd,omitempty" jsonschema:"Cost cap in USD, positive"`
	MaxToolIterations     int32                  `json:"max_tool_iterations,omitempty" jsonschema:"Tool iteration cap, positive"`
	ToolLoadingMode       string                 `json:"tool_loading_mode,omitempty" jsonschema:"bulk or search"`
	RequiredRole          *string                `json:"required_role,omitempty" jsonschema:"Role required to use the agent; omit for none"`
	Scope                 string                 `json:"scope,omitempty" jsonschema:"Delegated-grant scope; omit for none"`
	SystemPrompt          string                 `json:"system_prompt,omitempty" jsonschema:"System prompt; omit for none"`
	IdleTimeout           *string                `json:"idle_timeout,omitempty" jsonschema:"Go duration string such as 24h; omit for the platform default"`
	WebSearch             bool                   `json:"web_search,omitempty" jsonschema:"Whether model calls may search the web; omit for off"`
	WebSearchMaxSearches  *int32                 `json:"web_search_max_searches,omitempty" jsonschema:"Search limit per model call, 1 to 5; omit for 1"`
	CodeExecution         *bool                  `json:"code_execution,omitempty" jsonschema:"Whether the agent has the sandboxed run_python tool; on update omit to keep the current value, on create omit for true (set false to opt out)"`
	ToolResultOffloadMode *string                `json:"tool_result_offload_mode,omitempty" jsonschema:"off, threshold or always; on update omit to keep the current value, on create omit for threshold"`
	ResponseSettings      *agentResponseSettings `json:"response_settings,omitempty" jsonschema:"Optional response contract defaults (schema and attempt_limit 1-10); on update omit to clear both, on create omit for none"`
	PrivateSessions       *bool                  `json:"private_sessions,omitempty" jsonschema:"Whether sessions from this agent are readable only by their user and the delegating client; on update omit to keep the current value, on create omit for false"`
}

func (in AgentDefinitionInput) createRequest() *pb.CreateAgentRequest {
	return &pb.CreateAgentRequest{
		AgentId:              in.AgentID,
		Model:                in.Model,
		ModelDefinitionId:    in.ModelDefinitionID,
		ToolSet:              in.ToolSet,
		MaxTurns:             in.MaxTurns,
		MaxCostUsd:           in.MaxCostUSD,
		MaxToolIterations:    in.MaxToolIterations,
		ToolLoadingMode:      in.ToolLoadingMode,
		RequiredRole:         in.RequiredRole,
		Scope:                in.Scope,
		SystemPrompt:         in.SystemPrompt,
		IdleTimeout:          in.IdleTimeout,
		WebSearch:            in.WebSearch,
		WebSearchMaxSearches: in.WebSearchMaxSearches,

		CodeExecution:         in.CodeExecution,
		ToolResultOffloadMode: in.ToolResultOffloadMode,
		ResponseSettings:      agentResponseSettingsProto(in.ResponseSettings),
		PrivateSessions:       in.PrivateSessions,
	}
}

func (in AgentDefinitionInput) updateRequest() *pb.UpdateAgentRequest {
	return &pb.UpdateAgentRequest{
		AgentId:              in.AgentID,
		Model:                in.Model,
		ModelDefinitionId:    in.ModelDefinitionID,
		ToolSet:              in.ToolSet,
		MaxTurns:             in.MaxTurns,
		MaxCostUsd:           in.MaxCostUSD,
		MaxToolIterations:    in.MaxToolIterations,
		ToolLoadingMode:      in.ToolLoadingMode,
		RequiredRole:         in.RequiredRole,
		Scope:                in.Scope,
		SystemPrompt:         in.SystemPrompt,
		IdleTimeout:          in.IdleTimeout,
		WebSearch:            in.WebSearch,
		WebSearchMaxSearches: in.WebSearchMaxSearches,

		CodeExecution:         in.CodeExecution,
		ToolResultOffloadMode: in.ToolResultOffloadMode,
		ResponseSettings:      agentResponseSettingsProto(in.ResponseSettings),
		PrivateSessions:       in.PrivateSessions,
	}
}

// AgentDefinitionOutput is one agent definition row. Its settable fields
// use the same names as AgentDefinitionInput, so a read can be edited and
// sent back to update_agent.
type AgentDefinitionOutput struct {
	ID                    string                 `json:"id" jsonschema:"This definition revision's id"`
	AgentID               string                 `json:"agent_id" jsonschema:"The agent's ID"`
	Model                 string                 `json:"model,omitempty" jsonschema:"Model name, when set directly"`
	ModelDefinitionID     *string                `json:"model_definition_id,omitempty" jsonschema:"Referenced model definition, when used instead of model"`
	ToolSet               string                 `json:"tool_set" jsonschema:"JSON array of tool server refs, encoded as a string"`
	MaxTurns              int32                  `json:"max_turns" jsonschema:"Turn cap"`
	MaxCostUSD            float64                `json:"max_cost_usd" jsonschema:"Cost cap in USD"`
	MaxToolIterations     int32                  `json:"max_tool_iterations" jsonschema:"Tool iteration cap"`
	ToolLoadingMode       string                 `json:"tool_loading_mode" jsonschema:"bulk or search"`
	RequiredRole          *string                `json:"required_role,omitempty" jsonschema:"Role required to use the agent"`
	Scope                 string                 `json:"scope,omitempty" jsonschema:"Delegated-grant scope"`
	SystemPrompt          string                 `json:"system_prompt,omitempty" jsonschema:"System prompt"`
	IdleTimeout           *string                `json:"idle_timeout,omitempty" jsonschema:"Go duration string; absent means the platform default"`
	WebSearch             bool                   `json:"web_search" jsonschema:"Whether model calls may search the web"`
	WebSearchMaxSearches  int32                  `json:"web_search_max_searches" jsonschema:"Search limit per model call"`
	CodeExecution         bool                   `json:"code_execution" jsonschema:"Whether the agent has the sandboxed run_python tool"`
	ToolResultOffloadMode string                 `json:"tool_result_offload_mode" jsonschema:"off, threshold or always"`
	ValidFrom             string                 `json:"valid_from" jsonschema:"When this revision became current (RFC 3339)"`
	ValidTo               string                 `json:"valid_to,omitempty" jsonschema:"When this revision was superseded or retired (RFC 3339)"`
	Retired               bool                   `json:"retired" jsonschema:"True on the latest definition of a retired agent"`
	ResponseSettings      *agentResponseSettings `json:"response_settings,omitempty" jsonschema:"Optional response contract defaults"`
	PrivateSessions       bool                   `json:"private_sessions" jsonschema:"Whether sessions from this agent are readable only by their user and the delegating client"`
}

func agentDefinitionOutput(d *pb.AgentDefinition) AgentDefinitionOutput {
	out := AgentDefinitionOutput{
		ID:                   d.GetId(),
		AgentID:              d.GetAgentId(),
		Model:                d.GetModel(),
		ModelDefinitionID:    d.ModelDefinitionId,
		ToolSet:              d.GetToolSet(),
		MaxTurns:             d.GetMaxTurns(),
		MaxCostUSD:           d.GetMaxCostUsd(),
		MaxToolIterations:    d.GetMaxToolIterations(),
		ToolLoadingMode:      d.GetToolLoadingMode(),
		RequiredRole:         d.RequiredRole,
		Scope:                d.GetScope(),
		SystemPrompt:         d.GetSystemPrompt(),
		IdleTimeout:          d.IdleTimeout,
		WebSearch:            d.GetWebSearch(),
		WebSearchMaxSearches: d.GetWebSearchMaxSearches(),
		Retired:              d.GetRetired(),

		CodeExecution:         d.GetCodeExecution(),
		ToolResultOffloadMode: d.GetToolResultOffloadMode(),
		ResponseSettings:      agentResponseSettingsOutput(d.GetResponseSettings()),
		PrivateSessions:       d.GetPrivateSessions(),
	}
	if d.GetValidFrom() != nil {
		out.ValidFrom = d.GetValidFrom().AsTime().Format(time.RFC3339Nano)
	}
	if d.GetValidTo() != nil {
		out.ValidTo = d.GetValidTo().AsTime().Format(time.RFC3339Nano)
	}
	return out
}

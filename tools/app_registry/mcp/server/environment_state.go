package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GetEnvironmentStateToolName reads what is deployed: one environment's
// column of the /deployments page, or one target across every environment.
const GetEnvironmentStateToolName = "get_environment_state"

type getEnvironmentStateIn struct {
	Environment string `json:"environment,omitempty" jsonschema:"environment key from list_environments; set this or name, not both"`
	Domain      string `json:"domain,omitempty" jsonschema:"optional domain filter, with environment only"`
	Name        string `json:"name,omitempty" jsonschema:"app, chart or firmware name (as list_apps / list_charts return it) to read across every environment; set this or environment, not both"`
	Kind        string `json:"kind,omitempty" jsonschema:"with name only: image, chart, binary or firmware, required when name matches more than one kind"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call with the same inputs"`
}

// EnvironmentStateEntryOut is one target's current promotion in one environment.
type EnvironmentStateEntryOut struct {
	Environment string `json:"environment"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Domain      string `json:"domain"`
	// NeverPromoted is set in target mode for environments without a current promotion.
	NeverPromoted bool               `json:"never_promoted,omitempty"`
	Version       string             `json:"version,omitempty"`
	ArtifactID    string             `json:"artifact_id,omitempty"`
	PromotionID   string             `json:"promotion_id,omitempty"`
	Outcome       string             `json:"outcome,omitempty"`
	IsOverride    bool               `json:"is_override,omitempty"`
	Drift         []EnvironmentDrift `json:"drift"`
	// SyncApplicability is observed, not_observed or not_applicable (firmware).
	SyncApplicability string `json:"sync_applicability,omitempty"`
	SyncStatus        string `json:"sync_status,omitempty"`
	HealthStatus      string `json:"health_status,omitempty"`
	OperationPhase    string `json:"operation_phase,omitempty"`
	ObservedAt        int64  `json:"observed_at,omitempty"`
}

// EnvironmentDrift is an image promoted with override away from its chart's pin.
type EnvironmentDrift struct {
	AppFullName       string `json:"app_full_name"`
	ChartPinnedDigest string `json:"chart_pinned_digest"`
	PromotedDigest    string `json:"promoted_digest"`
	PromotionID       string `json:"promotion_id"`
}

type getEnvironmentStateOut struct {
	Mode    string                     `json:"mode"`
	Entries []EnvironmentStateEntryOut `json:"entries"`
	PageInfo
}

func registerGetEnvironmentState(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetEnvironmentStateToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "get_environment_state (read-only)",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getEnvironmentStateIn) (*mcp.CallToolResult, getEnvironmentStateOut, error) {
		return nil, getEnvironmentStateOut{}, errors.New("not implemented")
	})
}

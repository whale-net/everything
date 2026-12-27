package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GetPromotionHistoryToolName lists one target's promotions in one
// environment, newest first.
const GetPromotionHistoryToolName = "get_promotion_history"

type getPromotionHistoryIn struct {
	Name        string `json:"name" jsonschema:"app, chart or firmware full name as list_apps or list_charts returns it"`
	Kind        string `json:"kind,omitempty" jsonschema:"artifact kind when name is shared: image, chart, binary or firmware"`
	Environment string `json:"environment" jsonschema:"environment key as list_environments returns it"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call with the same name, kind and environment"`
}

// PromotionHistoryEntry is one promotion of the target in the environment.
type PromotionHistoryEntry struct {
	Version string `json:"version"`
	// Action is "promote" or "rollback".
	Action string `json:"action"`
	Actor  string `json:"actor"`
	Time   string `json:"time"`
	// Outcome is the recorded promotion state, never its sync result.
	Outcome                    string `json:"outcome"`
	IsOverride                 bool   `json:"is_override"`
	PromotionID                string `json:"promotion_id"`
	ArtifactID                 string `json:"artifact_id"`
	AntiRollbackAcknowledgedBy string `json:"anti_rollback_acknowledged_by,omitempty"`
}

type getPromotionHistoryOut struct {
	Target      ResolvedTarget          `json:"target"`
	Environment string                  `json:"environment"`
	Entries     []PromotionHistoryEntry `json:"entries"`
	PageInfo
}

func registerGetPromotionHistory(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetPromotionHistoryToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List an app, chart or firmware's promotions in one environment, newest first (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getPromotionHistoryIn) (*mcp.CallToolResult, getPromotionHistoryOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, getPromotionHistoryOut{}, err
		}
		out, err := readPromotionHistory(callCtx, reg, in)
		if err != nil {
			return nil, getPromotionHistoryOut{}, err
		}
		return nil, out, nil
	})
}

func readPromotionHistory(ctx context.Context, reg *RegistryClient, in getPromotionHistoryIn) (getPromotionHistoryOut, error) {
	return getPromotionHistoryOut{}, errors.New("get_promotion_history: not implemented")
}

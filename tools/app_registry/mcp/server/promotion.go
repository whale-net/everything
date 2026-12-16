package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GetPromotionToolName reads one promotion, the data the UI's promotion
// detail page (/promotions/{id}) shows.
const GetPromotionToolName = "get_promotion"

type getPromotionIn struct {
	Promotion string `json:"promotion" jsonschema:"promotion id, or a pasted web UI promotion detail URL (<ui-base>/promotions/{promotion_id})"`
}

// PromotionReport is one promotion as the detail page shows it. Other tools
// (e.g. a consequence report) summarise this rather than re-reading.
type PromotionReport struct {
	PromotionID    string `json:"promotion_id"`
	URL            string `json:"url,omitempty"`
	EnvironmentKey string `json:"environment_key"`
	AppID          string `json:"app_id,omitempty"`
	ChartID        string `json:"chart_id,omitempty"`
	ArtifactID     string `json:"artifact_id"`
	Repository     string `json:"repository"`
	// State is the lowercase promotion state; PENDING_APPROVAL is "pending_approval".
	State       string `json:"state"`
	IsOverride  bool   `json:"is_override,omitempty"`
	Action      string `json:"action,omitempty"`
	RequestedBy string `json:"requested_by"`
	RequestedAt int64  `json:"requested_at"`
	Reason      string `json:"reason,omitempty"`
	FromVersion string `json:"from_version,omitempty"`
	ToVersion   string `json:"to_version"`
	// WritebackLocation is empty until published; WritebackCommitSha is empty
	// when no real commit was made.
	WritebackLocation     string `json:"writeback_location,omitempty"`
	WritebackCommitSha    string `json:"writeback_commit_sha,omitempty"`
	SyncOutcome           string `json:"sync_outcome"`
	CurrentSyncStatus     string `json:"current_sync_status,omitempty"`
	CurrentHealthStatus   string `json:"current_health_status,omitempty"`
	CurrentOperationPhase string `json:"current_operation_phase,omitempty"`
	// SyncHistory is the full ArgoCD sync/health history, oldest first.
	SyncHistory []PromotionSyncEntry `json:"sync_history"`
	// Terminal is false while pending approval or while sync is still pending.
	Terminal bool `json:"terminal"`
}

// PromotionSyncEntry is one observed ArgoCD sync/health transition.
type PromotionSyncEntry struct {
	Source            string `json:"source"`
	SyncStatus        string `json:"sync_status,omitempty"`
	HealthStatus      string `json:"health_status,omitempty"`
	OperationPhase    string `json:"operation_phase,omitempty"`
	SyncRevision      string `json:"sync_revision,omitempty"`
	OperationRevision string `json:"operation_revision,omitempty"`
	OccurredAt        int64  `json:"occurred_at"`
}

func registerGetPromotion(srv *mcp.Server, reg *RegistryClient, uiBaseURL string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetPromotionToolName,
		Description: "Read a promotion by id or pasted web UI URL: requester, request time, from/to versions, writeback outcome, full ArgoCD sync/health history, and whether it is terminal; pending approval is reported distinctly (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getPromotionIn) (*mcp.CallToolResult, PromotionReport, error) {
		id, err := ResolveRef(in.Promotion, RefPromotion)
		if err != nil {
			return nil, PromotionReport{}, err
		}
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, PromotionReport{}, err
		}
		out, err := ReadPromotion(callCtx, reg, uiBaseURL, id)
		if err != nil {
			return nil, PromotionReport{}, err
		}
		return nil, out, nil
	})
}

// ReadPromotion is the promotion detail page's GetPromotionDetails read,
// mapped to a PromotionReport.
func ReadPromotion(ctx context.Context, reg *RegistryClient, uiBaseURL, id string) (PromotionReport, error) {
	return PromotionReport{}, errors.New("get_promotion: not implemented")
}

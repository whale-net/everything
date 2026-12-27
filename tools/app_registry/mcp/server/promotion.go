package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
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
	// Terminal is false while pending approval or while sync is still pending;
	// a failed or superseded promotion is terminal.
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
		Annotations: ReadOnlyAnnotations(),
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
	d, err := readPromotionDetails(ctx, reg, id)
	if err != nil {
		return PromotionReport{}, err
	}
	return mapPromotionDetails(d, uiBaseURL, id), nil
}

// readPromotionDetails is the single GetPromotionDetails read every
// promotion tool shares.
func readPromotionDetails(ctx context.Context, reg *RegistryClient, id string) (*pb.PromotionDetails, error) {
	resp, err := reg.Promotion.GetPromotionDetails(ctx, &pb.GetPromotionDetailsRequest{PromotionId: id})
	if err != nil {
		return nil, fmt.Errorf("app-registry-api GetPromotionDetails(%q): %w", id, err)
	}
	return resp.GetDetails(), nil
}

func mapPromotionDetails(d *pb.PromotionDetails, uiBaseURL, id string) PromotionReport {
	p := d.GetPromotion()
	ev := d.GetRequestEvent()
	out := PromotionReport{
		PromotionID:           p.GetPromotionId(),
		EnvironmentKey:        p.GetEnvironmentKey(),
		AppID:                 p.GetAppId(),
		ChartID:               p.GetChartId(),
		ArtifactID:            p.GetArtifactId(),
		Repository:            p.GetRepository(),
		State:                 promotionStateName(p.GetState()),
		IsOverride:            p.GetIsOverride(),
		RequestedBy:           ev.GetActor(),
		RequestedAt:           ev.GetOccurredAt(),
		Reason:                ev.GetReason(),
		FromVersion:           d.GetFromVersion(),
		ToVersion:             d.GetToVersion(),
		WritebackLocation:     d.GetWritebackLocation(),
		WritebackCommitSha:    d.GetWritebackCommitSha(),
		SyncOutcome:           syncOutcomeName(d.GetOutcome()),
		CurrentSyncStatus:     d.GetCurrentSyncStatus(),
		CurrentHealthStatus:   d.GetCurrentHealthStatus(),
		CurrentOperationPhase: d.GetCurrentOperationPhase(),
		SyncHistory:           make([]PromotionSyncEntry, 0, len(d.GetSyncEvents())),
		Terminal:              isTerminalPromotion(p.GetState(), d.GetOutcome()),
	}
	if ev.GetAction() != pb.PromotionAction_PROMOTION_ACTION_UNSPECIFIED {
		out.Action = strings.ToLower(strings.TrimPrefix(ev.GetAction().String(), "PROMOTION_ACTION_"))
	}
	if out.PromotionID == "" {
		out.PromotionID = id
	}
	if out.ToVersion == "" {
		out.ToVersion = p.GetVersion()
	}
	out.URL = PageURL(uiBaseURL, RefPromotion, out.PromotionID)
	// The registry returns history oldest first; it is passed through unchanged.
	for _, e := range d.GetSyncEvents() {
		out.SyncHistory = append(out.SyncHistory, PromotionSyncEntry{
			Source:            e.GetSource(),
			SyncStatus:        e.GetSyncStatus(),
			HealthStatus:      e.GetHealthStatus(),
			OperationPhase:    e.GetOperationPhase(),
			SyncRevision:      e.GetSyncRevision(),
			OperationRevision: e.GetOperationRevision(),
			OccurredAt:        e.GetOccurredAt(),
		})
	}
	return out
}

// isTerminalPromotion: pending approval never is; a failed or superseded
// promotion will not progress further; otherwise sync must have settled.
func isTerminalPromotion(s pb.PromotionState, o pb.PromotionSyncOutcome) bool {
	switch s {
	case pb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL:
		return false
	case pb.PromotionState_PROMOTION_STATE_FAILED, pb.PromotionState_PROMOTION_STATE_SUPERSEDED:
		return true
	}
	return o == pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY ||
		o == pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED
}

// promotionStateName is the lowercase state, e.g. "active", "pending_approval".
func promotionStateName(s pb.PromotionState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "PROMOTION_STATE_"))
}

// syncOutcomeName is the lowercase outcome, e.g. "pending", "synced_healthy".
func syncOutcomeName(o pb.PromotionSyncOutcome) string {
	return strings.ToLower(strings.TrimPrefix(o.String(), "PROMOTION_SYNC_OUTCOME_"))
}

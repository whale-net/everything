package server

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/tools/app_registry/consequence"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// GetConsequenceReportToolName summarises one promotion: the same read
// get_promotion makes, passed through the shared consequence package.
const GetConsequenceReportToolName = "get_consequence_report"

type getConsequenceReportIn struct {
	Promotion string `json:"promotion" jsonschema:"promotion id, or a pasted web UI promotion detail URL (<ui-base>/promotions/{promotion_id})"`
}

// ConsequenceReport is the promotion detail page's consequence summary.
type ConsequenceReport struct {
	PromotionID string `json:"promotion_id"`
	URL         string `json:"url,omitempty"`
	// Summary is the one-line "artifact: from -> to in environment" sentence.
	Summary     string `json:"summary"`
	Artifact    string `json:"artifact"`
	FromVersion string `json:"from_version,omitempty"`
	ToVersion   string `json:"to_version"`
	Environment string `json:"environment"`
	// Outcome is the registry's promotion outcome label: "pending",
	// "synced healthy", "sync failed" (or "unknown").
	Outcome    string `json:"outcome"`
	IsRollback bool   `json:"is_rollback,omitempty"`
}

func registerGetConsequenceReport(srv *mcp.Server, reg *RegistryClient, uiBaseURL string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetConsequenceReportToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "Summarise a promotion by id or pasted web UI URL: a one-line artifact from -> to version in environment, plus the registry's promotion outcome (pending, synced healthy, sync failed) unchanged (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getConsequenceReportIn) (*mcp.CallToolResult, ConsequenceReport, error) {
		id, err := ResolveRef(in.Promotion, RefPromotion)
		if err != nil {
			return nil, ConsequenceReport{}, err
		}
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, ConsequenceReport{}, err
		}
		out, err := ReadConsequenceReport(callCtx, reg, uiBaseURL, id)
		if err != nil {
			return nil, ConsequenceReport{}, err
		}
		return nil, out, nil
	})
}

// ReadConsequenceReport makes get_promotion's registry read and summarises it.
func ReadConsequenceReport(ctx context.Context, reg *RegistryClient, uiBaseURL, id string) (ConsequenceReport, error) {
	d, err := readPromotionDetails(ctx, reg, id)
	if err != nil {
		return ConsequenceReport{}, err
	}
	return mapConsequenceReport(d, promotionTargetName(ctx, reg, d.GetPromotion()), uiBaseURL, id), nil
}

// promotionTargetName names the app or chart p promoted, for promotions
// whose artifact has no repository (charts usually don't). Falls back to
// the bare id if the lookup fails, so the report still renders.
func promotionTargetName(ctx context.Context, reg *RegistryClient, p *pb.Promotion) string {
	if p.GetRepository() != "" || reg.App == nil {
		return ""
	}
	var name string
	var err error
	switch {
	case p.GetChartId() != "":
		name, err = chartFullName(ctx, reg, p.GetChartId())
		if err != nil || name == "" {
			return p.GetChartId()
		}
	case p.GetAppId() != "":
		name, err = appFullName(ctx, reg, p.GetAppId())
		if err != nil || name == "" {
			return p.GetAppId()
		}
	}
	return name
}

// mapConsequenceReport passes consequence.Summarize's values through
// unchanged; targetName stands in for a blank artifact repository.
func mapConsequenceReport(d *pb.PromotionDetails, targetName, uiBaseURL, id string) ConsequenceReport {
	r := consequence.SummarizeAs(d, targetName)
	promotionID := d.GetPromotion().GetPromotionId()
	if promotionID == "" {
		promotionID = id
	}
	return ConsequenceReport{
		PromotionID: promotionID,
		URL:         PageURL(uiBaseURL, RefPromotion, promotionID),
		Summary:     r.Summary,
		Artifact:    r.Artifact,
		FromVersion: r.FromVersion,
		ToVersion:   r.ToVersion,
		Environment: r.Environment,
		Outcome:     r.OutcomeLabel,
		IsRollback:  r.IsRollback,
	}
}

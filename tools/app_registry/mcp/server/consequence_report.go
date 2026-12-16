package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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

var errConsequenceReportNotImplemented = errors.New("get_consequence_report: not implemented")

func registerGetConsequenceReport(srv *mcp.Server, reg *RegistryClient, uiBaseURL string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetConsequenceReportToolName,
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
	return ConsequenceReport{}, errConsequenceReportNotImplemented
}

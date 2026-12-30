// Package consequence summarizes a promotion's effect -- which artifact moved
// from which version to which, in which environment, and the registry's own
// sync outcome -- for both the UI's promotion detail page and the MCP
// consequence-report tool. It is a pure function over the GetPromotionDetails
// read those surfaces already make: no registry call, no new derivation of the
// outcome, and it never acts on what it reports.
package consequence

import (
	"fmt"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// Outcome labels, one per registry PromotionSyncOutcome value.
const (
	OutcomePending       = "pending"
	OutcomeSyncedHealthy = "synced healthy"
	OutcomeSyncFailed    = "sync failed"
	OutcomeUnknown       = "unknown"
)

// noPriorVersion stands in for an empty from_version (the target's first
// promotion) in the one-line summary.
const noPriorVersion = "(none)"

// Report is the consequence report for one promotion.
type Report struct {
	// Summary is the one-line "artifact X: vA -> vB in env" sentence.
	Summary     string
	Artifact    string
	FromVersion string // "" on the target's first promotion
	ToVersion   string
	Environment string
	// Outcome is the registry's PromotionDetails.outcome, unchanged.
	Outcome pb.PromotionSyncOutcome
	// OutcomeLabel is Outcome's human label (one of the Outcome* constants).
	OutcomeLabel string
	IsRollback   bool
}

// Summarize builds the consequence report from a GetPromotionDetails read.
// A nil details yields the zero Report.
func Summarize(d *pb.PromotionDetails) Report {
	return SummarizeAs(d, "")
}

// SummarizeAs is Summarize with targetName (the app or chart name) used as
// the artifact when the promotion carries no repository, as chart
// promotions usually don't.
func SummarizeAs(d *pb.PromotionDetails, targetName string) Report {
	if d == nil {
		return Report{}
	}
	p := d.GetPromotion()
	artifact := p.GetRepository()
	if artifact == "" {
		artifact = targetName
	}
	r := Report{
		Artifact:     artifact,
		FromVersion:  d.GetFromVersion(),
		ToVersion:    d.GetToVersion(),
		Environment:  p.GetEnvironmentKey(),
		Outcome:      d.GetOutcome(),
		OutcomeLabel: OutcomeLabel(d.GetOutcome()),
		IsRollback:   d.GetRequestEvent().GetAction() == pb.PromotionAction_PROMOTION_ACTION_ROLLBACK,
	}
	from := r.FromVersion
	if from == "" {
		from = noPriorVersion
	}
	r.Summary = fmt.Sprintf("%s: %s -> %s in %s", r.Artifact, from, r.ToVersion, r.Environment)
	if r.IsRollback {
		r.Summary += " (rollback)"
	}
	return r
}

// OutcomeLabel maps a registry PromotionSyncOutcome to its report label.
func OutcomeLabel(o pb.PromotionSyncOutcome) string {
	switch o {
	case pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING:
		return OutcomePending
	case pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY:
		return OutcomeSyncedHealthy
	case pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED:
		return OutcomeSyncFailed
	default:
		return OutcomeUnknown
	}
}

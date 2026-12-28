package consequence

import (
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func details(state pb.PromotionState, action pb.PromotionAction, from, to string, outcome pb.PromotionSyncOutcome) *pb.PromotionDetails {
	return &pb.PromotionDetails{
		Promotion: &pb.Promotion{
			PromotionId:    "promo-1",
			EnvironmentKey: "prod",
			Repository:     "app-registry-ui",
			State:          state,
		},
		RequestEvent: &pb.PromotionEvent{Action: action},
		FromVersion:  from,
		ToVersion:    to,
		Outcome:      outcome,
	}
}

func TestSummarize(t *testing.T) {
	tests := []struct {
		name         string
		in           *pb.PromotionDetails
		wantSummary  string
		wantFrom     string
		wantOutcome  pb.PromotionSyncOutcome
		wantLabel    string
		wantRollback bool
	}{
		{
			name: "pending approval maps to pending",
			in: details(pb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL, pb.PromotionAction_PROMOTION_ACTION_PROMOTE,
				"v1.0.0", "v1.1.0", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING),
			wantSummary: "app-registry-ui: v1.0.0 -> v1.1.0 in prod",
			wantFrom:    "v1.0.0",
			wantOutcome: pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING,
			wantLabel:   OutcomePending,
		},
		{
			name: "synced healthy",
			in: details(pb.PromotionState_PROMOTION_STATE_ACTIVE, pb.PromotionAction_PROMOTION_ACTION_PROMOTE,
				"v1.0.0", "v1.1.0", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY),
			wantSummary: "app-registry-ui: v1.0.0 -> v1.1.0 in prod",
			wantFrom:    "v1.0.0",
			wantOutcome: pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY,
			wantLabel:   OutcomeSyncedHealthy,
		},
		{
			name: "sync failed",
			in: details(pb.PromotionState_PROMOTION_STATE_ACTIVE, pb.PromotionAction_PROMOTION_ACTION_PROMOTE,
				"v1.0.0", "v1.1.0", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED),
			wantSummary: "app-registry-ui: v1.0.0 -> v1.1.0 in prod",
			wantFrom:    "v1.0.0",
			wantOutcome: pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED,
			wantLabel:   OutcomeSyncFailed,
		},
		{
			name: "rollback",
			in: details(pb.PromotionState_PROMOTION_STATE_ACTIVE, pb.PromotionAction_PROMOTION_ACTION_ROLLBACK,
				"v1.1.0", "v1.0.0", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY),
			wantSummary:  "app-registry-ui: v1.1.0 -> v1.0.0 in prod (rollback)",
			wantFrom:     "v1.1.0",
			wantOutcome:  pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY,
			wantLabel:    OutcomeSyncedHealthy,
			wantRollback: true,
		},
		{
			name: "first promotion has no prior version",
			in: details(pb.PromotionState_PROMOTION_STATE_ACTIVE, pb.PromotionAction_PROMOTION_ACTION_PROMOTE,
				"", "v1.0.0", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING),
			wantSummary: "app-registry-ui: (none) -> v1.0.0 in prod",
			wantFrom:    "",
			wantOutcome: pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING,
			wantLabel:   OutcomePending,
		},
		{
			name: "unspecified outcome is unknown",
			in: details(pb.PromotionState_PROMOTION_STATE_ACTIVE, pb.PromotionAction_PROMOTION_ACTION_PROMOTE,
				"v1.0.0", "v1.1.0", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_UNSPECIFIED),
			wantSummary: "app-registry-ui: v1.0.0 -> v1.1.0 in prod",
			wantFrom:    "v1.0.0",
			wantOutcome: pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_UNSPECIFIED,
			wantLabel:   OutcomeUnknown,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Summarize(tt.in)
			if r.Summary != tt.wantSummary {
				t.Errorf("Summary = %q, want %q", r.Summary, tt.wantSummary)
			}
			if r.Artifact != "app-registry-ui" || r.Environment != "prod" {
				t.Errorf("Artifact/Environment = %q/%q, want app-registry-ui/prod", r.Artifact, r.Environment)
			}
			if r.FromVersion != tt.wantFrom || r.ToVersion != tt.in.GetToVersion() {
				t.Errorf("From/To = %q/%q, want %q/%q", r.FromVersion, r.ToVersion, tt.wantFrom, tt.in.GetToVersion())
			}
			if r.Outcome != tt.wantOutcome {
				t.Errorf("Outcome = %v, want %v (must be the registry's outcome unchanged)", r.Outcome, tt.wantOutcome)
			}
			if r.OutcomeLabel != tt.wantLabel {
				t.Errorf("OutcomeLabel = %q, want %q", r.OutcomeLabel, tt.wantLabel)
			}
			if r.IsRollback != tt.wantRollback {
				t.Errorf("IsRollback = %v, want %v", r.IsRollback, tt.wantRollback)
			}
		})
	}
}

func TestSummarize_Nil(t *testing.T) {
	if got := Summarize(nil); got != (Report{}) {
		t.Errorf("Summarize(nil) = %+v, want zero Report", got)
	}
}

// A chart promotion carries no repository; SummarizeAs names it by its
// chart instead of leaving the artifact blank.
func TestSummarizeAs_ChartPromotionWithoutRepository(t *testing.T) {
	d := details(pb.PromotionState_PROMOTION_STATE_ACTIVE, pb.PromotionAction_PROMOTION_ACTION_PROMOTE,
		"v0.6.30", "v0.6.31", pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING)
	d.Promotion.Repository = ""
	d.Promotion.ChartId = "chart-1"

	r := SummarizeAs(d, "app-registry-app-registry")
	if r.Artifact != "app-registry-app-registry" {
		t.Errorf("Artifact = %q, want app-registry-app-registry", r.Artifact)
	}
	if want := "app-registry-app-registry: v0.6.30 -> v0.6.31 in prod"; r.Summary != want {
		t.Errorf("Summary = %q, want %q", r.Summary, want)
	}
	// A repository, when present, still wins.
	d.Promotion.Repository = "ghcr.io/demo/api"
	if r := SummarizeAs(d, "ignored"); r.Artifact != "ghcr.io/demo/api" {
		t.Errorf("Artifact = %q, want the repository", r.Artifact)
	}
}

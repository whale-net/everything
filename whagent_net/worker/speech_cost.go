// Speech cost follow-up: a Temporal-scheduled check inside this worker that
// flags speech_usage rows whose cost is still unknown a day after the
// request. Uses the same schedule mechanism as archive.go.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/whagent_net/session"
)

// ActivityRunSpeechCostCheck is the activity name SpeechCostWorkflow
// dispatches by.
const ActivityRunSpeechCostCheck = "RunSpeechCostCheck"

// SpeechCostScheduleID is the deterministic Temporal schedule id
// ensureSpeechCostSchedule (main.go) upserts at startup.
const SpeechCostScheduleID = "whagent-net-speech-cost"

// SpeechCostUnknownMessage is the WARNING message logged for each speech
// request whose cost is still unknown after the stale threshold.
const SpeechCostUnknownMessage = "speech cost still unknown after 24 hours"

const (
	// DefaultSpeechCostCheckInterval is used when
	// WHAGENT_SPEECH_COST_CHECK_INTERVAL is unset.
	DefaultSpeechCostCheckInterval = 15 * time.Minute
	// MaxSpeechCostCheckInterval is the largest allowed check interval, so a
	// cost that becomes known within an hour still has some margin.
	MaxSpeechCostCheckInterval = 45 * time.Minute
	// SpeechCostStaleAfter is how long a speech_usage row may stay at NULL
	// cost before it is logged as unknown.
	SpeechCostStaleAfter = 24 * time.Hour
	// SpeechCostBatchSize caps one FlagStaleUnknown call; RunSpeechCostCheck
	// loops until no stale unflagged rows remain.
	SpeechCostBatchSize = 50
)

// SpeechCostInterval reads WHAGENT_SPEECH_COST_CHECK_INTERVAL, defaulting to
// DefaultSpeechCostCheckInterval. Invalid, non-positive, or over
// MaxSpeechCostCheckInterval values fail startup loudly.
func SpeechCostInterval() (time.Duration, error) {
	v := os.Getenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL")
	if v == "" {
		return DefaultSpeechCostCheckInterval, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("parse WHAGENT_SPEECH_COST_CHECK_INTERVAL: %w", err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("parse WHAGENT_SPEECH_COST_CHECK_INTERVAL: interval must be positive, got %q", v)
	}
	if d > MaxSpeechCostCheckInterval {
		return 0, fmt.Errorf("parse WHAGENT_SPEECH_COST_CHECK_INTERVAL: %s exceeds maximum %s", d, MaxSpeechCostCheckInterval)
	}
	return d, nil
}

// SpeechCostCheckResult is SpeechCostWorkflow's return value: the number of
// stale unknown-cost records flagged on this run.
type SpeechCostCheckResult struct {
	Flagged int
}

// SpeechCostWorkflow is the one-shot workflow the Temporal Schedule
// (SpeechCostScheduleID) fires on WHAGENT_SPEECH_COST_CHECK_INTERVAL.
func SpeechCostWorkflow(ctx workflow.Context) (SpeechCostCheckResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Minute,
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var result SpeechCostCheckResult
	err := workflow.ExecuteActivity(ctx, ActivityRunSpeechCostCheck).Get(ctx, &result)
	return result, err
}

// RunSpeechCostCheck logs one WARNING for every speech_usage record whose cost
// is still NULL 24 hours after its request and marks it flagged, working in
// batches until none remain. Already flagged rows are skipped by the store, so
// repeated runs, restarts, and concurrent workers report each record once.
func (a *Activities) RunSpeechCostCheck(ctx context.Context) (SpeechCostCheckResult, error) {
	logger := logging.Get("speech-cost")
	flagged := 0
	for {
		n, err := a.Store.Speech().FlagStaleUnknown(ctx, SpeechCostStaleAfter, SpeechCostBatchSize, func(u session.SpeechUsage) error {
			attrs := []any{
				"record_id", u.ID,
				"session_id", u.SessionID,
				"model", u.Model,
				"direction", string(u.Direction),
				"requested_at", u.RequestedAt,
			}
			if u.GenerationID != nil {
				attrs = append(attrs, "generation_id", *u.GenerationID)
			}
			logger.WarnContext(ctx, SpeechCostUnknownMessage, attrs...)
			return nil
		})
		if err != nil {
			return SpeechCostCheckResult{Flagged: flagged}, fmt.Errorf("flag stale speech costs: %w", err)
		}
		if n == 0 {
			break
		}
		flagged += n
	}
	return SpeechCostCheckResult{Flagged: flagged}, nil
}

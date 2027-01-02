// Speech cost follow-up: a Temporal-scheduled check inside this worker that
// flags speech_usage rows whose cost is still unknown a day after the
// request. Uses the same schedule mechanism as archive.go.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// ActivityRunSpeechCostCheck is the activity name SpeechCostWorkflow
// dispatches by.
const ActivityRunSpeechCostCheck = "RunSpeechCostCheck"

// ActivityRunSpeechCostFill is the activity name SpeechCostWorkflow dispatches
// before ActivityRunSpeechCostCheck.
const ActivityRunSpeechCostFill = "RunSpeechCostFill"

// SpeechCostFillChangeID is SpeechCostWorkflow's workflow.GetVersion change id
// for the added cost-fill step, so a run started by the old code replays.
const SpeechCostFillChangeID = "speech-cost-fill"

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
	// SpeechCostBatchSize caps one FlagStaleUnknown or ListUnknownCosts
	// call; both activities loop until nothing remains.
	SpeechCostBatchSize = 50
	// DefaultSpeechCostRetryWait is waited after a rate limit that gave no
	// Retry-After delay.
	DefaultSpeechCostRetryWait = time.Second
	// MaxSpeechCostRetryWait caps one rate-limit wait so a single lookup
	// cannot hold up the records behind it.
	MaxSpeechCostRetryWait = 30 * time.Second
	// SpeechCostMaxRateLimitWaits bounds rate-limit waits per record.
	SpeechCostMaxRateLimitWaits = 3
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

// SpeechCostFillResult is RunSpeechCostFill's return value: how many records
// got a cost on this run and how many tried records remain unknown.
type SpeechCostFillResult struct {
	Filled       int
	StillUnknown int
}

// SpeechCostWorkflow is the one-shot workflow the Temporal Schedule
// (SpeechCostScheduleID) fires on WHAGENT_SPEECH_COST_CHECK_INTERVAL. It tries
// to fill unknown costs first, then flags the ones still unknown after a day.
func SpeechCostWorkflow(ctx workflow.Context) (SpeechCostCheckResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Minute,
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var result SpeechCostCheckResult
	if workflow.GetVersion(ctx, SpeechCostFillChangeID, workflow.DefaultVersion, 1) >= 1 {
		fillCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 10 * time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		var fill SpeechCostFillResult
		if err := workflow.ExecuteActivity(fillCtx, ActivityRunSpeechCostFill).Get(fillCtx, &fill); err != nil {
			// A failed fill step must not stop stale-cost flagging.
			workflow.GetLogger(ctx).Warn("speech cost fill failed", "error", err)
		}
	}
	err := workflow.ExecuteActivity(ctx, ActivityRunSpeechCostCheck).Get(ctx, &result)
	return result, err
}

// speechCostSleep is swapped out in tests so rate-limit waits need no wall
// clock.
var speechCostSleep = sleepWithContext

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// RunSpeechCostFill tries every NULL-cost speech_usage row that has a
// generation id, whatever its age, looks the cost up on OpenRouter, and
// records it with SettleRequest. An unavailable cost or a failed lookup is
// counted as still unknown and never stops the other records; a rate limit is
// waited out so older records are not starved.
func (a *Activities) RunSpeechCostFill(ctx context.Context) (SpeechCostFillResult, error) {
	logger := logging.Get("speech-cost")
	var result SpeechCostFillResult
	if a.LLM == nil {
		return result, fmt.Errorf("speech cost fill: llm client is not configured")
	}
	var cursor *session.SpeechUsageCursor
	for {
		page, err := a.Store.Speech().ListUnknownCosts(ctx, cursor, SpeechCostBatchSize)
		if err != nil {
			return result, fmt.Errorf("list unknown speech costs: %w", err)
		}
		if len(page) == 0 {
			break
		}
		for _, u := range page {
			if u.GenerationID == nil || *u.GenerationID == "" {
				continue
			}
			cost, err := a.lookupSpeechCost(ctx, *u.GenerationID)
			if err != nil {
				logger.WarnContext(ctx, "speech cost lookup failed",
					"record_id", u.ID,
					"session_id", u.SessionID,
					"generation_id", *u.GenerationID,
					"error", err,
				)
				result.StillUnknown++
				continue
			}
			if cost == nil {
				// Not available yet: expected, not a warning.
				result.StillUnknown++
				continue
			}
			if err := a.Store.Speech().SettleRequest(ctx, u.ID, nil, cost); err != nil {
				logger.WarnContext(ctx, "speech cost settle failed",
					"record_id", u.ID,
					"session_id", u.SessionID,
					"error", err,
				)
				result.StillUnknown++
				continue
			}
			result.Filled++
		}
		if len(page) < SpeechCostBatchSize {
			break
		}
		last := page[len(page)-1]
		cursor = &session.SpeechUsageCursor{RequestedAt: last.RequestedAt, ID: last.ID}
	}
	logger.InfoContext(ctx, "speech cost fill finished", "filled", result.Filled, "still_unknown", result.StillUnknown)
	return result, nil
}

// lookupSpeechCost calls GenerationCost, waiting out rate limits between
// attempts. It gives up after SpeechCostMaxRateLimitWaits waits so the records
// after this one still get tried.
func (a *Activities) lookupSpeechCost(ctx context.Context, generationID string) (*float64, error) {
	for waited := 0; ; waited++ {
		cost, err := a.LLM.GenerationCost(ctx, generationID)
		var rateErr *llm.RateLimitError
		if err == nil || !errors.As(err, &rateErr) || waited >= SpeechCostMaxRateLimitWaits {
			return cost, err
		}
		wait := rateErr.RetryAfter
		if wait <= 0 {
			wait = DefaultSpeechCostRetryWait
		}
		if wait > MaxSpeechCostRetryWait {
			wait = MaxSpeechCostRetryWait
		}
		if sleepErr := speechCostSleep(ctx, wait); sleepErr != nil {
			return nil, sleepErr
		}
	}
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

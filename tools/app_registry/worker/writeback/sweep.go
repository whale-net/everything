package writeback

import (
	"context"
	"log/slog"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// Defaults for SyncSweeper; see ENV.md's ARGO_SYNC_SWEEP_* variables.
const (
	DefaultSyncSweepInterval = 2 * time.Minute
	// DefaultSyncSweepQuietFor outlasts one whole PollArgoSyncStatus attempt,
	// so the sweep never observes a promotion a live poll still owns.
	DefaultSyncSweepQuietFor = pollArgoSyncStartToClose + 3*time.Minute
	DefaultSyncSweepMaxAge   = 24 * time.Hour
)

// syncSweepPageSize bounds each ListPromotions page the sweep reads.
const syncSweepPageSize = 100

// SyncSweeper is the durable backstop for PollArgoSyncStatus. A poll ends
// without a terminal observation when its worker dies mid-poll (a promotion
// that redeploys the worker itself), when its retries run out, or when
// ArgoCD takes longer than the poll budget. Nothing else would ever look at
// that promotion again, so its outcome would stay "pending" forever.
//
// Each pass re-observes every current, active chart promotion that is
// younger than MaxAge, already has ArgoCD sync history, is still pending,
// and has had no sync event for QuietFor. A changed observation is recorded
// as a poll_observed row, the same as a poll would write. It runs once on
// worker startup and then every Interval, alongside reaper.Reaper.
type SyncSweeper struct {
	Argo     *ArgoSyncActivities
	Interval time.Duration
	QuietFor time.Duration
	MaxAge   time.Duration
	Logger   *slog.Logger
	// Now overrides time.Now in tests.
	Now func() time.Time
}

func (s *SyncSweeper) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s *SyncSweeper) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Run sweeps immediately, then every Interval until ctx is cancelled.
func (s *SyncSweeper) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()

	s.SweepOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			s.SweepOnce(ctx)
		}
	}
}

// SweepOnce runs one pass and returns how many observations it recorded.
// Per-promotion errors are logged and skipped; the next pass retries them.
func (s *SyncSweeper) SweepOnce(ctx context.Context) int {
	now := s.now()
	cutoff := now.Add(-s.MaxAge)
	recorded := 0
	token := ""
	for {
		// Current promotions only, newest first (valid_from DESC).
		page, next, err := s.Argo.Registry.Promotions().ListPromotions(ctx, repository.PromotionListFilter{}, syncSweepPageSize, token)
		if err != nil {
			s.logger().Error("argo sync sweep: list promotions failed", "error", err)
			return recorded
		}
		for _, p := range page {
			if p.ValidFrom.Before(cutoff) {
				return recorded
			}
			if p.Kind != repository.ArtifactKindChart || p.State != repository.PromotionStateActive {
				continue
			}
			ok, err := s.sweepPromotion(ctx, p, now)
			if err != nil {
				s.logger().Error("argo sync sweep: re-observe promotion failed", "promotion_id", p.PromotionID, "error", err)
				continue
			}
			if ok {
				recorded++
			}
		}
		if next == "" || ctx.Err() != nil {
			return recorded
		}
		token = next
	}
}

// sweepPromotion re-observes p if it is stuck pending, reporting whether a
// new observation was recorded.
func (s *SyncSweeper) sweepPromotion(ctx context.Context, p repository.Promotion, now time.Time) (bool, error) {
	reg := s.Argo.Registry
	d, err := reg.Promotions().GetDetails(ctx, p.PromotionID)
	if err != nil {
		return false, err
	}
	// No sync history means ArgoCD tracking never ran for this promotion
	// (e.g. DISABLE_DEPLOYMENT), so there is nothing to resume.
	if len(d.SyncEvents) == 0 || d.Outcome != repository.PromotionSyncOutcomePending {
		return false, nil
	}
	if now.Sub(d.SyncEvents[len(d.SyncEvents)-1].OccurredAt) < s.QuietFor {
		return false, nil
	}

	chart, err := reg.Apps().GetChartByID(ctx, p.ChartID)
	if err != nil {
		return false, err
	}
	in := ArgoSyncInput{
		PromotionID:       p.PromotionID,
		Domain:            chart.Domain,
		ApplicationName:   chart.ResolveArgoApplicationName(p.EnvironmentKey),
		ExpectedRevision:  d.ToVersion,
		ExpectedCommitSHA: d.WritebackCommitSHA,
	}
	obs, err := s.Argo.observe(ctx, in)
	if err != nil {
		return false, err
	}
	if last, ok := lastObservation(d.SyncEvents); ok && last == obs {
		return false, nil
	}
	if _, err := s.Argo.recordObservation(ctx, p.PromotionID, repository.PromotionSyncEventSourcePollObserved, obs); err != nil {
		return false, err
	}
	outcome := repository.ClassifyArgoObservation(repository.PromotionSyncEvent{
		SyncStatus: obs.SyncStatus, HealthStatus: obs.HealthStatus, OperationPhase: obs.OperationPhase,
		SyncRevision: obs.SyncRevision, OperationRevision: obs.OperationRevision,
	}, in.ExpectedRevision, in.ExpectedCommitSHA)
	s.logger().Warn("argo sync sweep recorded a new observation for a stuck promotion",
		"promotion_id", p.PromotionID, "application_name", in.ApplicationName, "outcome", outcome,
		"sync_status", obs.SyncStatus, "health_status", obs.HealthStatus, "operation_phase", obs.OperationPhase)
	return true, nil
}

// lastObservation is the newest poll/retry observation in events, as an
// ArgoSyncResult for comparison with a fresh one.
func lastObservation(events []repository.PromotionSyncEvent) (ArgoSyncResult, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Source != repository.PromotionSyncEventSourcePollObserved && e.Source != repository.PromotionSyncEventSourceRetryObserved {
			continue
		}
		return ArgoSyncResult{
			SyncStatus: e.SyncStatus, HealthStatus: e.HealthStatus, OperationPhase: e.OperationPhase,
			SyncRevision: e.SyncRevision, OperationRevision: e.OperationRevision,
		}, true
	}
	return ArgoSyncResult{}, false
}

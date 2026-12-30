package writeback

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"

	"github.com/whale-net/everything/libs/go/argocd"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
)

// sweepT0 is when the stuck promotion's writeback triggered its refresh.
var sweepT0 = time.Date(2026, 12, 28, 17, 32, 16, 0, time.UTC)

type sweepFixture struct {
	registry *fake.Registry
	sweeper  *SyncSweeper
	chart    *repository.Chart
	calls    *atomic.Int32
	gotApp   *atomic.Value
}

// newSweepFixture serves argoBody for every ArgoCD status call.
func newSweepFixture(t *testing.T, now time.Time, argoBody string) *sweepFixture {
	t.Helper()
	calls := &atomic.Int32{}
	gotApp := &atomic.Value{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotApp.Store(r.URL.Path[len("/api/v1/applications/"):])
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(argoBody))
	}))
	t.Cleanup(srv.Close)
	client, err := argocd.NewClient(argocd.Config{ServerURL: srv.URL, AuthToken: "test-token"}, srv.Client())
	require.NoError(t, err)

	registry := fake.New()
	_, err = registry.AssertApps(t.Context(), nil, []*appmetapb.ChartManifest{{Domain: "app-registry", Name: "app-registry"}}, repository.ManifestSource{})
	require.NoError(t, err)
	chart, err := registry.GetChartByFullName(t.Context(), "app-registry-app-registry")
	require.NoError(t, err)

	return &sweepFixture{
		registry: registry,
		chart:    chart,
		calls:    calls,
		gotApp:   gotApp,
		sweeper: &SyncSweeper{
			Argo:     &ArgoSyncActivities{Client: client, Registry: registry},
			Interval: time.Minute,
			QuietFor: DefaultSyncSweepQuietFor,
			MaxAge:   DefaultSyncSweepMaxAge,
			Now:      func() time.Time { return now },
		},
	}
}

// seedStuckPromotion reproduces the history a poll leaves behind when its
// worker is replaced mid-poll: refresh, the old release, then the new
// release still Progressing -- and nothing after.
func (f *sweepFixture) seedStuckPromotion(t *testing.T) string {
	t.Helper()
	p := f.registry.SeedPromotion(repository.Promotion{
		EnvironmentID: "env-prod", EnvironmentKey: "prod", TargetKey: "chart:" + f.chart.ChartID,
		Kind: repository.ArtifactKindChart, ChartID: f.chart.ChartID, Version: "v0.6.31",
		State: repository.PromotionStateActive, ValidFrom: sweepT0.Add(-10 * time.Second),
	})
	for _, e := range []repository.PromotionSyncEvent{
		{Source: repository.PromotionSyncEventSourceRefreshTriggered, OccurredAt: sweepT0},
		{Source: repository.PromotionSyncEventSourcePollObserved, SyncStatus: "Synced", HealthStatus: "Healthy", OperationPhase: "Succeeded",
			SyncRevision: "0.6.30", OperationRevision: "0.6.30", OccurredAt: sweepT0.Add(time.Second)},
		{Source: repository.PromotionSyncEventSourcePollObserved, SyncStatus: "Synced", HealthStatus: "Progressing", OperationPhase: "Succeeded",
			SyncRevision: "0.6.31", OperationRevision: "0.6.31", OccurredAt: sweepT0.Add(15 * time.Second)},
	} {
		e.PromotionID = p.PromotionID
		_, err := f.registry.Promotions().RecordSyncEvent(t.Context(), e)
		require.NoError(t, err)
	}
	return p.PromotionID
}

func argoBody(sync, health, phase, rev string) string {
	return `{"status":{"sync":{"status":"` + sync + `","revision":"` + rev + `"},"health":{"status":"` + health +
		`"},"operationState":{"phase":"` + phase + `","syncResult":{"revision":"` + rev + `"}}}}`
}

// TestSyncSweeper_ResolvesPromotionWhosePollDied reproduces the stuck
// promotion: the poll died with its worker after observing Progressing, and
// ArgoCD has since gone Healthy. One sweep must record that observation so
// the promotion's outcome resolves.
func TestSyncSweeper_ResolvesPromotionWhosePollDied(t *testing.T) {
	f := newSweepFixture(t, sweepT0.Add(40*time.Minute), argoBody("Synced", "Healthy", "Succeeded", "0.6.31"))
	promotionID := f.seedStuckPromotion(t)

	before, err := f.registry.Promotions().GetDetails(t.Context(), promotionID)
	require.NoError(t, err)
	require.Equal(t, repository.PromotionSyncOutcomePending, before.Outcome)

	require.Equal(t, 1, f.sweeper.SweepOnce(t.Context()))
	require.Equal(t, "app-registry-app-registry-prod", f.gotApp.Load())

	after, err := f.registry.Promotions().GetDetails(t.Context(), promotionID)
	require.NoError(t, err)
	require.Equal(t, repository.PromotionSyncOutcomeSyncedHealthy, after.Outcome)
	require.Equal(t, "Healthy", after.CurrentHealthStatus)
	require.Equal(t, repository.PromotionSyncEventSourcePollObserved, after.SyncEvents[len(after.SyncEvents)-1].Source)

	// Resolved promotions are not polled again.
	require.Equal(t, 0, f.sweeper.SweepOnce(t.Context()))
	require.Equal(t, int32(1), f.calls.Load())
}

// TestSyncSweeper_UsesArgoApplicationNameOverride proves the sweep targets
// the same Application the writeback did when an override is set.
func TestSyncSweeper_UsesArgoApplicationNameOverride(t *testing.T) {
	f := newSweepFixture(t, sweepT0.Add(40*time.Minute), argoBody("Synced", "Healthy", "Succeeded", "0.6.31"))
	promotionID := f.seedStuckPromotion(t)
	_, err := f.registry.SetChartArgoApplicationNameOverride(t.Context(), f.chart.ChartID, "prod", "legacy-app")
	require.NoError(t, err)

	require.Equal(t, 1, f.sweeper.SweepOnce(t.Context()))
	require.Equal(t, "legacy-app", f.gotApp.Load())
	d, err := f.registry.Promotions().GetDetails(t.Context(), promotionID)
	require.NoError(t, err)
	require.Equal(t, repository.PromotionSyncOutcomeSyncedHealthy, d.Outcome)
}

// TestSyncSweeper_LeavesLivePollAlone proves a promotion whose last sync
// event is inside QuietFor is not touched: a live poll may still own it.
func TestSyncSweeper_LeavesLivePollAlone(t *testing.T) {
	f := newSweepFixture(t, sweepT0.Add(5*time.Minute), argoBody("Synced", "Healthy", "Succeeded", "0.6.31"))
	f.seedStuckPromotion(t)

	require.Equal(t, 0, f.sweeper.SweepOnce(t.Context()))
	require.Equal(t, int32(0), f.calls.Load())
}

// TestSyncSweeper_UnchangedObservationWritesNothing proves a still-
// Progressing app does not grow the sync history on every pass.
func TestSyncSweeper_UnchangedObservationWritesNothing(t *testing.T) {
	f := newSweepFixture(t, sweepT0.Add(40*time.Minute), argoBody("Synced", "Progressing", "Succeeded", "0.6.31"))
	promotionID := f.seedStuckPromotion(t)

	require.Equal(t, 0, f.sweeper.SweepOnce(t.Context()))
	require.Equal(t, int32(1), f.calls.Load())
	events, err := f.registry.Promotions().ListSyncEvents(t.Context(), promotionID)
	require.NoError(t, err)
	require.Len(t, events, 3)
}

// TestSyncSweeper_SkipsIneligiblePromotions covers every promotion the
// sweep must not poll: too old, no ArgoCD history, already terminal,
// superseded, or not a chart.
func TestSyncSweeper_SkipsIneligiblePromotions(t *testing.T) {
	now := sweepT0.Add(40 * time.Minute)
	f := newSweepFixture(t, now, argoBody("Synced", "Healthy", "Succeeded", "0.6.31"))
	base := repository.Promotion{
		EnvironmentID: "env-prod", EnvironmentKey: "prod", TargetKey: "chart:" + f.chart.ChartID,
		Kind: repository.ArtifactKindChart, ChartID: f.chart.ChartID, Version: "v0.6.31",
		State: repository.PromotionStateActive, ValidFrom: sweepT0,
	}
	progressing := repository.PromotionSyncEvent{Source: repository.PromotionSyncEventSourcePollObserved,
		SyncStatus: "Synced", HealthStatus: "Progressing", OperationPhase: "Succeeded", SyncRevision: "0.6.31", OperationRevision: "0.6.31", OccurredAt: sweepT0}
	healthy := progressing
	healthy.HealthStatus = "Healthy"

	seed := func(p repository.Promotion, events ...repository.PromotionSyncEvent) {
		p = f.registry.SeedPromotion(p)
		for _, e := range events {
			e.PromotionID = p.PromotionID
			_, err := f.registry.Promotions().RecordSyncEvent(t.Context(), e)
			require.NoError(t, err)
		}
	}

	tooOld := base
	tooOld.ValidFrom = now.Add(-DefaultSyncSweepMaxAge - time.Hour)
	seed(tooOld, progressing)
	seed(base) // no sync history
	seed(base, healthy)
	superseded := base
	supersededAt := now
	superseded.ValidTo = &supersededAt
	seed(superseded, progressing)
	image := base
	image.Kind, image.ChartID, image.AppID, image.TargetKey = repository.ArtifactKindImage, "", "app-1", "image:app-1"
	seed(image, progressing)

	require.Equal(t, 0, f.sweeper.SweepOnce(t.Context()))
	require.Equal(t, int32(0), f.calls.Load())
}

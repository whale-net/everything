package main

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/matrix"
)

// environmentStateFanoutTimeout bounds the N concurrent GetEnvironmentState
// calls the deployments matrix fans out (one per environment, FR-7/NFR-5) so
// one slow/hung environment can't hang the whole screen. A per-environment
// failure inside this window still renders — see matrix.ColumnResult.Err and
// buildDeploymentMatrix below — it is never silently treated as "nothing
// deployed".
const environmentStateFanoutTimeout = 8 * time.Second

// buildDeploymentMatrix loads everything screens 01 (dashboard) and 10
// (deployments) need: every environment, every PROMOTABLE/VIA_CHART
// identity, and — fanned out concurrently, one call per environment — the
// state of each environment at instant `at` (0 == current state, via
// GetEnvironmentState's own at=0 "current" semantics).
func (app *App) buildDeploymentMatrix(ctx context.Context, at int64) (*matrix.Matrix, error) {
	envResp, err := app.registry.Environment.ListEnvironments(ctx, &pb.ListEnvironmentsRequest{})
	if err != nil {
		return nil, fmt.Errorf("ListEnvironments: %w", err)
	}
	environments := envResp.GetEnvironments()

	chartsResp, err := app.registry.App.ListCharts(ctx, &pb.ListChartsRequest{})
	if err != nil {
		return nil, fmt.Errorf("ListCharts: %w", err)
	}
	appsResp, err := app.registry.App.ListApps(ctx, &pb.ListAppsRequest{})
	if err != nil {
		return nil, fmt.Errorf("ListApps: %w", err)
	}

	columns := app.fetchEnvironmentColumns(ctx, environments, at)

	m := matrix.Build(chartsResp.GetCharts(), appsResp.GetApps(), environments, columns)
	m.AsOf = at
	app.applyFirmwareRatchets(ctx, m)
	return m, nil
}

// applyFirmwareRatchets annotates firmware cells that sit below the prod
// anti-rollback ratchet. A history lookup failure only drops the badge.
func (app *App) applyFirmwareRatchets(ctx context.Context, m *matrix.Matrix) {
	for _, row := range m.Rows {
		if row.Kind != matrix.RowKindStandaloneFirmware {
			continue
		}
		promos, err := app.listPromotionHistory(ctx, row.FullName)
		if err != nil {
			log.Printf("ListPromotions(%q) for ratchet badge failed: %v", row.FullName, err)
			continue
		}
		matrix.ApplyFirmwareRatchet(row.Cells, promos)
	}
}

// listPromotionHistory returns every promotion (current and superseded,
// all environments) recorded for owner.
func (app *App) listPromotionHistory(ctx context.Context, owner string) ([]*pb.Promotion, error) {
	var out []*pb.Promotion
	token := ""
	for {
		resp, err := app.registry.Promotion.ListPromotions(ctx, &pb.ListPromotionsRequest{
			OwnerFullName:  owner,
			IncludeHistory: true,
			Page:           &pb.PageRequest{PageToken: token},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, resp.GetPromotions()...)
		token = resp.GetPage().GetNextPageToken()
		if token == "" {
			return out, nil
		}
	}
}

// fetchEnvironmentColumns fans out one GetEnvironmentState call per
// environment, concurrently, bounded by environmentStateFanoutTimeout — the
// shared read primitive behind buildDeploymentMatrix (screens 01/10) and the
// apps catalog / app detail (screens 20/11, see apps_data.go), so both stay
// unable to disagree about what's promoted where and neither re-derives its
// own fanout/timeout/error-shape policy.
func (app *App) fetchEnvironmentColumns(ctx context.Context, environments []*pb.Environment, at int64) map[string]matrix.ColumnResult {
	fetchCtx, cancel := context.WithTimeout(ctx, environmentStateFanoutTimeout)
	defer cancel()

	columns := make(map[string]matrix.ColumnResult, len(environments))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, env := range environments {
		env := env
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := app.registry.Promotion.GetEnvironmentState(fetchCtx, &pb.GetEnvironmentStateRequest{
				EnvironmentKey: env.GetKey(),
				At:             at,
			})
			result := matrix.ColumnResult{Env: env, Resp: resp, Err: err}
			mu.Lock()
			columns[env.GetKey()] = result
			mu.Unlock()
		}()
	}
	wg.Wait()
	return columns
}

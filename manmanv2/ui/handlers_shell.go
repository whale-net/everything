package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// maxJumpResults caps the jump box's dropdown.
const maxJumpResults = 20

// shellNow is the clock behind "today" in the sidebar badges.
var shellNow = time.Now

// handleShellSearch serves GET /shell/search?q=: the top bar's jump results.
// A plain (non-htmx) submit opens the first match, or the Games tree.
func (app *App) handleShellSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	admin := components.HasAdminRole(htmxauth.GetUser(r.Context()))
	results := app.jumpSearch(r.Context(), query, admin)
	if r.Header.Get("HX-Request") == "" {
		target := components.GamesTreeURL("")
		if len(results) > 0 {
			target = results[0].URL
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if err := components.JumpResults(query, results).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering jump results: %v", err)
	}
}

// handleShellStatus serves GET /shell/status: top-bar counts plus
// out-of-band sidebar badges.
func (app *App) handleShellStatus(w http.ResponseWriter, r *http.Request) {
	admin := components.HasAdminRole(htmxauth.GetUser(r.Context()))
	status := app.buildShellStatus(r.Context(), admin)
	w.Header().Set("Content-Type", "text/html")
	if err := components.ShellStatusFragment(status).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering shell status: %v", err)
	}
}

// jumpSearch reads the fleet lists and matches query against them. A failed
// list drops only its own kind of result.
func (app *App) jumpSearch(ctx context.Context, query string, admin bool) []components.JumpResult {
	if query == "" {
		return nil
	}
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		log.Printf("WARNING: jump search: failed to list games: %v", err)
	}
	configs, err := app.grpc.ListGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: jump search: failed to list game configs: %v", err)
	}
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: jump search: failed to list deployments: %v", err)
	}
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: jump search: failed to list servers: %v", err)
	}
	return matchJumpResults(query, admin, games, configs, deployments, servers)
}

// matchJumpResults finds games, configs and deployments by name, and (for
// Admins only, since only they can open the Servers page) servers by name or
// address. Matching is case-insensitive substring; results are grouped by
// kind and sorted by name within each.
func matchJumpResults(
	query string,
	admin bool,
	games []*manmanpb.Game,
	configs []*manmanpb.GameConfig,
	deployments []*manmanpb.ServerGameConfig,
	servers []*manmanpb.Server,
) []components.JumpResult {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	match := func(fields ...string) bool {
		for _, f := range fields {
			if f != "" && strings.Contains(strings.ToLower(f), q) {
				return true
			}
		}
		return false
	}

	gameByID := make(map[int64]*manmanpb.Game, len(games))
	for _, g := range games {
		gameByID[g.GetGameId()] = g
	}
	configByID := make(map[int64]*manmanpb.GameConfig, len(configs))
	for _, c := range configs {
		configByID[c.GetConfigId()] = c
	}
	serverByID := make(map[int64]*manmanpb.Server, len(servers))
	for _, s := range servers {
		serverByID[s.GetServerId()] = s
	}

	var gameHits, configHits, deploymentHits, serverHits []components.JumpResult
	for _, g := range games {
		if match(g.GetName()) {
			gameHits = append(gameHits, components.JumpResult{
				Kind: components.JumpGame, Name: g.GetName(), URL: components.GamePageURL(g.GetGameId()),
			})
		}
	}
	for _, c := range configs {
		if match(c.GetName()) {
			configHits = append(configHits, components.JumpResult{
				Kind:    components.JumpConfig,
				Name:    c.GetName(),
				Context: gameByID[c.GetGameId()].GetName(),
				URL:     components.ConfigPageURL(c.GetGameId(), c.GetConfigId()),
			})
		}
	}
	for _, d := range deployments {
		cfg := configByID[d.GetGameConfigId()]
		srv := serverByID[d.GetServerId()]
		if !match(cfg.GetName(), srv.GetName()) {
			continue
		}
		deploymentHits = append(deploymentHits, components.JumpResult{
			Kind:    components.JumpDeployment,
			Name:    deploymentJumpName(cfg, srv, d.GetServerGameConfigId()),
			Context: gameByID[cfg.GetGameId()].GetName(),
			URL:     components.DeploymentPageURL(d.GetServerGameConfigId()),
		})
	}
	if admin {
		for _, s := range servers {
			if match(s.GetName(), s.GetHostPublicAddress()) {
				serverHits = append(serverHits, components.JumpResult{
					Kind:    components.JumpServer,
					Name:    s.GetName(),
					Context: s.GetHostPublicAddress(),
					URL:     components.ServersURL(s.GetServerId()),
				})
			}
		}
	}

	var out []components.JumpResult
	for _, group := range [][]components.JumpResult{gameHits, configHits, deploymentHits, serverHits} {
		sort.SliceStable(group, func(i, j int) bool {
			return strings.ToLower(group[i].Name) < strings.ToLower(group[j].Name)
		})
		out = append(out, group...)
	}
	if len(out) > maxJumpResults {
		out = out[:maxJumpResults]
	}
	return out
}

// deploymentJumpName names a deployment "<config> on <server>", falling back
// to its id when either side is unknown.
func deploymentJumpName(cfg *manmanpb.GameConfig, srv *manmanpb.Server, sgcID int64) string {
	configName, serverName := cfg.GetName(), srv.GetName()
	switch {
	case configName != "" && serverName != "":
		return configName + " on " + serverName
	case configName != "":
		return configName
	case serverName != "":
		return "Deployment on " + serverName
	}
	return fmt.Sprintf("Deployment %d", sgcID)
}

// buildShellStatus reads the fleet lists behind the top-bar counts and
// sidebar badges concurrently. A failed read leaves its own counts at zero.
func (app *App) buildShellStatus(ctx context.Context, admin bool) components.ShellStatus {
	var (
		wg          sync.WaitGroup
		deployments []*manmanpb.ServerGameConfig
		sessions    []*manmanpb.Session
		crashed     []*manmanpb.Session
		failed      []*manmanpb.Backup
		servers     []*manmanpb.Server
	)
	run := func(what string, fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				log.Printf("WARNING: shell status: failed to %s: %v", what, err)
			}
		}()
	}
	run("list deployments", func() (err error) {
		deployments, err = app.grpc.ListServerGameConfigs(ctx, 0)
		return err
	})
	run("list sessions", func() (err error) {
		sessions, err = app.grpc.ListSessions(ctx, false)
		return err
	})
	run("list crashed sessions", func() (err error) {
		crashed, err = app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{
			StatusFilter: []string{"crashed"},
			PageSize:     100,
		})
		return err
	})
	run("list failed backup runs", func() error {
		resp, err := app.grpc.ListBackups(ctx, BackupListFilter{Status: "failed", PageSize: 100})
		failed = resp.GetBackups()
		return err
	})
	if admin {
		run("list servers", func() (err error) {
			servers, err = app.grpc.ListServers(ctx)
			return err
		})
	}
	wg.Wait()
	return assembleShellStatus(shellNow(), admin, deployments, sessions, crashed, failed, servers)
}

// assembleShellStatus applies the badge rules: deployment counts from each
// deployment's latest session (crashed = the Games tree's needs-attention
// set), sessions that crashed today, backup runs that failed today, and
// offline hosts for Admins only.
func assembleShellStatus(
	now time.Time,
	admin bool,
	deployments []*manmanpb.ServerGameConfig,
	sessions []*manmanpb.Session,
	crashedSessions []*manmanpb.Session,
	failedBackups []*manmanpb.Backup,
	servers []*manmanpb.Server,
) components.ShellStatus {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location()).Unix()

	var st components.ShellStatus
	bySGC := make(map[int64][]*manmanpb.Session)
	for _, s := range sessions {
		bySGC[s.GetServerGameConfigId()] = append(bySGC[s.GetServerGameConfigId()], s)
	}
	for _, dep := range deployments {
		latest := components.LatestSession(bySGC[dep.GetServerGameConfigId()])
		row := pages.TreeDeploymentRow{Status: pages.TreeDeploymentStatus(latest)}
		switch {
		case row.Status == "running":
			st.RunningDeployments++
		case row.NeedsAttention():
			st.CrashedDeployments++
		}
	}
	for _, s := range crashedSessions {
		if s.GetStatus() != "crashed" {
			continue
		}
		at := s.GetEndedAt()
		if at == 0 {
			at = s.GetStartedAt()
		}
		if at >= today {
			st.CrashedSessions++
		}
	}
	for _, b := range failedBackups {
		if b.GetStatus() == "failed" && b.GetCreatedAt() >= today {
			st.FailedBackupRuns++
		}
	}
	if admin {
		st.ShowServers = true
		for _, s := range servers {
			if s.GetStatus() == "offline" {
				st.OfflineHosts++
			}
		}
	}
	return st
}

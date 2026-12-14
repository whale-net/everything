package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleGamesTree renders GET /games: the Games tree, narrowed by ?filter=,
// with the quick look for ?sel=. pane=1 (the tree's htmx row selection)
// returns only the quick look pane; live=1 returns the out-of-band row
// refresh the tree polls for.
func (app *App) handleGamesTree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sel := pages.ParseTreeSelection(q.Get("sel"))
	filter := pages.ParseGamesFilter(q.Get("filter"))
	live := q.Get(pages.GamesTreeLiveParam) == "1"
	if live {
		// The poller's own URL carries no selection; the page's does.
		sel = currentTreeSelection(r)
	}
	pane := q.Get("pane") == "1"
	if pane && q.Get("filter") == "" {
		// Rows render without the tree's filter; the page URL carries it.
		filter = pages.ParseGamesFilter(currentTreeQuery(r).Get("filter"))
	}
	data, err := app.buildGamesTreeData(r, sel, filter, !live)
	if err != nil {
		log.Printf("Error building games tree: %v", err)
		if live || pane {
			writeHTMXError(w, r, http.StatusBadGateway, "Couldn't load the games list. Try again shortly.")
			return
		}
		http.Error(w, "Failed to fetch games", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	switch {
	case live:
		if err := pages.GamesTreeLive(data).Render(r.Context(), w); err != nil {
			log.Printf("Error rendering games tree refresh: %v", err)
		}
		return
	case pane:
		w.Header().Set("HX-Push-Url", pages.GamesTreeSelURL(sel.Key(), filter))
		if err := pages.QuickLookPane(data.QuickLook).Render(r.Context(), w); err != nil {
			log.Printf("Error rendering quick look: %v", err)
		}
		return
	}
	if err := RenderTempl(w, r, "Games", pages.GamesTreePage(data)); err != nil {
		log.Printf("Error rendering games tree: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// currentTreeQuery is the query of the page an htmx request came from
// (HX-Current-URL), falling back to the request's own query.
func currentTreeQuery(r *http.Request) url.Values {
	if cur := r.Header.Get("HX-Current-URL"); cur != "" {
		if u, err := url.Parse(cur); err == nil {
			return u.Query()
		}
	}
	return r.URL.Query()
}

// currentTreeSelection is the selection of the page an htmx request came from.
func currentTreeSelection(r *http.Request) pages.TreeSelection {
	return pages.ParseTreeSelection(currentTreeQuery(r).Get("sel"))
}

// handleRootRedirect sends "/" to the Games tree; any other unmatched path is 404.
func (app *App) handleRootRedirect(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, components.GamesTreeURL(""), http.StatusFound)
}

// isGamesTreeAction reports whether a mutation was posted from the Games
// tree, either a tree row or the quick look pane.
func isGamesTreeAction(r *http.Request) bool {
	from := r.FormValue("from")
	return from == pages.GamesTreeFrom || from == pages.GamesTreeRowFrom
}

// renderGamesTreeAfterAction reports a deployment action taken from the
// Games tree. A tree row gets its refreshed rows out of band plus a toast;
// the quick look gets the workspace back with the deployment selected.
func (app *App) renderGamesTreeAfterAction(w http.ResponseWriter, r *http.Request, sgcID int64, notice, actionErr string) {
	if r.FormValue("from") == pages.GamesTreeRowFrom && isHTMXRequest(r) {
		app.renderGamesTreeRowsAfterAction(w, r, notice, actionErr)
		return
	}
	app.renderGamesTreeWithSelection(w, r, pages.TreeSelection{Kind: components.LevelDeployment, ID: sgcID}, notice, actionErr)
}

// renderGamesTreeRowsAfterAction answers a tree row action without swapping
// the tree: failures are an error toast, success a toast plus the live
// refresh so the row shows its new status straight away.
func (app *App) renderGamesTreeRowsAfterAction(w http.ResponseWriter, r *http.Request, notice, actionErr string) {
	if actionErr != "" {
		writeHTMXError(w, r, http.StatusConflict, actionErr)
		return
	}
	cur := currentTreeQuery(r)
	data, err := app.buildGamesTreeData(r, pages.ParseTreeSelection(cur.Get("sel")), pages.ParseGamesFilter(cur.Get("filter")), false)
	setToast(w, toastSuccess, notice)
	if err != nil {
		// The action went through; the next poll picks up the new status.
		log.Printf("WARNING: games tree refresh after row action failed: %v", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if err := pages.GamesTreeLive(data).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering games tree rows after action: %v", err)
	}
}

// renderGamesTreeWithSelection swaps the Games workspace back with sel
// selected and a success toast; a failure is an error toast with no swap.
// Without htmx it redirects to the tree.
func (app *App) renderGamesTreeWithSelection(w http.ResponseWriter, r *http.Request, sel pages.TreeSelection, notice, actionErr string) {
	if !isHTMXRequest(r) {
		http.Redirect(w, r, pages.GamesTreeSelURL(sel.Key(), pages.ParseGamesFilter(r.FormValue("filter"))), http.StatusSeeOther)
		return
	}
	if actionErr != "" {
		writeHTMXError(w, r, http.StatusConflict, actionErr)
		return
	}
	filter := pages.ParseGamesFilter(currentTreeQuery(r).Get("filter"))
	data, err := app.buildGamesTreeData(r, sel, filter, true)
	if err != nil {
		log.Printf("Error building games tree after action on %s: %v", sel.Key(), err)
		writeHTMXError(w, r, http.StatusBadGateway, "Done, but couldn't reload the games list. Refresh the page.")
		return
	}
	if notice != "" {
		setToast(w, toastSuccess, notice)
	}
	w.Header().Set("Content-Type", "text/html")
	w.Header().Set("HX-Push-Url", pages.GamesTreeSelURL(sel.Key(), filter))
	if err := pages.GamesWorkspace(data).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering games workspace: %v", err)
	}
}

// buildGamesTreeData builds the tree and the quick look; withDetail also
// loads the pane's per-selection detail (skipped by the live row refresh).
func (app *App) buildGamesTreeData(r *http.Request, sel pages.TreeSelection, filter pages.GamesFilter, withDetail bool) (pages.GamesTreeData, error) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)
	layout, err := app.buildTemplLayoutData(r, "Games", "games", user, nil)
	if err != nil {
		return pages.GamesTreeData{}, fmt.Errorf("layout: %w", err)
	}
	games, servers, err := app.buildGamesTree(ctx)
	if err != nil {
		return pages.GamesTreeData{}, err
	}
	q := pages.ResolveQuickLook(games, sel)
	q.Servers = servers
	q.Filter = filter
	q.Fleet = quickLookFleet(games, servers)
	if withDetail {
		q.Detail = app.loadQuickLookDetail(ctx, q)
	}
	return pages.GamesTreeData{
		Workspace:  components.WorkspaceData{Layout: layout, Active: components.SectionGames},
		Games:      pages.FilterGamesTree(games, filter),
		Filter:     filter,
		Counts:     pages.CountGamesTree(games),
		TotalGames: len(games),
		Selection:  sel,
		QuickLook:  q,
	}, nil
}

// buildGamesTree joins games, configs, deployments, servers, sessions and
// backup schedules from fleet-wide list calls into sorted tree rows. Only
// ListGames is required; the rest degrade to an emptier tree.
func (app *App) buildGamesTree(ctx context.Context) ([]pages.TreeGameRow, []*manmanpb.Server, error) {
	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list games: %w", err)
	}
	configs, err := app.grpc.ListGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list game configs: %v", err)
	}
	deployments, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list deployments: %v", err)
	}
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list servers: %v", err)
	}
	sessions, err := app.grpc.ListSessions(ctx, false)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list sessions: %v", err)
	}
	backups, err := app.grpc.ListBackupConfigItems(ctx)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list backup configs: %v", err)
	}
	patches, err := app.grpc.ListDeploymentPatches(ctx)
	if err != nil {
		log.Printf("WARNING: games tree: failed to list deployment overrides: %v", err)
	}
	rows := assembleGamesTree(games, configs, deployments, servers, sessions, backups)
	applyOverrideCounts(rows, patches)
	sort.Slice(servers, func(i, j int) bool { return servers[i].GetName() < servers[j].GetName() })
	return rows, servers, nil
}

// assembleGamesTree is the in-memory join behind buildGamesTree.
func assembleGamesTree(
	games []*manmanpb.Game,
	configs []*manmanpb.GameConfig,
	deployments []*manmanpb.ServerGameConfig,
	servers []*manmanpb.Server,
	sessions []*manmanpb.Session,
	backups []*manmanpb.BackupConfigListItem,
) []pages.TreeGameRow {
	serverByID := make(map[int64]*manmanpb.Server, len(servers))
	for _, s := range servers {
		serverByID[s.GetServerId()] = s
	}
	sessionsBySGC := make(map[int64][]*manmanpb.Session)
	for _, s := range sessions {
		sessionsBySGC[s.GetServerGameConfigId()] = append(sessionsBySGC[s.GetServerGameConfigId()], s)
	}
	backupsByConfig := make(map[int64][]pages.TreeBackupOption)
	for _, b := range backups {
		if b.GetConfig() == nil {
			continue
		}
		backupsByConfig[b.GetGameConfigId()] = append(backupsByConfig[b.GetGameConfigId()], pages.TreeBackupOption{
			BackupConfigID: b.GetConfig().GetBackupConfigId(),
			Label:          b.GetVolumeName(),
		})
	}
	depsByConfig := make(map[int64][]pages.TreeDeploymentRow)
	for _, d := range deployments {
		latest := components.LatestSession(sessionsBySGC[d.GetServerGameConfigId()])
		server := serverByID[d.GetServerId()]
		depsByConfig[d.GetGameConfigId()] = append(depsByConfig[d.GetGameConfigId()], pages.TreeDeploymentRow{
			Deployment: d,
			Server:     server,
			Latest:     latest,
			Status:     pages.TreeDeploymentStatus(latest),
			Actions:    components.ComputeDeploymentActions(latest),
			Connect:    components.BuildConnectAddressView(server.GetHostPublicAddress(), d.GetPortBindings()),
		})
	}
	configsByGame := make(map[int64][]pages.TreeConfigRow)
	for _, c := range configs {
		configsByGame[c.GetGameId()] = append(configsByGame[c.GetGameId()], pages.TreeConfigRow{
			Config:      c,
			Deployments: depsByConfig[c.GetConfigId()],
			Backups:     backupsByConfig[c.GetConfigId()],
		})
	}
	rows := make([]pages.TreeGameRow, 0, len(games))
	for _, g := range games {
		rows = append(rows, pages.TreeGameRow{Game: g, Configs: configsByGame[g.GetGameId()]})
	}
	pages.SortGamesTree(rows)
	return rows
}

// ListDeploymentPatches lists every deployment-level configuration patch
// fleet-wide in one call.
func (c *ControlClient) ListDeploymentPatches(ctx context.Context) ([]*manmanpb.ConfigurationPatch, error) {
	level := manman.PatchLevelServerGameConfig
	resp, err := c.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{PatchLevel: &level})
	if err != nil {
		return nil, err
	}
	return resp.GetPatches(), nil
}

// overrideCount is how many settings one deployment-level patch overrides:
// each key of an env (properties) patch, or one per file patch.
func overrideCount(p *manmanpb.ConfigurationPatch) int {
	if p.GetPatchFormat() == manman.PatchFormatProperties {
		return len(parsePropertiesContent(p.GetPatchContent()))
	}
	return 1
}

// applyOverrideCounts sets each deployment row's OverrideCount from the
// fleet's deployment-level patches.
func applyOverrideCounts(games []pages.TreeGameRow, patches []*manmanpb.ConfigurationPatch) {
	counts := make(map[int64]int)
	for _, p := range patches {
		counts[p.GetEntityId()] += overrideCount(p)
	}
	for gi := range games {
		for ci := range games[gi].Configs {
			deps := games[gi].Configs[ci].Deployments
			for di := range deps {
				deps[di].OverrideCount = counts[deps[di].ID()]
			}
		}
	}
}

// quickLookFleet is the fleet summary behind the empty pane's stat tiles.
func quickLookFleet(games []pages.TreeGameRow, servers []*manmanpb.Server) pages.QuickLookFleet {
	counts := pages.CountGamesTree(games)
	f := pages.QuickLookFleet{Running: counts.Running, Attention: counts.Attention, ServersTotal: len(servers)}
	for _, s := range servers {
		if s.GetStatus() == "online" {
			f.ServersOnline++
		}
	}
	return f
}

// loadQuickLookDetail fetches what the pane shows beyond the tree rows for
// the selection's levels. Every part degrades to empty with a warning.
func (app *App) loadQuickLookDetail(ctx context.Context, q pages.QuickLookData) pages.QuickLookDetail {
	var d pages.QuickLookDetail
	switch {
	case !q.Found():
		return d
	case q.Deployment != nil:
		d.Config = app.quickLookConfigDetail(ctx, *q.Config)
		d.Deployment = app.quickLookDeploymentDetail(ctx, *q.Config, *q.Deployment)
	case q.Config != nil:
		d.Config = app.quickLookConfigDetail(ctx, *q.Config)
	default:
		d.Game = app.quickLookGameDetail(ctx, q.Game.ID())
	}
	return d
}

// quickLookGameDetail counts the game's default env, enabled commands and
// Workshop libraries.
func (app *App) quickLookGameDetail(ctx context.Context, gameID int64) pages.QuickLookGameDetail {
	var d pages.QuickLookGameDetail
	if resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID}); err != nil {
		log.Printf("WARNING: quick look game %d: list configuration strategies: %v", gameID, err)
	} else if env := findEnvStrategy(resp.GetStrategies()); env != nil {
		d.DefaultEnvCount = len(parsePropertiesContent(env.GetBaseTemplate()))
	}
	if actions, err := app.grpc.ListActionDefinitions(ctx, &gameID, nil, nil); err != nil {
		log.Printf("WARNING: quick look game %d: list actions: %v", gameID, err)
	} else {
		for _, a := range actions {
			if a.GetEnabled() {
				d.CommandCount++
			}
		}
	}
	if libs, err := app.grpc.ListLibraries(ctx, quickLookLibraryLimit, 0, gameID); err != nil {
		log.Printf("WARNING: quick look game %d: list libraries: %v", gameID, err)
	} else {
		d.LibraryCount = len(libs)
	}
	return d
}

// quickLookLibraryLimit bounds the game's library count read.
const quickLookLibraryLimit = 500

// quickLookConfigDetail loads what every deployment of the config inherits.
func (app *App) quickLookConfigDetail(ctx context.Context, c pages.TreeConfigRow) pages.QuickLookConfigDetail {
	cfg := c.Config
	configID, gameID := cfg.GetConfigId(), cfg.GetGameId()
	d := pages.QuickLookConfigDetail{
		Args:         cfg.GetArgsTemplate(),
		OverrideKeys: map[int64][]string{},
	}
	if d.Args == "" {
		d.Args = strings.Join(cfg.GetCommand(), " ")
	}
	var bindings []*manmanpb.PortBinding
	for _, dep := range c.Deployments {
		bindings = append(bindings, dep.Deployment.GetPortBindings()...)
	}
	d.ContainerPorts = containerPortRanges(bindings)

	var envStrategy *manmanpb.ConfigurationStrategy
	envKeys := map[string]bool{}
	for k := range cfg.GetEnvTemplate() {
		envKeys[k] = true
	}
	if resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID}); err != nil {
		log.Printf("WARNING: quick look config %d: list configuration strategies: %v", configID, err)
	} else if envStrategy = findEnvStrategy(resp.GetStrategies()); envStrategy != nil {
		for k := range parsePropertiesContent(envStrategy.GetBaseTemplate()) {
			envKeys[k] = true
		}
	}
	d.EnvCount = len(envKeys)

	if vols, err := app.grpc.ListGameConfigVolumes(ctx, configID); err != nil {
		log.Printf("WARNING: quick look config %d: list volumes: %v", configID, err)
	} else {
		for _, v := range vols {
			qv := pages.QuickLookVolume{Name: v.GetName()}
			if cfgs, err := app.grpc.ListBackupConfigs(ctx, v.GetVolumeId()); err != nil {
				log.Printf("WARNING: quick look config %d: list backup configs for volume %d: %v", configID, v.GetVolumeId(), err)
			} else {
				for _, b := range cfgs {
					if b.GetEnabled() && b.GetCadenceMinutes() > 0 && (qv.BackupEveryMinutes == 0 || b.GetCadenceMinutes() < qv.BackupEveryMinutes) {
						qv.BackupEveryMinutes = b.GetCadenceMinutes()
					}
				}
			}
			d.Volumes = append(d.Volumes, qv)
		}
	}

	for _, q := range []struct {
		game, config *int64
		count        *int
	}{{game: &gameID, count: &d.GameCommands}, {config: &configID, count: &d.OwnCommands}} {
		actions, err := app.grpc.ListActionDefinitions(ctx, q.game, q.config, nil)
		if err != nil {
			log.Printf("WARNING: quick look config %d: list actions: %v", configID, err)
			continue
		}
		*q.count = len(actions)
		for _, a := range actions {
			if !a.GetEnabled() {
				d.HiddenCommands++
			}
		}
	}

	if libs, err := app.grpc.ListGameConfigLibraries(ctx, configID); err != nil {
		log.Printf("WARNING: quick look config %d: list libraries: %v", configID, err)
	} else {
		for _, l := range libs {
			ql := pages.QuickLookLibrary{ID: l.GetLibraryId(), Name: l.GetName()}
			if addons, err := app.grpc.GetLibraryAddons(ctx, l.GetLibraryId()); err != nil {
				log.Printf("WARNING: quick look config %d: library %d addons: %v", configID, l.GetLibraryId(), err)
			} else {
				ql.AddonCount = len(addons)
			}
			d.Libraries = append(d.Libraries, ql)
		}
	}

	for _, dep := range c.Deployments {
		var keys []string
		if envStrategy != nil && dep.OverrideCount > 0 {
			patch, err := app.sgcEnvPatchForStrategy(ctx, envStrategy.GetStrategyId(), dep.ID())
			if err != nil {
				log.Printf("WARNING: quick look config %d: env overrides for deployment %d: %v", configID, dep.ID(), err)
			}
			keys = sortedKeys(patch)
		}
		if remapsHostPort(dep.Deployment.GetPortBindings()) {
			keys = append(keys, "its host port")
		}
		if len(keys) > 0 {
			d.OverrideKeys[dep.ID()] = keys
		}
	}
	return d
}

// remapsHostPort reports a binding whose host port differs from its
// container port.
func remapsHostPort(bindings []*manmanpb.PortBinding) bool {
	for _, b := range bindings {
		if b.GetHostPort() != 0 && b.GetHostPort() != b.GetContainerPort() {
			return true
		}
	}
	return false
}

// containerPortRanges renders container ports per protocol with consecutive
// runs collapsed: "2456-2458/udp, 27015/tcp".
func containerPortRanges(bindings []*manmanpb.PortBinding) string {
	byProto := map[string]map[int32]bool{}
	for _, b := range bindings {
		proto := strings.ToLower(portProtocol(b))
		if byProto[proto] == nil {
			byProto[proto] = map[int32]bool{}
		}
		byProto[proto][b.GetContainerPort()] = true
	}
	var out []string
	for _, proto := range sortedKeys(byProto) {
		ports := make([]int32, 0, len(byProto[proto]))
		for p := range byProto[proto] {
			ports = append(ports, p)
		}
		sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
		for i := 0; i < len(ports); {
			j := i
			for j+1 < len(ports) && ports[j+1] == ports[j]+1 {
				j++
			}
			if i == j {
				out = append(out, fmt.Sprintf("%d/%s", ports[i], proto))
			} else {
				out = append(out, fmt.Sprintf("%d-%d/%s", ports[i], ports[j], proto))
			}
			i = j + 1
		}
	}
	return strings.Join(out, ", ")
}

// quickLookLogWindow is how far back the pane reads a session's log tail.
const (
	quickLookLogWindow = 5 * time.Minute
	quickLookLogLines  = 3
)

// quickLookDeploymentDetail loads the deployment's password, console tail,
// last backup, commands and the settings it overrides, reusing the
// Deployment page's loaders.
func (app *App) quickLookDeploymentDetail(ctx context.Context, c pages.TreeConfigRow, dep pages.TreeDeploymentRow) pages.QuickLookDeploymentDetail {
	var d pages.QuickLookDeploymentDetail
	sgc, gc := dep.Deployment, c.Config
	v, err := app.loadDeploymentView(ctx, sgc, gc)
	if err != nil {
		log.Printf("WARNING: quick look deployment %d: %v", dep.ID(), err)
		return d
	}
	d.Password = v.header().Password
	o := app.buildDeploymentOverview(ctx, v, htmxauth.GetUser(ctx))
	d.LiveSessionID = o.LiveSessionID
	d.Commands = o.Commands
	d.CommandsEditURL = o.CommandsEditURL
	if len(o.Backups) > 0 {
		b := o.Backups[0]
		d.LastBackup = &b
	}
	if v.envErr == nil {
		for _, e := range deploymentEnvSettings(v.env, gc.GetGameId(), gc.GetConfigId()) {
			if e.Source == components.SourceDeploymentOverride {
				d.Differs = append(d.Differs, pages.QuickLookDiff{Label: e.Key, Value: e.Value, Source: e.Source})
			}
		}
	}
	for _, b := range sgc.GetPortBindings() {
		if b.GetHostPort() != 0 && b.GetHostPort() != b.GetContainerPort() {
			d.Differs = append(d.Differs, pages.QuickLookDiff{
				Label:  "Host port",
				Value:  fmt.Sprintf("%d/%s", b.GetHostPort(), strings.ToLower(portProtocol(b))),
				Source: components.SourceDeploymentOverride,
			})
		}
	}
	switch s := v.live; {
	case s != nil:
		d.Console = app.sessionLogTail(ctx, s.GetSessionId(), time.Now())
	case v.latest != nil && v.latest.GetEndedAt() > 0:
		if tail := app.sessionLogTail(ctx, v.latest.GetSessionId(), components.UnixTime(v.latest.GetEndedAt())); len(tail) > 0 {
			d.LastLog = tail[len(tail)-1].Message
		}
	}
	return d
}

// sessionLogTail is the last few log lines a session wrote before end.
func (app *App) sessionLogTail(ctx context.Context, sessionID int64, end time.Time) []pages.DeploymentConsoleLine {
	resp, err := app.grpc.GetHistoricalLogs(ctx, &manmanpb.GetHistoricalLogsRequest{
		SessionId:      sessionID,
		StartTimestamp: end.Add(-quickLookLogWindow).Unix(),
		EndTimestamp:   end.Unix(),
	})
	if err != nil {
		log.Printf("WARNING: quick look session %d: log tail: %v", sessionID, err)
		return nil
	}
	return logTail(resp.GetBatches(), quickLookLogLines)
}

// logTail splits log batches into lines and keeps the last n, each stamped
// with its batch's minute.
func logTail(batches []*manmanpb.HistoricalLogBatch, n int) []pages.DeploymentConsoleLine {
	sorted := append([]*manmanpb.HistoricalLogBatch(nil), batches...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetMinuteTimestamp() < sorted[j].GetMinuteTimestamp() })
	var lines []pages.DeploymentConsoleLine
	for _, b := range sorted {
		at := components.UnixTime(b.GetMinuteTimestamp()).Local().Format("15:04")
		for _, l := range strings.Split(b.GetContent(), "\n") {
			if l = strings.TrimRight(l, "\r "); l != "" {
				lines = append(lines, pages.DeploymentConsoleLine{Time: at, Message: l, Level: "info"})
			}
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

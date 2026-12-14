package main

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/envlayers"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// deploymentSessionsPageSize bounds the header's session lookup.
const deploymentSessionsPageSize = 50

// deploymentSessionsTabPageSize is one page of the Sessions tab table.
const deploymentSessionsTabPageSize = 25

// deploymentSessionsMaxPage caps ?page= so a crafted URL can't walk the
// session list unboundedly.
const deploymentSessionsMaxPage = 200

// handleDeploymentPage renders /deployments/{sgcID} in the SPA workspace.
func (app *App) handleDeploymentPage(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		http.Error(w, "Invalid deployment ID", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	sgc, err := app.fetchSGC(ctx, sgcID)
	if err != nil || sgc == nil {
		http.Error(w, "Deployment not found", http.StatusNotFound)
		return
	}
	gc, err := app.fetchGameConfig(ctx, sgc.GetGameConfigId())
	if err != nil || gc == nil {
		http.Error(w, "Deployment config not found", http.StatusNotFound)
		return
	}

	user := htmxauth.GetUser(ctx)
	data, err := app.buildDeploymentPageData(ctx, sgc, gc, deploymentTabFromRequest(r), user)
	if err == nil && data.Tab == pages.DeploymentTabSessions {
		filter, page := deploymentSessionsQuery(r)
		data.Sessions, err = app.deploymentSessions(ctx, sgcID, filter, page)
	}
	if err != nil {
		log.Printf("ERROR: build deployment page %d: %v", sgcID, err)
		http.Error(w, "Failed to load deployment", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{
		Layout: components.LayoutData{Title: data.DisplayName, User: user},
		Active: components.SectionGames,
	}
	if err := RenderTempl(w, r, data.DisplayName, pages.DeploymentPage(data)); err != nil {
		log.Printf("ERROR: render deployment page %d: %v", sgcID, err)
	}
}

// deploymentTabFromRequest reads ?tab=, defaulting to Overview.
func deploymentTabFromRequest(r *http.Request) pages.DeploymentTab {
	switch tab := pages.DeploymentTab(r.URL.Query().Get("tab")); tab {
	case pages.DeploymentTabSettings, pages.DeploymentTabSessions:
		return tab
	}
	return pages.DeploymentTabOverview
}

// deploymentSessionsQuery reads the Sessions tab's ?status= and ?page=,
// falling back to all sessions on page 1.
func deploymentSessionsQuery(r *http.Request) (string, int) {
	q := r.URL.Query()
	filter := q.Get("status")
	if !pages.ValidDeploymentSessionFilter(filter) {
		filter = ""
	}
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	return filter, min(page, deploymentSessionsMaxPage)
}

// deploymentSessions loads one page of the Sessions tab.
func (app *App) deploymentSessions(ctx context.Context, sgcID int64, filter string, page int) (pages.DeploymentSessions, error) {
	var statuses []string
	if filter != "" {
		statuses = []string{filter}
	}
	sessions, page, hasNext, err := app.grpc.ListDeploymentSessionsPage(ctx, sgcID, statuses, page, deploymentSessionsTabPageSize)
	if err != nil {
		return pages.DeploymentSessions{}, err
	}
	return pages.DeploymentSessions{
		Rows:    deploymentSessionRows(sessions),
		Filter:  filter,
		Page:    page,
		HasNext: hasNext,
	}, nil
}

// ListDeploymentSessionsPage lists page (1-based) of a deployment's
// sessions, newest first, following the API's page tokens from the start.
// A page past the end returns the last page; the page served is returned.
func (c *ControlClient) ListDeploymentSessionsPage(ctx context.Context, sgcID int64, statuses []string, page, size int) ([]*manmanpb.Session, int, bool, error) {
	token := ""
	for p := 1; ; p++ {
		resp, err := c.api.ListSessions(ctx, &manmanpb.ListSessionsRequest{
			ServerGameConfigId: sgcID,
			StatusFilter:       statuses,
			PageSize:           int32(size),
			PageToken:          token,
		})
		if err != nil {
			return nil, 0, false, fmt.Errorf("list sessions page %d: %w", p, err)
		}
		next := resp.GetNextPageToken()
		if p >= page || next == "" {
			return resp.GetSessions(), p, next != "", nil
		}
		token = next
	}
}

// deploymentView is what every Deployment page tab and the header share:
// the deployment, where it runs, its sessions and its effective env.
type deploymentView struct {
	sgc      *manmanpb.ServerGameConfig
	gc       *manmanpb.GameConfig
	gameName string
	server   *manmanpb.Server
	sessions []*manmanpb.Session
	latest   *manmanpb.Session
	live     *manmanpb.Session
	env      map[string]envlayers.Entry
	envErr   error
}

func (v *deploymentView) serverName() string {
	if n := v.server.GetName(); n != "" {
		return n
	}
	return fmt.Sprintf("server %d", v.sgc.GetServerId())
}

func (v *deploymentView) displayName() string {
	return fmt.Sprintf("%s on %s", v.gc.GetName(), v.serverName())
}

// loadDeploymentView fetches the game, server, sessions and effective env.
// Only the session list is required; the rest degrade with a warning.
func (app *App) loadDeploymentView(ctx context.Context, sgc *manmanpb.ServerGameConfig, gc *manmanpb.GameConfig) (*deploymentView, error) {
	sgcID := sgc.GetServerGameConfigId()
	v := &deploymentView{sgc: sgc, gc: gc, gameName: fmt.Sprintf("Game %d", gc.GetGameId())}
	if game, err := app.grpc.GetGame(ctx, gc.GetGameId()); err == nil && game != nil {
		v.gameName = game.GetName()
	} else if err != nil {
		log.Printf("WARNING: deployment %d: get game %d: %v", sgcID, gc.GetGameId(), err)
	}
	if resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: sgc.GetServerId()}); err == nil {
		v.server = resp.GetServer()
	} else {
		log.Printf("WARNING: deployment %d: get server %d: %v", sgcID, sgc.GetServerId(), err)
	}
	sessions, err := app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{
		ServerGameConfigId: sgcID,
		PageSize:           deploymentSessionsPageSize,
	})
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	v.sessions = sessions
	v.latest = components.LatestSession(sessions)
	if v.live, err = app.getLiveSession(ctx, sgcID); err != nil {
		log.Printf("WARNING: deployment %d: get live session: %v", sgcID, err)
	}
	v.env, v.envErr = app.resolveDeploymentEnv(ctx, sgc, gc)
	if v.envErr != nil {
		log.Printf("WARNING: deployment %d: resolve env: %v", sgcID, v.envErr)
	}
	return v, nil
}

// header is the shared deployment header for this deployment.
func (v *deploymentView) header() components.DeploymentHeaderData {
	sgcID := v.sgc.GetServerGameConfigId()
	return components.DeploymentHeaderData{
		SGCID: sgcID,
		Path: []components.LevelPathItem{
			{Level: components.LevelGame, Name: v.gameName, URL: components.GamePageURL(v.gc.GetGameId())},
			{Level: components.LevelConfig, Name: v.gc.GetName(), URL: components.ConfigPageURL(v.gc.GetGameId(), v.gc.GetConfigId())},
			{Level: components.LevelDeployment, Name: v.serverName()},
		},
		Name:     v.displayName(),
		Latest:   v.latest,
		Connect:  components.BuildConnectAddressView(v.server.GetHostPublicAddress(), v.sgc.GetPortBindings()),
		Password: deploymentJoinPassword(v.env),
	}
}

// deploymentJoinPassword picks the join password from the effective env:
// the first *PASS/*PASSWORD variable that isn't an admin or RCON secret.
func deploymentJoinPassword(env map[string]envlayers.Entry) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		u := strings.ToUpper(k)
		if !strings.HasSuffix(u, "PASS") && !strings.HasSuffix(u, "PASSWORD") {
			continue
		}
		if strings.Contains(u, "ADMIN") || strings.Contains(u, "RCON") {
			continue
		}
		if val := strings.TrimSpace(env[k].Value); val != "" {
			return val
		}
	}
	return ""
}

// buildDeploymentPageData assembles the Deployment page: header, tabs, and
// the selected tab's content.
func (app *App) buildDeploymentPageData(ctx context.Context, sgc *manmanpb.ServerGameConfig, gc *manmanpb.GameConfig, tab pages.DeploymentTab, user *htmxauth.UserInfo) (pages.DeploymentPageData, error) {
	sgcID := sgc.GetServerGameConfigId()
	gameID := gc.GetGameId()
	configID := gc.GetConfigId()

	v, err := app.loadDeploymentView(ctx, sgc, gc)
	if err != nil {
		return pages.DeploymentPageData{}, err
	}
	header := v.header()
	data := pages.DeploymentPageData{
		Path:        header.Path,
		SGCID:       sgcID,
		GameID:      gameID,
		ConfigID:    configID,
		ConfigName:  gc.GetName(),
		ServerName:  v.serverName(),
		DisplayName: v.displayName(),
		Tab:         tab,
		Header:      header,
	}
	if v.envErr == nil {
		data.Env = deploymentEnvSettings(v.env, gameID, configID)
		data.OverrideCount = pages.DeploymentOverrideCount(data.Env, len(sgc.GetPortBindings()))
	}

	switch tab {
	case pages.DeploymentTabSessions:
		backups, _, err := app.deploymentBackups(ctx, sgcID, configID)
		if err != nil {
			log.Printf("WARNING: deployment page %d: last backup: %v", sgcID, err)
		}
		data.Rail = v.rail(pages.DeploymentOverview{Backups: backups}, user)
		data.Rail.Mods = app.deploymentRailMods(ctx, gameID, sgcID)
		return data, nil
	case pages.DeploymentTabSettings:
		if v.envErr != nil {
			return data, v.envErr
		}
		st, err := app.loadDeploymentSettings(ctx, v)
		if err != nil {
			return data, err
		}
		data.Settings = st.view(st.savedDraft())
		volumes, err := app.deploymentVolumes(ctx, configID)
		if err != nil {
			return data, err
		}
		data.Volumes = volumes
		data.Files = app.deploymentFiles(ctx, sgcID, gameID, configID)
		backups, _, err := app.deploymentBackups(ctx, sgcID, configID)
		if err != nil {
			log.Printf("WARNING: deployment page %d: last backup: %v", sgcID, err)
		}
		data.Rail = v.rail(pages.DeploymentOverview{Backups: backups}, user)
		data.Rail.Mods = app.deploymentRailMods(ctx, gameID, sgcID)
		return data, nil
	}

	data.Overview = app.buildDeploymentOverview(ctx, v, user)
	data.Rail = v.rail(data.Overview, user)
	data.Rail.Mods = app.deploymentRailMods(ctx, gameID, sgcID)
	return data, nil
}

// deploymentOverviewBackups and deploymentOverviewSessions bound the
// Overview tab's recent lists.
const (
	deploymentOverviewBackups  = 3
	deploymentOverviewSessions = 3
)

// buildDeploymentOverview assembles the Overview tab. Every part degrades
// to empty with a warning so one failing RPC never blanks the page.
func (app *App) buildDeploymentOverview(ctx context.Context, v *deploymentView, user *htmxauth.UserInfo) pages.DeploymentOverview {
	sgcID := v.sgc.GetServerGameConfigId()
	o := pages.DeploymentOverview{Sessions: deploymentSessionRows(v.sessions)}
	if len(o.Sessions) > deploymentOverviewSessions {
		o.Sessions = o.Sessions[:deploymentOverviewSessions]
	}
	if v.live != nil {
		o.LiveSessionID = v.live.GetSessionId()
	}
	if components.HasAdminRole(user) {
		o.CommandsEditURL = components.ConfigActionsEditorURL(v.gc.GetGameId(), v.gc.GetConfigId())
	}
	o.Commands = deploymentCommands(app.deploymentActions(ctx, v))

	backups, options, err := app.deploymentBackups(ctx, sgcID, v.gc.GetConfigId())
	if err != nil {
		log.Printf("WARNING: deployment page %d: recent backups: %v", sgcID, err)
	}
	o.Backups, o.BackupOptions = backups, options
	return o
}

// deploymentActions lists the game commands for the live session, or every
// command defined for the deployment's game, config and itself when no
// session is live (shown disabled).
func (app *App) deploymentActions(ctx context.Context, v *deploymentView) []*manmanpb.ActionDefinition {
	sgcID := v.sgc.GetServerGameConfigId()
	if v.live != nil {
		actions, err := app.grpc.GetSessionActions(ctx, v.live.GetSessionId())
		if err != nil {
			log.Printf("WARNING: deployment page %d: get session %d actions: %v", sgcID, v.live.GetSessionId(), err)
		}
		return actions
	}
	gameID, configID := v.gc.GetGameId(), v.gc.GetConfigId()
	var out []*manmanpb.ActionDefinition
	for _, q := range []struct{ game, config, sgc *int64 }{{game: &gameID}, {config: &configID}, {sgc: &sgcID}} {
		actions, err := app.grpc.ListActionDefinitions(ctx, q.game, q.config, q.sgc)
		if err != nil {
			log.Printf("WARNING: deployment page %d: list action definitions: %v", sgcID, err)
			continue
		}
		out = append(out, actions...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].GetDisplayOrder() < out[j].GetDisplayOrder() })
	return out
}

// deploymentBackups lists the deployment's recent backup runs and the
// backup configs "Back up now" can run.
func (app *App) deploymentBackups(ctx context.Context, sgcID, configID int64) ([]pages.DeploymentBackupRow, []pages.DeploymentBackupOption, error) {
	var options []pages.DeploymentBackupOption
	vols, err := app.grpc.ListGameConfigVolumes(ctx, configID)
	if err != nil {
		return nil, nil, fmt.Errorf("list volumes for config %d: %w", configID, err)
	}
	for _, vol := range vols {
		cfgs, err := app.grpc.ListBackupConfigs(ctx, vol.GetVolumeId())
		if err != nil {
			log.Printf("WARNING: deployment %d: list backup configs for volume %d: %v", sgcID, vol.GetVolumeId(), err)
			continue
		}
		for _, c := range cfgs {
			options = append(options, pages.DeploymentBackupOption{BackupConfigID: c.GetBackupConfigId(), Label: vol.GetName()})
		}
	}
	resp, err := app.grpc.ListBackups(ctx, BackupListFilter{ServerGameConfigID: sgcID, PageSize: deploymentOverviewBackups})
	if err != nil {
		return nil, options, fmt.Errorf("list backups: %w", err)
	}
	runs := append([]*manmanpb.Backup(nil), resp.GetBackups()...)
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].GetCreatedAt() > runs[j].GetCreatedAt() })
	if len(runs) > deploymentOverviewBackups {
		runs = runs[:deploymentOverviewBackups]
	}
	rows := make([]pages.DeploymentBackupRow, 0, len(runs))
	for _, b := range runs {
		rows = append(rows, pages.DeploymentBackupRow{
			BackupID:  b.GetBackupId(),
			Status:    b.GetStatus(),
			At:        components.UnixTime(b.GetCreatedAt()),
			SizeBytes: b.GetSizeBytes(),
		})
	}
	return rows, options, nil
}

// rail is the shared deployment rail; the last backup comes from the
// Overview's recent backups.
func (v *deploymentView) rail(o pages.DeploymentOverview, user *htmxauth.UserInfo) components.DeploymentRailData {
	sgcID := v.sgc.GetServerGameConfigId()
	rail := components.DeploymentRailData{
		Status:       pages.TreeDeploymentStatus(v.latest),
		ServerName:   v.serverName(),
		ServerURL:    components.ServersURL(v.sgc.GetServerId()),
		ServerStatus: v.server.GetStatus(),
		ConfigName:   v.gc.GetName(),
		ConfigURL:    components.ConfigPageURL(v.gc.GetGameId(), v.gc.GetConfigId()),
		LiveSession:  v.live,
		Links:        components.DeploymentQuickLinks(sgcID, v.sgc.GetServerId(), v.gc.GetGameId(), v.gc.GetConfigId()),
		User:         user,
	}
	if len(o.Backups) > 0 {
		b := o.Backups[0]
		rail.LastBackup = &components.RailBackup{Status: b.Status, At: b.At, URL: pages.BackupRunSelectURL(b.BackupID)}
	}
	return rail
}

// resolveDeploymentEnv resolves the deployment's effective env with the same
// layers and order the API uses at session start: env_vars base templates,
// the config env template and config-level env patches, then
// deployment-level env patches.
func (app *App) resolveDeploymentEnv(ctx context.Context, sgc *manmanpb.ServerGameConfig, gc *manmanpb.GameConfig) (map[string]envlayers.Entry, error) {
	layers, _, err := app.deploymentEnvLayers(ctx, sgc, gc)
	if err != nil {
		return nil, err
	}
	return envlayers.Resolve(layers)
}

// deploymentEnvLayers returns the env layers in precedence order (game
// default, config, deployment override) and the game's env_vars strategy
// id holding the deployment's overrides (0 when the game has none).
func (app *App) deploymentEnvLayers(ctx context.Context, sgc *manmanpb.ServerGameConfig, gc *manmanpb.GameConfig) ([]envlayers.Layer, int64, error) {
	strategiesResp, err := app.grpc.GetAPI().ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{
		GameId: gc.GetGameId(),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list configuration strategies: %w", err)
	}
	strategies := append([]*manmanpb.ConfigurationStrategy(nil), strategiesResp.GetStrategies()...)
	sort.SliceStable(strategies, func(i, j int) bool { return strategies[i].GetApplyOrder() < strategies[j].GetApplyOrder() })
	// Overrides are written to the first env_vars strategy the API lists
	// (sgcEnvOverridePatch), so its scope carries the overrides' version.
	var envStrategyID int64
	for _, s := range strategiesResp.GetStrategies() {
		if s.GetStrategyType() == manman.StrategyTypeEnvVars {
			envStrategyID = s.GetStrategyId()
			break
		}
	}
	envStrategies := map[int64]bool{}
	var baseContents []string
	for _, s := range strategies {
		if s.GetStrategyType() != manman.StrategyTypeEnvVars {
			continue
		}
		envStrategies[s.GetStrategyId()] = true
		if s.GetBaseTemplate() != "" {
			baseContents = append(baseContents, s.GetBaseTemplate())
		}
	}

	levelContents := func(level string, entityID int64) ([]string, error) {
		if len(envStrategies) == 0 {
			return nil, nil
		}
		resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{
			PatchLevel: &level,
			EntityId:   &entityID,
		})
		if err != nil {
			return nil, fmt.Errorf("list %s env patches: %w", level, err)
		}
		patches := append([]*manmanpb.ConfigurationPatch(nil), resp.GetPatches()...)
		sort.SliceStable(patches, func(i, j int) bool { return patches[i].GetPatchOrder() < patches[j].GetPatchOrder() })
		var contents []string
		for _, p := range patches {
			if envStrategies[p.GetStrategyId()] && p.GetPatchContent() != "" {
				contents = append(contents, p.GetPatchContent())
			}
		}
		return contents, nil
	}
	gcContents, err := levelContents(manman.PatchLevelGameConfig, gc.GetConfigId())
	if err != nil {
		return nil, 0, err
	}
	sgcContents, err := levelContents(manman.PatchLevelServerGameConfig, sgc.GetServerGameConfigId())
	if err != nil {
		return nil, 0, err
	}

	return []envlayers.Layer{
		{Source: envlayers.GameDefault, Contents: baseContents},
		{Source: envlayers.Config, Template: gc.GetEnvTemplate(), Contents: gcContents},
		{Source: envlayers.DeploymentOverride, Contents: sgcContents},
	}, envStrategyID, nil
}

// settingSource maps an envlayers source onto the page's badge source.
func settingSource(src envlayers.Source) components.SettingSource {
	switch src {
	case envlayers.Config:
		return components.SourceConfig
	case envlayers.DeploymentOverride:
		return components.SourceDeploymentOverride
	default:
		return components.SourceGameDefault
	}
}

// configEnvFieldURL links a Config-sourced variable to its field on the
// Config page.
func configEnvFieldURL(gameID, configID int64, key string) string {
	return components.ConfigPageURL(gameID, configID) + "#env-" + key
}

// deploymentEnvSettings turns resolved entries into sorted page rows.
func deploymentEnvSettings(entries map[string]envlayers.Entry, gameID, configID int64) []pages.DeploymentEnvSetting {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]pages.DeploymentEnvSetting, 0, len(keys))
	for _, k := range keys {
		e := entries[k]
		row := pages.DeploymentEnvSetting{Key: k, Value: e.Value, Source: settingSource(e.Source)}
		if e.Source == envlayers.Config {
			row.ConfigURL = configEnvFieldURL(gameID, configID, k)
		}
		out = append(out, row)
	}
	return out
}

// deploymentVolumes lists the config's volumes with their backup configs,
// which drive the per-volume "Back up now" control.
func (app *App) deploymentVolumes(ctx context.Context, configID int64) ([]pages.DeploymentVolume, error) {
	vols, err := app.grpc.ListGameConfigVolumes(ctx, configID)
	if err != nil {
		return nil, fmt.Errorf("list volumes for config %d: %w", configID, err)
	}
	out := make([]pages.DeploymentVolume, 0, len(vols))
	for _, v := range vols {
		dv := pages.DeploymentVolume{
			Name:          v.GetName(),
			VolumeType:    v.GetVolumeType(),
			ContainerPath: v.GetContainerPath(),
			HostSubpath:   v.GetHostSubpath(),
			ReadOnly:      v.GetReadOnly(),
		}
		cfgs, err := app.grpc.ListBackupConfigs(ctx, v.GetVolumeId())
		if err != nil {
			log.Printf("Warning: deployment page: list backup configs for volume %d: %v", v.GetVolumeId(), err)
		}
		for _, c := range cfgs {
			dv.BackupConfigIDs = append(dv.BackupConfigIDs, c.GetBackupConfigId())
		}
		out = append(out, dv)
	}
	return out, nil
}

// deploymentCommands lists enabled game commands with their argument
// fields, sourced from the level that defines each.
func deploymentCommands(actions []*manmanpb.ActionDefinition) []pages.DeploymentCommand {
	out := make([]pages.DeploymentCommand, 0, len(actions))
	for _, a := range actions {
		if !a.GetEnabled() {
			continue
		}
		label := a.GetLabel()
		if label == "" {
			label = a.GetName()
		}
		c := pages.DeploymentCommand{
			ActionID:        a.GetActionId(),
			Label:           label,
			Description:     a.GetDescription(),
			CommandTemplate: a.GetCommandTemplate(),
			Source:          actionSource(a.GetDefinitionLevel()),
			Confirm:         a.GetRequiresConfirmation(),
			Confirmation:    a.GetConfirmationMessage(),
		}
		fields := append([]*manmanpb.ActionInputField(nil), a.GetInputFields()...)
		sort.SliceStable(fields, func(i, j int) bool { return fields[i].GetDisplayOrder() < fields[j].GetDisplayOrder() })
		for _, f := range fields {
			c.Inputs = append(c.Inputs, deploymentCommandInput(a.GetActionId(), f))
		}
		out = append(out, c)
	}
	return out
}

// actionSource maps an action's definition level onto its source badge.
func actionSource(level string) components.SettingSource {
	switch level {
	case "game_config":
		return components.SourceConfig
	case "server_game_config":
		return components.SourceDeploymentOverride
	default:
		return components.SourceGameDefault
	}
}

// deploymentCommandInput maps an action input field onto a shared field.
func deploymentCommandInput(actionID int64, f *manmanpb.ActionInputField) pages.DeploymentCommandInput {
	label := f.GetLabel()
	if label == "" {
		label = f.GetName()
	}
	in := pages.DeploymentCommandInput{
		Kind: f.GetFieldType(),
		Field: components.Field{
			Label:       label,
			Name:        f.GetName(),
			ID:          fmt.Sprintf("command-%d-%s", actionID, f.GetName()),
			Value:       f.GetDefaultValue(),
			Hint:        f.GetHelpText(),
			Placeholder: f.GetPlaceholder(),
			Required:    f.GetRequired(),
		},
	}
	switch in.Kind {
	case "number":
		if f.GetMinValue() != 0 || f.GetMaxValue() != 0 {
			in.Field.Min = strconv.FormatFloat(f.GetMinValue(), 'f', -1, 64)
			in.Field.Max = strconv.FormatFloat(f.GetMaxValue(), 'f', -1, 64)
		}
	case "select", "radio":
		opts := append([]*manmanpb.ActionInputOption(nil), f.GetOptions()...)
		sort.SliceStable(opts, func(i, j int) bool { return opts[i].GetDisplayOrder() < opts[j].GetDisplayOrder() })
		for _, o := range opts {
			l := o.GetLabel()
			if l == "" {
				l = o.GetValue()
			}
			in.Options = append(in.Options, components.SelectOption{Value: o.GetValue(), Label: l})
			if o.GetIsDefault() && in.Field.Value == "" {
				in.Field.Value = o.GetValue()
			}
		}
	case "checkbox":
		in.Checked = f.GetDefaultValue() == "true"
		in.Field.Value = "true"
	}
	return in
}

// deploymentSessionRows formats sessions for the session tables, newest first.
func deploymentSessionRows(sessions []*manmanpb.Session) []pages.DeploymentSessionRow {
	sorted := append([]*manmanpb.Session(nil), sessions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetSessionId() > sorted[j].GetSessionId() })
	out := make([]pages.DeploymentSessionRow, 0, len(sorted))
	for _, s := range sorted {
		out = append(out, pages.DeploymentSessionRow{
			SessionID: s.GetSessionId(),
			Status:    s.GetStatus(),
			Started:   components.UnixTime(s.GetStartedAt()),
			Ended:     components.UnixTime(s.GetEndedAt()),
			ExitCode:  s.GetExitCode(),
		})
	}
	return out
}

// handleDeploymentEnvOverride is POST /deployments/{id}/env/override: sets a
// deployment-level env override for one variable, then returns to Settings.
func (app *App) handleDeploymentEnvOverride(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	app.handleDeploymentEnvWrite(w, r, sgcIDStr, true)
}

// handleDeploymentEnvRevert is POST /deployments/{id}/env/revert: removes a
// variable's deployment-level override so it falls back to config/game.
func (app *App) handleDeploymentEnvRevert(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	app.handleDeploymentEnvWrite(w, r, sgcIDStr, false)
}

func (app *App) handleDeploymentEnvWrite(w http.ResponseWriter, r *http.Request, sgcIDStr string, set bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		http.Error(w, "Invalid deployment ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}
	key := strings.TrimSpace(r.FormValue("key"))
	value := r.FormValue("value")
	if err := validateEnvOverrideKey(key); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if set {
		if err := validateEnvOverrideValue(value); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	sgc, err := app.fetchSGC(ctx, sgcID)
	if err != nil || sgc == nil {
		http.Error(w, "Deployment not found", http.StatusNotFound)
		return
	}
	gc, err := app.fetchGameConfig(ctx, sgc.GetGameConfigId())
	if err != nil || gc == nil {
		http.Error(w, "Deployment config not found", http.StatusNotFound)
		return
	}

	if set {
		err = app.setDeploymentEnvOverride(ctx, gc.GetGameId(), sgcID, key, value)
	} else {
		err = app.removeDeploymentEnvOverride(ctx, gc.GetGameId(), sgcID, key)
	}
	if err != nil {
		log.Printf("ERROR: deployment %d env write %q: %v", sgcID, key, err)
		http.Error(w, "Failed to save override", http.StatusInternalServerError)
		return
	}
	redirectToDeploymentSettings(w, r, sgcID)
}

// handleDeploymentBackupNow is POST /deployments/{id}/backup: triggers a
// backup for one of the deployment's backup configs.
func (app *App) handleDeploymentBackupNow(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		http.Error(w, "Invalid deployment ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}
	backupConfigID, err := strconv.ParseInt(r.FormValue("backup_config_id"), 10, 64)
	if err != nil || backupConfigID <= 0 {
		http.Error(w, "Invalid backup_config_id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	backupID, err := app.grpc.TriggerBackup(ctx, sgcID, backupConfigID)
	if err != nil {
		log.Printf("ERROR: deployment %d trigger backup config %d: %v", sgcID, backupConfigID, err)
		writeHTMXError(w, r, http.StatusInternalServerError, backupTriggerErrorMessage(err))
		return
	}
	log.Printf("INFO: triggered backup %d for deployment %d", backupID, sgcID)
	if isHTMXRequest(r) && r.FormValue("from") == deploymentOverviewFrom {
		app.renderDeploymentRecentBackups(w, r, sgcID, "Backup started.")
		return
	}
	redirectToDeploymentSettings(w, r, sgcID)
}

// deploymentOverviewFrom marks a post from the Overview tab, which swaps
// its card in place instead of redirecting.
const deploymentOverviewFrom = "overview"

// renderDeploymentRecentBackups swaps the Overview's Recent backups card
// with a success toast.
func (app *App) renderDeploymentRecentBackups(w http.ResponseWriter, r *http.Request, sgcID int64, toast string) {
	ctx := r.Context()
	sgc, err := app.fetchSGC(ctx, sgcID)
	if err != nil || sgc == nil {
		writeHTMXError(w, r, http.StatusNotFound, "Deployment not found.")
		return
	}
	o := pages.DeploymentOverview{}
	o.Backups, o.BackupOptions, err = app.deploymentBackups(ctx, sgcID, sgc.GetGameConfigId())
	if err != nil {
		log.Printf("WARNING: deployment %d: recent backups after backup now: %v", sgcID, err)
	}
	setToast(w, toastSuccess, toast)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.DeploymentRecentBackups(sgcID, o).Render(ctx, w); err != nil {
		log.Printf("ERROR: render deployment %d recent backups: %v", sgcID, err)
	}
}

// redirectToDeploymentSettings returns the browser to the Settings tab,
// via HX-Redirect for htmx requests.
func redirectToDeploymentSettings(w http.ResponseWriter, r *http.Request, sgcID int64) {
	target := pages.DeploymentTabURL(sgcID, pages.DeploymentTabSettings)
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// deploymentSettingsState is the saved Settings a draft is shown over and
// diffed against: inherited env, saved overrides with their version, and
// the saved port bindings with the server's port guidance.
type deploymentSettingsState struct {
	sgcID, gameID, configID int64
	serverName, serverURL   string
	inherited               map[string]envlayers.Entry
	saved                   map[string]string
	envStrategyID           int64
	version                 int64
	ports                   []*manmanpb.PortBinding
	portCtx                 *SGCPortContext
}

// deploymentSettingsDraft is the Settings editor's draft: the env
// overrides, the port bindings as typed, and an override being added.
type deploymentSettingsDraft struct {
	overrides map[string]string
	ports     []pages.DeploymentPortRow
	newKey    string
	newValue  string
}

// loadDeploymentSettings reads the saved Settings for v's deployment.
func (app *App) loadDeploymentSettings(ctx context.Context, v *deploymentView) (*deploymentSettingsState, error) {
	sgcID := v.sgc.GetServerGameConfigId()
	layers, strategyID, err := app.deploymentEnvLayers(ctx, v.sgc, v.gc)
	if err != nil {
		return nil, err
	}
	inherited, err := envlayers.Resolve(layers[:2])
	if err != nil {
		return nil, err
	}
	overrides, err := envlayers.Resolve(layers[2:])
	if err != nil {
		return nil, err
	}
	version, err := app.deploymentEnvVersion(ctx, strategyID, sgcID)
	if err != nil {
		return nil, err
	}
	return &deploymentSettingsState{
		sgcID:         sgcID,
		gameID:        v.gc.GetGameId(),
		configID:      v.gc.GetConfigId(),
		serverName:    v.serverName(),
		serverURL:     components.ServersURL(v.sgc.GetServerId()),
		inherited:     inherited,
		saved:         envlayers.Values(overrides),
		envStrategyID: strategyID,
		version:       version,
		ports:         v.sgc.GetPortBindings(),
		portCtx:       buildSGCPortContext(ctx, app.grpc.GetAPI(), v.sgc.GetServerId(), sgcID),
	}, nil
}

// deploymentEnvVersion is the version of the deployment's env override
// scope; 0 while the game has no env_vars strategy.
func (app *App) deploymentEnvVersion(ctx context.Context, strategyID, sgcID int64) (int64, error) {
	if strategyID == 0 {
		return 0, nil
	}
	scope, err := app.grpc.GetConfigurationPatchScope(ctx, strategyID, manman.PatchLevelServerGameConfig, sgcID)
	if err != nil {
		return 0, fmt.Errorf("load env override version: %w", err)
	}
	return scope.GetVersion(), nil
}

// savedDraft is the draft equal to the saved Settings.
func (st *deploymentSettingsState) savedDraft() deploymentSettingsDraft {
	d := deploymentSettingsDraft{overrides: make(map[string]string, len(st.saved))}
	for k, v := range st.saved {
		d.overrides[k] = v
	}
	for _, b := range st.ports {
		d.ports = append(d.ports, pages.DeploymentPortRow{
			ContainerPort: strconv.Itoa(int(b.GetContainerPort())),
			Protocol:      strings.ToUpper(b.GetProtocol()),
			HostPort:      strconv.Itoa(int(b.GetHostPort())),
		})
	}
	return d
}

// postedIndices returns the row indices N posted as "<prefix>.N.<field>".
func postedIndices(form url.Values, prefix string) []int {
	seen := map[int]bool{}
	var out []int
	for k := range form {
		rest, ok := strings.CutPrefix(k, prefix+".")
		if !ok {
			continue
		}
		n, _, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		i, err := strconv.Atoi(n)
		if err != nil || i < 0 || seen[i] {
			continue
		}
		seen[i] = true
		out = append(out, i)
	}
	sort.Ints(out)
	return out
}

// parseDeploymentSettingsDraft reads the posted Settings draft.
func parseDeploymentSettingsDraft(form url.Values) deploymentSettingsDraft {
	d := deploymentSettingsDraft{
		overrides: map[string]string{},
		newKey:    strings.TrimSpace(form.Get("new_key")),
		newValue:  form.Get("new_value"),
	}
	for _, i := range postedIndices(form, "env") {
		key := strings.TrimSpace(form.Get(fmt.Sprintf("env.%d.key", i)))
		if key != "" {
			d.overrides[key] = form.Get(fmt.Sprintf("env.%d.value", i))
		}
	}
	for _, i := range postedIndices(form, "port") {
		d.ports = append(d.ports, pages.DeploymentPortRow{
			ContainerPort: strings.TrimSpace(form.Get(fmt.Sprintf("port.%d.container", i))),
			Protocol:      strings.ToUpper(strings.TrimSpace(form.Get(fmt.Sprintf("port.%d.protocol", i)))),
			HostPort:      strings.TrimSpace(form.Get(fmt.Sprintf("port.%d.host", i))),
			New:           form.Get(fmt.Sprintf("port.%d.new", i)) == "1",
		})
	}
	return d
}

// frame is the Settings editor's clean EditorFrame at the saved version.
func (st *deploymentSettingsState) frame() components.EditorFrameData {
	target := pages.DeploymentSettingsURL(st.sgcID)
	return components.EditorFrameData{
		Scope:      fmt.Sprintf("deployment:%d:settings", st.sgcID),
		Version:    st.version,
		SaveURL:    target,
		DiscardURL: target,
	}
}

// checkPorts validates the draft's bindings, returning them as rows with
// their inline errors and warnings plus the bindings Save would write.
func (st *deploymentSettingsState) checkPorts(rows []pages.DeploymentPortRow) ([]pages.DeploymentPortRow, []*manmanpb.PortBinding) {
	out := make([]pages.DeploymentPortRow, 0, len(rows))
	var bindings []*manmanpb.PortBinding
	seen := map[string]bool{}
	for _, row := range rows {
		c := checkPortBinding(st.portCtx, st.serverName, row.ContainerPort, row.Protocol, row.HostPort, st.ports, seen)
		row.Error = c.Error
		if c.Warning != "" || row.Error != "" {
			row.Warning = c.Warning
		}
		if c.Binding != nil {
			bindings = append(bindings, c.Binding)
		}
		out = append(out, row)
	}
	return out, bindings
}

// view renders draft d over the saved Settings, with inline errors.
func (st *deploymentSettingsState) view(d deploymentSettingsDraft) pages.DeploymentSettings {
	keys := make([]string, 0, len(st.inherited)+len(d.overrides))
	for k := range st.inherited {
		keys = append(keys, k)
	}
	for k := range d.overrides {
		if _, ok := st.inherited[k]; !ok {
			keys = append(keys, k)
		}
	}
	// Overrides first, then the rest, each by name.
	sort.Slice(keys, func(i, j int) bool {
		_, oi := d.overrides[keys[i]]
		_, oj := d.overrides[keys[j]]
		if oi != oj {
			return oi
		}
		return keys[i] < keys[j]
	})
	env := make([]pages.DeploymentEnvRow, 0, len(keys))
	for _, k := range keys {
		row := pages.DeploymentEnvRow{Key: k}
		inh, inherited := st.inherited[k]
		if inherited {
			row.InheritedValue = inh.Value
			row.InheritedSource = settingSource(inh.Source)
		}
		if v, ok := d.overrides[k]; ok {
			row.Value = v
			row.Source = components.SourceDeploymentOverride
			if err := validateEnvOverrideValue(v); err != nil {
				row.Error = "Values must be one line."
			}
		} else {
			row.Value = inh.Value
			row.Source = settingSource(inh.Source)
			if inh.Source == envlayers.Config {
				row.ConfigURL = configEnvFieldURL(st.gameID, st.configID, k)
			}
		}
		env = append(env, row)
	}
	ports, _ := st.checkPorts(d.ports)
	return pages.DeploymentSettings{
		Frame:      st.frame(),
		Env:        env,
		Ports:      ports,
		PortRanges: portRangeLabels(st.portCtx),
		ServerName: st.serverName,
		ServerURL:  st.serverURL,
		NewKey:     d.newKey,
		NewValue:   d.newValue,
	}
}

// changes counts the overrides and bindings the draft changes.
func (st *deploymentSettingsState) changes(d deploymentSettingsDraft) int {
	n := 0
	for k, sv := range st.saved {
		if dv, ok := d.overrides[k]; !ok || dv != sv {
			n++
		}
	}
	for k := range d.overrides {
		if _, ok := st.saved[k]; !ok {
			n++
		}
	}
	saved := st.savedDraft().ports
	for i := 0; i < max(len(saved), len(d.ports)); i++ {
		if i >= len(saved) || i >= len(d.ports) || !samePortRow(saved[i], d.ports[i]) {
			n++
		}
	}
	if d.newKey != "" {
		n++
	}
	return n
}

func samePortRow(a, b pages.DeploymentPortRow) bool {
	return a.ContainerPort == b.ContainerPort && a.Protocol == b.Protocol && a.HostPort == b.HostPort
}

// settingsErrors lists the draft's blocking errors for the editor frame.
func settingsErrors(s pages.DeploymentSettings) []components.FieldError {
	var errs []components.FieldError
	for _, p := range s.Ports {
		if p.Error != "" {
			label := "New binding"
			if p.ContainerPort != "" {
				label = "Port " + p.ContainerPort + "/" + strings.ToLower(p.Protocol)
			}
			errs = append(errs, components.FieldError{Field: label, Message: p.Error})
		}
	}
	for _, e := range s.Env {
		if e.Error != "" {
			errs = append(errs, components.FieldError{Field: e.Key, Message: e.Error})
		}
	}
	if s.NewKeyError != "" {
		errs = append(errs, components.FieldError{Field: "New override", Message: s.NewKeyError})
	}
	return errs
}

// applyOp applies one draft op. It returns the add-override field's error,
// or an error for an op it cannot read.
func (st *deploymentSettingsState) applyOp(d *deploymentSettingsDraft, op string) (string, error) {
	name, arg, _ := strings.Cut(op, ":")
	switch name {
	case pages.DeploymentOpEnvOverride:
		if _, ok := d.overrides[arg]; !ok {
			d.overrides[arg] = st.inherited[arg].Value
		}
	case pages.DeploymentOpEnvRevert:
		delete(d.overrides, arg)
	case pages.DeploymentOpEnvAdd:
		if err := validateEnvOverrideKey(d.newKey); err != nil {
			return capitalize(err.Error()) + ".", nil
		}
		if err := validateEnvOverrideValue(d.newValue); err != nil {
			return capitalize(err.Error()) + ".", nil
		}
		d.overrides[d.newKey] = d.newValue
		d.newKey, d.newValue = "", ""
	case pages.DeploymentOpPortAdd:
		d.ports = append(d.ports, pages.DeploymentPortRow{Protocol: "TCP", New: true})
	case pages.DeploymentOpPortRemove, pages.DeploymentOpPortRandom:
		i, err := strconv.Atoi(arg)
		if err != nil || i < 0 || i >= len(d.ports) {
			return "", fmt.Errorf("unknown port binding %q", arg)
		}
		if name == pages.DeploymentOpPortRemove {
			d.ports = append(d.ports[:i], d.ports[i+1:]...)
			return "", nil
		}
		port, err := pickRandomAvailablePort(rand.New(rand.NewSource(rand.Int63())), st.portCtx, d.ports[i].Protocol)
		if err != nil {
			d.ports[i].Warning = capitalize(err.Error()) + "."
			return "", nil
		}
		d.ports[i].HostPort = strconv.Itoa(int(port))
	default:
		return "", fmt.Errorf("unknown op %q", op)
	}
	return "", nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// deploymentSettingsConflict is the error a save at a stale version gets.
func deploymentSettingsConflict(current int64) error {
	st := status.New(codes.FailedPrecondition, "the deployment's overrides changed since this draft was loaded")
	if withDetails, err := st.WithDetails(&manmanpb.ScopeConflict{CurrentVersion: current}); err == nil {
		st = withDetails
	}
	return st.Err()
}

// saveDeploymentSettings writes draft d if the overrides are still at
// version, then reloads the saved Settings. Port bindings are written in
// one update; env overrides per key.
func (app *App) saveDeploymentSettings(ctx context.Context, v *deploymentView, st *deploymentSettingsState, d deploymentSettingsDraft, bindings []*manmanpb.PortBinding, version int64) (*deploymentSettingsState, error) {
	current, err := app.deploymentEnvVersion(ctx, st.envStrategyID, st.sgcID)
	if err != nil {
		return nil, err
	}
	if current != version {
		return nil, deploymentSettingsConflict(current)
	}
	saved := st.savedDraft().ports
	portsChanged := len(saved) != len(d.ports)
	for i := 0; !portsChanged && i < len(saved); i++ {
		portsChanged = !samePortRow(saved[i], d.ports[i])
	}
	if portsChanged {
		if _, err := app.grpc.UpdateServerGameConfig(ctx, &manmanpb.UpdateServerGameConfigRequest{
			ServerGameConfigId: st.sgcID,
			PortBindings:       bindings,
			UpdatePaths:        []string{"port_bindings"},
		}); err != nil {
			return nil, err
		}
	}
	if err := app.applyDeploymentEnvDraft(ctx, st.gameID, st.sgcID, st.saved, d.overrides); err != nil {
		return nil, err
	}
	fresh, err := app.fetchSGC(ctx, st.sgcID)
	if err != nil || fresh == nil {
		return nil, fmt.Errorf("reload deployment: %w", err)
	}
	reloaded := *v
	reloaded.sgc = fresh
	return app.loadDeploymentSettings(ctx, &reloaded)
}

// handleDeploymentSettings is /deployments/{id}/settings, the Settings
// override editor: GET renders it saved (Discard); POST with op applies a
// draft op, and without one saves the draft. Every outcome re-renders the
// form, keeping the draft unless it saved.
func (app *App) handleDeploymentSettings(w http.ResponseWriter, r *http.Request, sgcIDStr string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil || sgcID <= 0 {
		writeHTMXError(w, r, http.StatusBadRequest, "Invalid deployment ID.")
		return
	}
	ctx := r.Context()
	sgc, err := app.fetchSGC(ctx, sgcID)
	if err != nil || sgc == nil {
		writeHTMXError(w, r, http.StatusNotFound, "This deployment no longer exists.")
		return
	}
	gc, err := app.fetchGameConfig(ctx, sgc.GetGameConfigId())
	if err != nil || gc == nil {
		writeHTMXError(w, r, http.StatusNotFound, "This deployment's config no longer exists.")
		return
	}
	v := &deploymentView{sgc: sgc, gc: gc}
	if resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: sgc.GetServerId()}); err == nil {
		v.server = resp.GetServer()
	} else {
		log.Printf("WARNING: deployment %d settings: get server %d: %v", sgcID, sgc.GetServerId(), err)
	}
	st, err := app.loadDeploymentSettings(ctx, v)
	if err != nil {
		log.Printf("ERROR: deployment %d settings: load: %v", sgcID, err)
		writeEditorLoadError(w, r, "Could not load this deployment's settings. Your draft is still on screen; try again.")
		return
	}
	if r.Method == http.MethodGet {
		writeDeploymentSettingsForm(w, r, st.view(st.savedDraft()))
		return
	}
	if err := r.ParseForm(); err != nil {
		writeEditorToastError(w, r, http.StatusBadRequest, "The draft could not be read. Your edits are still on screen.")
		return
	}

	d := parseDeploymentSettingsDraft(r.PostForm)
	draftVersion, _, verErr := postedEditorVersions(r.PostForm)
	if op := r.PostForm.Get(components.EditorOpField); op != "" {
		keyErr, opErr := st.applyOp(&d, op)
		if opErr != nil {
			log.Printf("WARNING: deployment %d settings: %v", sgcID, opErr)
		}
		s := st.view(d)
		s.NewKeyError = keyErr
		s.Frame.Version = draftVersion
		s.Frame = draftSettingsFrame(s, st.changes(d))
		if verErr != nil {
			s.Frame = editorFailedFrame(s.Frame, lostVersionMessage)
		}
		writeDeploymentSettingsForm(w, r, s)
		return
	}

	// A typed but not yet added override saves with the draft.
	var keyErr string
	if d.newKey != "" {
		keyErr, _ = st.applyOp(&d, pages.DeploymentOpEnvAdd)
	}
	s := st.view(d)
	s.NewKeyError = keyErr
	s.Frame.Version = draftVersion
	if errs := settingsErrors(s); len(errs) > 0 {
		s.Frame.State = components.EditorInvalid
		s.Frame.Errors = errs
		s.Frame.Changes = st.changes(d)
		writeDeploymentSettingsForm(w, r, s)
		return
	}
	_, bindings := st.checkPorts(d.ports)
	var saved *deploymentSettingsState
	res := saveEditorDraft(s.Frame, r.PostForm, func(version int64) (int64, error) {
		next, err := app.saveDeploymentSettings(ctx, v, st, d, bindings, version)
		if err != nil {
			return 0, err
		}
		saved = next
		return next.version, nil
	}, nil)
	if saved == nil {
		log.Printf("WARNING: deployment %d settings: save: state=%d %s", sgcID, res.Frame.State, res.Frame.SaveError)
		s.Frame = res.Frame
		s.Frame.Changes = st.changes(d)
		writeDeploymentSettingsForm(w, r, s)
		return
	}
	log.Printf("INFO: saved settings for deployment %d (overrides v%d)", sgcID, saved.version)
	out := saved.view(saved.savedDraft())
	out.Frame = res.Frame
	setToast(w, toastSuccess, fmt.Sprintf("Saved overrides on %s. They apply from the next session start.", saved.serverName))
	writeDeploymentSettingsForm(w, r, out)
}

// draftSettingsFrame marks a re-rendered draft Dirty, Clean, or Invalid when
// it has errors that block Save.
func draftSettingsFrame(s pages.DeploymentSettings, changes int) components.EditorFrameData {
	f := s.Frame
	f.Changes = changes
	switch {
	case len(settingsErrors(s)) > 0:
		f.State = components.EditorInvalid
		f.Errors = settingsErrors(s)
	case changes > 0:
		f.State = components.EditorDirty
	default:
		f.State = components.EditorClean
	}
	return f
}

// writeDeploymentSettingsForm writes the Settings editor form alone, 200.
func writeDeploymentSettingsForm(w http.ResponseWriter, r *http.Request, s pages.DeploymentSettings) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.DeploymentSettingsForm(s).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: render deployment settings form: %v", err)
	}
}

// deploymentFiles lists the game's config files with how many config and
// deployment patches each has; counts degrade to 0 with a warning.
func (app *App) deploymentFiles(ctx context.Context, sgcID, gameID, configID int64) []pages.DeploymentFileEntry {
	resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID})
	if err != nil {
		log.Printf("WARNING: deployment page %d: list configuration strategies: %v", sgcID, err)
		return nil
	}
	count := func(level string, entityID int64) map[int64]int {
		out := map[int64]int{}
		patches, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{PatchLevel: &level, EntityId: &entityID})
		if err != nil {
			log.Printf("WARNING: deployment page %d: list %s patches: %v", sgcID, level, err)
			return out
		}
		for _, p := range patches.GetPatches() {
			out[p.GetStrategyId()]++
		}
		return out
	}
	configCounts := count(manman.PatchLevelGameConfig, configID)
	deploymentCounts := count(manman.PatchLevelServerGameConfig, sgcID)
	var out []pages.DeploymentFileEntry
	for _, f := range configFileEntries(resp.GetStrategies()) {
		out = append(out, pages.DeploymentFileEntry{
			ConfigFileEntry:   f,
			ConfigPatches:     configCounts[f.StrategyID],
			DeploymentPatches: deploymentCounts[f.StrategyID],
		})
	}
	return out
}

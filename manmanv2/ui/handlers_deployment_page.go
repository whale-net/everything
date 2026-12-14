package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/envlayers"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// deploymentSessionsPageSize bounds the Sessions tab list.
const deploymentSessionsPageSize = 50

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
		data.OverrideCount = pages.DeploymentOverrideCount(data.Env)
	}

	switch tab {
	case pages.DeploymentTabSessions:
		data.Sessions = deploymentSessionRows(v.sessions)
		return data, nil
	case pages.DeploymentTabSettings:
		if v.envErr != nil {
			return data, v.envErr
		}
		data.Ports = deploymentPortSettings(sgc.GetPortBindings())
		volumes, err := app.deploymentVolumes(ctx, configID)
		if err != nil {
			return data, err
		}
		data.Volumes = volumes
		if resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID}); err != nil {
			log.Printf("WARNING: deployment page %d: list configuration strategies: %v", sgcID, err)
		} else {
			data.Files = configFileEntries(resp.GetStrategies())
		}
		return data, nil
	}

	data.Overview = app.buildDeploymentOverview(ctx, v, user)
	data.Rail = v.rail(data.Overview, user)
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
	strategiesResp, err := app.grpc.GetAPI().ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{
		GameId: gc.GetGameId(),
	})
	if err != nil {
		return nil, fmt.Errorf("list configuration strategies: %w", err)
	}
	strategies := append([]*manmanpb.ConfigurationStrategy(nil), strategiesResp.GetStrategies()...)
	sort.SliceStable(strategies, func(i, j int) bool { return strategies[i].GetApplyOrder() < strategies[j].GetApplyOrder() })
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
		return nil, err
	}
	sgcContents, err := levelContents(manman.PatchLevelServerGameConfig, sgc.GetServerGameConfigId())
	if err != nil {
		return nil, err
	}

	return envlayers.Resolve([]envlayers.Layer{
		{Source: envlayers.GameDefault, Contents: baseContents},
		{Source: envlayers.Config, Template: gc.GetEnvTemplate(), Contents: gcContents},
		{Source: envlayers.DeploymentOverride, Contents: sgcContents},
	})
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

// deploymentPortSettings lists port bindings; bindings are set only on the
// deployment, so each is sourced there.
func deploymentPortSettings(bindings []*manmanpb.PortBinding) []pages.DeploymentPortSetting {
	out := make([]pages.DeploymentPortSetting, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, pages.DeploymentPortSetting{
			ContainerPort: b.GetContainerPort(),
			HostPort:      b.GetHostPort(),
			Protocol:      b.GetProtocol(),
			Source:        components.SourceDeploymentOverride,
		})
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

// deploymentSessionRows formats sessions for the Sessions tab, newest first.
func deploymentSessionRows(sessions []*manmanpb.Session) []pages.DeploymentSessionRow {
	sorted := append([]*manmanpb.Session(nil), sessions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetSessionId() > sorted[j].GetSessionId() })
	out := make([]pages.DeploymentSessionRow, 0, len(sorted))
	for _, s := range sorted {
		out = append(out, pages.DeploymentSessionRow{
			SessionID: s.GetSessionId(),
			Status:    s.GetStatus(),
			StartedAt: formatUnixUTC(s.GetStartedAt()),
			EndedAt:   formatUnixUTC(s.GetEndedAt()),
			Started:   components.UnixTime(s.GetStartedAt()),
			ExitCode:  s.GetExitCode(),
		})
	}
	return out
}

func formatUnixUTC(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04 UTC")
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

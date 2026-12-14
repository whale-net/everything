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

	data, err := app.buildDeploymentPageData(ctx, sgc, gc, deploymentTabFromRequest(r))
	if err != nil {
		log.Printf("ERROR: build deployment page %d: %v", sgcID, err)
		http.Error(w, "Failed to load deployment", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{
		Layout: components.LayoutData{Title: data.DisplayName, User: htmxauth.GetUser(ctx)},
		Active: components.SectionGames,
	}
	if err := RenderTempl(w, r, data.DisplayName, pages.DeploymentPage(data)); err != nil {
		log.Printf("ERROR: render deployment page %d: %v", sgcID, err)
	}
}

// deploymentTabFromRequest reads ?tab=, defaulting to Settings.
func deploymentTabFromRequest(r *http.Request) pages.DeploymentTab {
	if pages.DeploymentTab(r.URL.Query().Get("tab")) == pages.DeploymentTabSessions {
		return pages.DeploymentTabSessions
	}
	return pages.DeploymentTabSettings
}

// buildDeploymentPageData assembles the Deployment page: level path,
// effective settings with sources, volumes, actions, and sessions.
func (app *App) buildDeploymentPageData(ctx context.Context, sgc *manmanpb.ServerGameConfig, gc *manmanpb.GameConfig, tab pages.DeploymentTab) (pages.DeploymentPageData, error) {
	sgcID := sgc.GetServerGameConfigId()
	gameID := gc.GetGameId()
	configID := gc.GetConfigId()

	gameName := fmt.Sprintf("Game %d", gameID)
	if game, err := app.grpc.GetGame(ctx, gameID); err == nil && game != nil {
		gameName = game.GetName()
	} else if err != nil {
		log.Printf("Warning: deployment page %d: get game %d: %v", sgcID, gameID, err)
	}
	serverName := fmt.Sprintf("server %d", sgc.GetServerId())
	if resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: sgc.GetServerId()}); err == nil && resp.GetServer() != nil {
		serverName = resp.GetServer().GetName()
	} else if err != nil {
		log.Printf("Warning: deployment page %d: get server %d: %v", sgcID, sgc.GetServerId(), err)
	}

	data := pages.DeploymentPageData{
		Path: []components.LevelPathItem{
			{Level: components.LevelGame, Name: gameName, URL: components.GamePageURL(gameID)},
			{Level: components.LevelConfig, Name: gc.GetName(), URL: components.ConfigPageURL(gameID, configID)},
			{Level: components.LevelDeployment, Name: serverName, URL: components.DeploymentPageURL(sgcID)},
		},
		SGCID:       sgcID,
		GameID:      gameID,
		ConfigID:    configID,
		ConfigName:  gc.GetName(),
		ServerName:  serverName,
		DisplayName: fmt.Sprintf("%s on %s", gc.GetName(), serverName),
		Tab:         tab,
	}

	row, err := app.buildDeploymentRowData(ctx, sgcID)
	if err != nil {
		return data, err
	}
	data.Row = row
	// The header shows whether the server is running, not the record's
	// deploy state.
	data.Status = pages.TreeDeploymentStatus(row.LatestSession)
	if row.LiveSession != nil {
		data.LiveSessionID = row.LiveSession.GetSessionId()
		actions, err := app.grpc.GetSessionActions(ctx, data.LiveSessionID)
		if err != nil {
			log.Printf("Warning: deployment page %d: get session %d actions: %v", sgcID, data.LiveSessionID, err)
		}
		data.LiveActions = deploymentLiveActions(actions)
	}

	if tab == pages.DeploymentTabSessions {
		sessions, err := app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{
			ServerGameConfigId: sgcID,
			PageSize:           deploymentSessionsPageSize,
		})
		if err != nil {
			return data, err
		}
		data.Sessions = deploymentSessionRows(sessions)
		return data, nil
	}

	entries, err := app.resolveDeploymentEnv(ctx, sgc, gc)
	if err != nil {
		return data, err
	}
	data.Env = deploymentEnvSettings(entries, gameID, configID)
	data.Ports = deploymentPortSettings(sgc.GetPortBindings())

	volumes, err := app.deploymentVolumes(ctx, configID)
	if err != nil {
		return data, err
	}
	data.Volumes = volumes

	if resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID}); err != nil {
		log.Printf("Warning: deployment page %d: list configuration strategies: %v", sgcID, err)
	} else {
		data.Files = configFileEntries(resp.GetStrategies())
	}
	return data, nil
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

// deploymentLiveActions lists enabled actions runnable on the live session.
func deploymentLiveActions(actions []*manmanpb.ActionDefinition) []pages.DeploymentLiveAction {
	out := make([]pages.DeploymentLiveAction, 0, len(actions))
	for _, a := range actions {
		if !a.GetEnabled() {
			continue
		}
		label := a.GetLabel()
		if label == "" {
			label = a.GetName()
		}
		out = append(out, pages.DeploymentLiveAction{
			ActionID:     a.GetActionId(),
			Label:        label,
			NeedsInput:   len(a.GetInputFields()) > 0,
			Confirmation: a.GetConfirmationMessage(),
			Confirm:      a.GetRequiresConfirmation(),
		})
	}
	return out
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
	backupID, err := app.grpc.TriggerBackup(r.Context(), sgcID, backupConfigID)
	if err != nil {
		log.Printf("ERROR: deployment %d trigger backup config %d: %v", sgcID, backupConfigID, err)
		http.Error(w, backupTriggerErrorMessage(err), http.StatusInternalServerError)
		return
	}
	log.Printf("INFO: triggered backup %d for deployment %d", backupID, sgcID)
	redirectToDeploymentSettings(w, r, sgcID)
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

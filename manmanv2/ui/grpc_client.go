package main

import (
	"context"
	"fmt"

	"github.com/whale-net/everything/libs/go/grpcclient"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
)

// ControlClient wraps the ManManAPI gRPC client
type ControlClient struct {
	conn     *grpcclient.Client
	api      manmanpb.ManManAPIClient
	workshop manmanpb.WorkshopServiceClient
}

// NewControlClient creates a new control API client
func NewControlClient(ctx context.Context, addr string, extraOpts ...grpc.DialOption) (*ControlClient, error) {
	conn, err := grpcclient.NewClient(ctx, addr, extraOpts...)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to control API: %w", err)
	}

	api := manmanpb.NewManManAPIClient(conn.GetConnection())
	workshop := manmanpb.NewWorkshopServiceClient(conn.GetConnection())

	return &ControlClient{
		conn:     conn,
		api:      api,
		workshop: workshop,
	}, nil
}

// Close closes the gRPC connection
func (c *ControlClient) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// GetAPI returns the ManManAPI client
func (c *ControlClient) GetAPI() manmanpb.ManManAPIClient {
	return c.api
}

// Helper methods for common operations

// ListServers retrieves all servers
func (c *ControlClient) ListServers(ctx context.Context) ([]*manmanpb.Server, error) {
	resp, err := c.api.ListServers(ctx, &manmanpb.ListServersRequest{
		PageSize: 100, // Get all servers in one request for now
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list servers: %w", err)
	}
	return resp.Servers, nil
}

// DrainServer transitions a host to "draining" (#2360, manmanv2 M6, C29
// groundwork). Inert server-side in this task -- no cordon enforcement or
// eviction happens as a result of this call.
func (c *ControlClient) DrainServer(ctx context.Context, serverID int64) (*manmanpb.Server, error) {
	resp, err := c.api.DrainServer(ctx, &manmanpb.DrainServerRequest{ServerId: serverID})
	if err != nil {
		return nil, fmt.Errorf("failed to drain server: %w", err)
	}
	return resp.Server, nil
}

// UndrainServer returns a host to "schedulable" and clears
// drain_requested_at. Never restarts anything (FR4).
func (c *ControlClient) UndrainServer(ctx context.Context, serverID int64) (*manmanpb.Server, error) {
	resp, err := c.api.UndrainServer(ctx, &manmanpb.UndrainServerRequest{ServerId: serverID})
	if err != nil {
		return nil, fmt.Errorf("failed to undrain server: %w", err)
	}
	return resp.Server, nil
}

// GetFleetStatusSummary retrieves the fleet-wide per-game running/total
// deployment snapshot for the Infrastructure page (#2371, manmanv2 M6,
// FR5/NFR5). Point-in-time only -- callers refresh it themselves (page load
// or manual refresh), this method never caches or polls.
func (c *ControlClient) GetFleetStatusSummary(ctx context.Context) ([]*manmanpb.FleetGameStatus, error) {
	resp, err := c.api.GetFleetStatusSummary(ctx, &manmanpb.GetFleetStatusSummaryRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to get fleet status summary: %w", err)
	}
	return resp.Games, nil
}

// ListGames retrieves all games
func (c *ControlClient) ListGames(ctx context.Context) ([]*manmanpb.Game, error) {
	resp, err := c.api.ListGames(ctx, &manmanpb.ListGamesRequest{
		PageSize: 100,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list games: %w", err)
	}
	return resp.Games, nil
}

// GetGame retrieves a single game by ID
func (c *ControlClient) GetGame(ctx context.Context, gameID int64) (*manmanpb.Game, error) {
	resp, err := c.api.GetGame(ctx, &manmanpb.GetGameRequest{
		GameId: gameID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get game: %w", err)
	}
	return resp.Game, nil
}

// CreateGame creates a new game
func (c *ControlClient) CreateGame(ctx context.Context, name, steamAppID string, metadata *manmanpb.GameMetadata) (*manmanpb.Game, error) {
	resp, err := c.api.CreateGame(ctx, &manmanpb.CreateGameRequest{
		Name:       name,
		SteamAppId: steamAppID,
		Metadata:   metadata,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create game: %w", err)
	}
	return resp.Game, nil
}

// UpdateGame updates an existing game
func (c *ControlClient) UpdateGame(ctx context.Context, gameID int64, name, steamAppID string, metadata *manmanpb.GameMetadata) (*manmanpb.Game, error) {
	resp, err := c.api.UpdateGame(ctx, &manmanpb.UpdateGameRequest{
		GameId:     gameID,
		Name:       name,
		SteamAppId: steamAppID,
		Metadata:   metadata,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to update game: %w", err)
	}
	return resp.Game, nil
}

// DeleteGame deletes a game
func (c *ControlClient) DeleteGame(ctx context.Context, gameID int64) error {
	_, err := c.api.DeleteGame(ctx, &manmanpb.DeleteGameRequest{
		GameId: gameID,
	})
	if err != nil {
		return fmt.Errorf("failed to delete game: %w", err)
	}
	return nil
}

// ListGameConfigs retrieves all game configs for a specific game
func (c *ControlClient) ListGameConfigs(ctx context.Context, gameID int64) ([]*manmanpb.GameConfig, error) {
	resp, err := c.api.ListGameConfigs(ctx, &manmanpb.ListGameConfigsRequest{
		GameId:   gameID,
		PageSize: 100,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list game configs: %w", err)
	}
	return resp.Configs, nil
}

// GetGameConfig retrieves a single game config by ID
func (c *ControlClient) GetGameConfig(ctx context.Context, configID int64) (*manmanpb.GameConfig, error) {
	resp, err := c.api.GetGameConfig(ctx, &manmanpb.GetGameConfigRequest{
		ConfigId: configID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get game config: %w", err)
	}
	return resp.Config, nil
}

// CreateGameConfig creates a new game config
func (c *ControlClient) CreateGameConfig(ctx context.Context, req *manmanpb.CreateGameConfigRequest) (*manmanpb.GameConfig, error) {
	resp, err := c.api.CreateGameConfig(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to create game config: %w", err)
	}
	return resp.Config, nil
}

// UpdateGameConfig updates an existing game config
func (c *ControlClient) UpdateGameConfig(ctx context.Context, req *manmanpb.UpdateGameConfigRequest) (*manmanpb.GameConfig, error) {
	resp, err := c.api.UpdateGameConfig(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to update game config: %w", err)
	}
	return resp.Config, nil
}

// DeleteGameConfig deletes a game config
func (c *ControlClient) DeleteGameConfig(ctx context.Context, configID int64) error {
	_, err := c.api.DeleteGameConfig(ctx, &manmanpb.DeleteGameConfigRequest{
		ConfigId: configID,
	})
	if err != nil {
		return fmt.Errorf("failed to delete game config: %w", err)
	}
	return nil
}

// ListSessions retrieves sessions with optional filters
func (c *ControlClient) ListSessions(ctx context.Context, liveOnly bool) ([]*manmanpb.Session, error) {
	resp, err := c.api.ListSessions(ctx, &manmanpb.ListSessionsRequest{
		PageSize: 100,
		LiveOnly: liveOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	return resp.Sessions, nil
}

// ListSessionsWithFilters retrieves sessions with custom filters.
func (c *ControlClient) ListSessionsWithFilters(ctx context.Context, req *manmanpb.ListSessionsRequest) ([]*manmanpb.Session, error) {
	resp, err := c.api.ListSessions(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	return resp.Sessions, nil
}

// GetSession retrieves a single session by ID.
func (c *ControlClient) GetSession(ctx context.Context, req *manmanpb.GetSessionRequest) (*manmanpb.GetSessionResponse, error) {
	resp, err := c.api.GetSession(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get session: %w", err)
	}
	return resp, nil
}

// GetHistoricalLogs retrieves historical logs for a Server Game Config.
func (c *ControlClient) GetHistoricalLogs(ctx context.Context, req *manmanpb.GetHistoricalLogsRequest) (*manmanpb.GetHistoricalLogsResponse, error) {
	resp, err := c.api.GetHistoricalLogs(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get historical logs: %w", err)
	}
	return resp, nil
}

// GetLogHistogram retrieves histogram data for session logs.
func (c *ControlClient) GetLogHistogram(ctx context.Context, req *manmanpb.GetLogHistogramRequest) (*manmanpb.GetLogHistogramResponse, error) {
	resp, err := c.api.GetLogHistogram(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get log histogram: %w", err)
	}
	return resp, nil
}

// StopSession stops a running session by ID.
func (c *ControlClient) StopSession(ctx context.Context, sessionID int64) (*manmanpb.Session, error) {
	resp, err := c.api.StopSession(ctx, &manmanpb.StopSessionRequest{
		SessionId: sessionID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to stop session: %w", err)
	}
	return resp.Session, nil
}

// StartSession starts a new session for a server game config.
func (c *ControlClient) StartSession(ctx context.Context, serverGameConfigID int64, force bool) (*manmanpb.Session, error) {
	resp, err := c.api.StartSession(ctx, &manmanpb.StartSessionRequest{
		ServerGameConfigId: serverGameConfigID,
		Force:              force,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to start session: %w", err)
	}
	return resp.Session, nil
}

// RestartDeployment dispatches a durable restart for a server game config,
// letting control-api own the stop-then-start orchestration (#1730) instead
// of the UI holding the restart intent across two calls.
func (c *ControlClient) RestartDeployment(ctx context.Context, serverGameConfigID int64) (*manmanpb.RestartDeploymentResponse, error) {
	resp, err := c.api.RestartDeployment(ctx, &manmanpb.RestartDeploymentRequest{
		ServerGameConfigId: serverGameConfigID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to restart deployment: %w", err)
	}
	return resp, nil
}

// ListPendingRestarts fetches the current restart state for every given
// server game config in one batched RPC (FR12, #1735) -- callers must pass
// every sgc id a page render needs in a single call, never one call per
// row. Returns a map keyed by server_game_config_id; an sgc with no pending
// restart record simply has no entry.
func (c *ControlClient) ListPendingRestarts(ctx context.Context, sgcIDs []int64) (map[int64]*manmanpb.PendingRestartState, error) {
	result := make(map[int64]*manmanpb.PendingRestartState)
	if len(sgcIDs) == 0 {
		return result, nil
	}
	resp, err := c.api.ListPendingRestarts(ctx, &manmanpb.ListPendingRestartsRequest{
		ServerGameConfigIds: sgcIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list pending restarts: %w", err)
	}
	for _, state := range resp.States {
		result[state.ServerGameConfigId] = state
	}
	return result, nil
}

// ListConfigurationStrategies retrieves all strategies for a game.
func (c *ControlClient) ListConfigurationStrategies(ctx context.Context, req *manmanpb.ListConfigurationStrategiesRequest) (*manmanpb.ListConfigurationStrategiesResponse, error) {
	return c.api.ListConfigurationStrategies(ctx, req)
}

// GetConfigurationPatchScope loads all patches of one file (strategy) at one
// level, with the scope's version.
func (c *ControlClient) GetConfigurationPatchScope(ctx context.Context, strategyID int64, level string, entityID int64) (*manmanpb.ConfigurationPatchScope, error) {
	resp, err := c.api.GetConfigurationPatchScope(ctx, &manmanpb.GetConfigurationPatchScopeRequest{
		StrategyId: strategyID,
		Level:      level,
		EntityId:   entityID,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetScope(), nil
}

// SaveConfigurationPatchScope atomically replaces a patch scope's list.
// The raw gRPC error is returned so callers can map conflicts and field
// violations.
func (c *ControlClient) SaveConfigurationPatchScope(ctx context.Context, req *manmanpb.SaveConfigurationPatchScopeRequest) (*manmanpb.SaveConfigurationPatchScopeResponse, error) {
	return c.api.SaveConfigurationPatchScope(ctx, req)
}

// GameConfigVolume methods

// CreateGameConfigVolume creates a new volume for a game config
func (c *ControlClient) CreateGameConfigVolume(ctx context.Context, configID int64, name, description, containerPath, hostSubpath string, readOnly bool, volumeType string) (*manmanpb.GameConfigVolume, error) {
	resp, err := c.api.CreateGameConfigVolume(ctx, &manmanpb.CreateGameConfigVolumeRequest{
		ConfigId:      configID,
		Name:          name,
		Description:   description,
		ContainerPath: containerPath,
		HostSubpath:   hostSubpath,
		ReadOnly:      readOnly,
		VolumeType:    volumeType,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create game config volume: %w", err)
	}
	return resp.Volume, nil
}

// ListGameConfigVolumes retrieves all volumes for a game config
func (c *ControlClient) ListGameConfigVolumes(ctx context.Context, configID int64) ([]*manmanpb.GameConfigVolume, error) {
	resp, err := c.api.ListGameConfigVolumes(ctx, &manmanpb.ListGameConfigVolumesRequest{
		ConfigId: configID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list game config volumes: %w", err)
	}
	return resp.Volumes, nil
}

// UpdateGameConfigVolume updates an existing volume
func (c *ControlClient) UpdateGameConfigVolume(ctx context.Context, volumeID int64, name, description, containerPath, hostSubpath, volumeType string, readOnly bool) (*manmanpb.GameConfigVolume, error) {
	resp, err := c.api.UpdateGameConfigVolume(ctx, &manmanpb.UpdateGameConfigVolumeRequest{
		VolumeId:      volumeID,
		Name:          name,
		Description:   description,
		ContainerPath: containerPath,
		HostSubpath:   hostSubpath,
		ReadOnly:      readOnly,
		VolumeType:    volumeType,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to update game config volume: %w", err)
	}
	return resp.Volume, nil
}

// DeleteGameConfigVolume deletes a volume
func (c *ControlClient) DeleteGameConfigVolume(ctx context.Context, volumeID int64) error {
	_, err := c.api.DeleteGameConfigVolume(ctx, &manmanpb.DeleteGameConfigVolumeRequest{
		VolumeId: volumeID,
	})
	if err != nil {
		return fmt.Errorf("failed to delete game config volume: %w", err)
	}
	return nil
}

// GetGameConfigVolumeScope loads every volume of a config with the scope version.
func (c *ControlClient) GetGameConfigVolumeScope(ctx context.Context, configID int64) (*manmanpb.GameConfigVolumeScope, error) {
	resp, err := c.api.GetGameConfigVolumeScope(ctx, &manmanpb.GetGameConfigVolumeScopeRequest{GameConfigId: configID})
	if err != nil {
		return nil, fmt.Errorf("failed to get volume scope: %w", err)
	}
	return resp.GetScope(), nil
}

// SaveGameConfigVolumeScope saves a config's whole volume list atomically.
// The gRPC status error is returned unwrapped so the editor can map it.
func (c *ControlClient) SaveGameConfigVolumeScope(ctx context.Context, configID, expectedVersion int64, volumes []*manmanpb.ScopedGameConfigVolume) (*manmanpb.GameConfigVolumeScope, error) {
	resp, err := c.api.SaveGameConfigVolumeScope(ctx, &manmanpb.SaveGameConfigVolumeScopeRequest{
		GameConfigId:    configID,
		ExpectedVersion: expectedVersion,
		Volumes:         volumes,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetScope(), nil
}

// ListServerGameConfigs retrieves server game configs for a server.
func (c *ControlClient) ListServerGameConfigs(ctx context.Context, serverID int64) ([]*manmanpb.ServerGameConfig, error) {
	resp, err := c.api.ListServerGameConfigs(ctx, &manmanpb.ListServerGameConfigsRequest{
		ServerId: serverID,
		PageSize: 100,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list server game configs: %w", err)
	}
	return resp.Configs, nil
}

// DeployGameConfig deploys a game config to a server.
func (c *ControlClient) DeployGameConfig(ctx context.Context, serverID, gameConfigID int64, portBindings []*manmanpb.PortBinding) (*manmanpb.ServerGameConfig, error) {
	resp, err := c.api.DeployGameConfig(ctx, &manmanpb.DeployGameConfigRequest{
		ServerId:     serverID,
		GameConfigId: gameConfigID,
		PortBindings: portBindings,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to deploy game config: %w", err)
	}
	return resp.Config, nil
}

// UpdateServerGameConfig updates an existing server game config (e.g. port bindings, status).
func (c *ControlClient) UpdateServerGameConfig(ctx context.Context, req *manmanpb.UpdateServerGameConfigRequest) (*manmanpb.ServerGameConfig, error) {
	resp, err := c.api.UpdateServerGameConfig(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to update server game config: %w", err)
	}
	return resp.Config, nil
}

// SendInput sends stdin input to a running session
func (c *ControlClient) SendInput(ctx context.Context, sessionID int64, input []byte) (*manmanpb.SendInputResponse, error) {
	resp, err := c.api.SendInput(ctx, &manmanpb.SendInputRequest{
		SessionId: sessionID,
		Input:     input,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to send input: %w", err)
	}
	return resp, nil
}

// GetSessionActions retrieves available actions for a session
func (c *ControlClient) GetSessionActions(ctx context.Context, sessionID int64) ([]*manmanpb.ActionDefinition, error) {
	resp, err := c.api.GetSessionActions(ctx, &manmanpb.GetSessionActionsRequest{
		SessionId: sessionID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get session actions: %w", err)
	}
	return resp.Actions, nil
}

// ExecuteAction executes an action on a session
func (c *ControlClient) ExecuteAction(ctx context.Context, sessionID, actionID int64, inputValues map[string]string) (*manmanpb.ExecuteActionResponse, error) {
	resp, err := c.api.ExecuteAction(ctx, &manmanpb.ExecuteActionRequest{
		SessionId:   sessionID,
		ActionId:    actionID,
		InputValues: inputValues,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to execute action: %w", err)
	}
	return resp, nil
}

// CreateActionDefinition creates a new action definition
func (c *ControlClient) CreateActionDefinition(ctx context.Context, action *manmanpb.ActionDefinition, fields []*manmanpb.ActionInputField, options []*manmanpb.ActionInputOption) (int64, error) {
	resp, err := c.api.CreateActionDefinition(ctx, &manmanpb.CreateActionDefinitionRequest{
		Action:       action,
		InputFields:  fields,
		InputOptions: options,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to create action definition: %w", err)
	}
	return resp.ActionId, nil
}

// UpdateActionDefinition updates an existing action definition
func (c *ControlClient) UpdateActionDefinition(ctx context.Context, action *manmanpb.ActionDefinition, fields []*manmanpb.ActionInputField, options []*manmanpb.ActionInputOption) error {
	_, err := c.api.UpdateActionDefinition(ctx, &manmanpb.UpdateActionDefinitionRequest{
		Action:       action,
		InputFields:  fields,
		InputOptions: options,
	})
	if err != nil {
		return fmt.Errorf("failed to update action definition: %w", err)
	}
	return nil
}

// DeleteActionDefinition deletes an action definition
func (c *ControlClient) DeleteActionDefinition(ctx context.Context, actionID int64) error {
	_, err := c.api.DeleteActionDefinition(ctx, &manmanpb.DeleteActionDefinitionRequest{
		ActionId: actionID,
	})
	if err != nil {
		return fmt.Errorf("failed to delete action definition: %w", err)
	}
	return nil
}

// ListActionDefinitions lists action definitions filtered by level
func (c *ControlClient) ListActionDefinitions(ctx context.Context, gameID, configID, sgcID *int64) ([]*manmanpb.ActionDefinition, error) {
	req := &manmanpb.ListActionDefinitionsRequest{}
	if gameID != nil {
		req.GameId = gameID
	}
	if configID != nil {
		req.ConfigId = configID
	}
	if sgcID != nil {
		req.SgcId = sgcID
	}

	resp, err := c.api.ListActionDefinitions(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list action definitions: %w", err)
	}
	return resp.Actions, nil
}

// GetActionDefinition gets a single action definition with its input fields
func (c *ControlClient) GetActionDefinition(ctx context.Context, actionID int64) (*manmanpb.ActionDefinition, []*manmanpb.ActionInputField, error) {
	resp, err := c.api.GetActionDefinition(ctx, &manmanpb.GetActionDefinitionRequest{
		ActionId: actionID,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get action definition: %w", err)
	}
	return resp.Action, resp.InputFields, nil
}

// GetActionScope loads one owner's whole action list ("game" or
// "game_config") with its version.
func (c *ControlClient) GetActionScope(ctx context.Context, level string, entityID int64) (*manmanpb.ActionScope, error) {
	resp, err := c.api.GetActionScope(ctx, &manmanpb.GetActionScopeRequest{Level: level, EntityId: entityID})
	if err != nil {
		return nil, err
	}
	return resp.GetScope(), nil
}

// SaveActionScope saves one owner's whole action list against
// expectedVersion. The gRPC status is returned unwrapped so the editor can
// map conflicts and field violations.
func (c *ControlClient) SaveActionScope(ctx context.Context, req *manmanpb.SaveActionScopeRequest) (*manmanpb.ActionScope, error) {
	resp, err := c.api.SaveActionScope(ctx, req)
	if err != nil {
		return nil, err
	}
	return resp.GetScope(), nil
}

// Workshop addon methods

func (c *ControlClient) ListWorkshopAddons(ctx context.Context, offset, limit int32, gameID int64) ([]*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.ListAddons(ctx, &manmanpb.ListAddonsRequest{
		Offset: offset,
		Limit:  limit,
		GameId: gameID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Addons, nil
}

// ListCollectionChildren lists the addons created as children of a Steam Workshop collection.
func (c *ControlClient) ListCollectionChildren(ctx context.Context, collectionAddonID int64) ([]*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.ListAddons(ctx, &manmanpb.ListAddonsRequest{
		CollectionId: collectionAddonID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Addons, nil
}

func (c *ControlClient) GetWorkshopAddon(ctx context.Context, addonID int64) (*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.GetAddon(ctx, &manmanpb.GetAddonRequest{
		AddonId: addonID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Addon, nil
}

func (c *ControlClient) ListWorkshopInstallations(ctx context.Context, sgcID int64) ([]*manmanpb.WorkshopInstallation, error) {
	resp, err := c.workshop.ListInstallations(ctx, &manmanpb.ListInstallationsRequest{
		SgcId: sgcID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Installations, nil
}

func (c *ControlClient) InstallAddon(ctx context.Context, sgcID, addonID int64, forceReinstall bool) (*manmanpb.WorkshopInstallation, error) {
	resp, err := c.workshop.InstallAddon(ctx, &manmanpb.InstallAddonRequest{
		SgcId:          sgcID,
		AddonId:        addonID,
		ForceReinstall: forceReinstall,
	})
	if err != nil {
		return nil, err
	}
	return resp.Installation, nil
}

func (c *ControlClient) RemoveInstallation(ctx context.Context, installationID int64) error {
	_, err := c.workshop.RemoveInstallation(ctx, &manmanpb.RemoveInstallationRequest{
		InstallationId: installationID,
	})
	return err
}

func (c *ControlClient) ResetInstallation(ctx context.Context, installationID int64) (*manmanpb.WorkshopInstallation, error) {
	resp, err := c.workshop.ResetInstallation(ctx, &manmanpb.ResetInstallationRequest{
		InstallationId: installationID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Installation, nil
}

func (c *ControlClient) CreateAddon(ctx context.Context, gameID int64, workshopID, platformType, name, description string, fileSizeBytes int64, isCollection bool, installationPath string, presetID int64) (*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.CreateAddon(ctx, &manmanpb.CreateAddonRequest{
		GameId:           gameID,
		WorkshopId:       workshopID,
		PlatformType:     platformType,
		Name:             name,
		Description:      description,
		FileSizeBytes:    fileSizeBytes,
		IsCollection:     isCollection,
		InstallationPath: installationPath,
		PresetId:         presetID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create addon: %w", err)
	}
	return resp.Addon, nil
}

func (c *ControlClient) FetchAddonMetadata(ctx context.Context, gameID int64, workshopID, platformType string) (*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.FetchAddonMetadata(ctx, &manmanpb.FetchAddonMetadataRequest{
		GameId:       gameID,
		WorkshopId:   workshopID,
		PlatformType: platformType,
	})
	if err != nil {
		return nil, err
	}
	return resp.Addon, nil
}

// Library management methods

func (c *ControlClient) ListLibraries(ctx context.Context, limit, offset int32, gameID int64) ([]*manmanpb.WorkshopLibrary, error) {
	resp, err := c.workshop.ListLibraries(ctx, &manmanpb.ListLibrariesRequest{
		GameId: gameID,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, err
	}
	return resp.Libraries, nil
}

func (c *ControlClient) GetLibrary(ctx context.Context, libraryID int64) (*manmanpb.WorkshopLibrary, error) {
	resp, err := c.workshop.GetLibrary(ctx, &manmanpb.GetLibraryRequest{
		LibraryId: libraryID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Library, nil
}

func (c *ControlClient) CreateLibrary(ctx context.Context, gameID int64, name, description string, presetID int64) (*manmanpb.WorkshopLibrary, error) {
	resp, err := c.workshop.CreateLibrary(ctx, &manmanpb.CreateLibraryRequest{
		GameId:      gameID,
		Name:        name,
		Description: description,
		PresetId:    presetID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Library, nil
}

func (c *ControlClient) DeleteLibrary(ctx context.Context, libraryID int64) error {
	_, err := c.workshop.DeleteLibrary(ctx, &manmanpb.DeleteLibraryRequest{
		LibraryId: libraryID,
	})
	return err
}

// Batch job status methods (FR4, plan #2175)

// GetBatchJob fetches a batch job header plus its per-item results, ordered
// by display_order server-side so items render in paste order.
func (c *ControlClient) GetBatchJob(ctx context.Context, batchJobID int64) (*manmanpb.WorkshopBatchJob, []*manmanpb.BatchItemResult, error) {
	resp, err := c.workshop.GetBatchJob(ctx, &manmanpb.GetBatchJobRequest{
		BatchJobId: batchJobID,
	})
	if err != nil {
		return nil, nil, err
	}
	return resp.Job, resp.Items, nil
}

// ListBatchJobs returns the most recent batch jobs for a game, newest first.
func (c *ControlClient) ListBatchJobs(ctx context.Context, gameID int64, limit int32) ([]*manmanpb.WorkshopBatchJob, error) {
	resp, err := c.workshop.ListBatchJobs(ctx, &manmanpb.ListBatchJobsRequest{
		GameId: gameID,
		Limit:  limit,
	})
	if err != nil {
		return nil, err
	}
	return resp.Jobs, nil
}

// ListAddonCacheEntries fetches every content-addressed cache entry for an
// addon, newest-first, each with its full host-presence list (FR10, plan
// #2175) -- the Admin fleet-wide Workshop cache visibility view. An addon
// with no cached entries returns an empty slice, not an error.
func (c *ControlClient) ListAddonCacheEntries(ctx context.Context, addonID int64) ([]*manmanpb.WorkshopCacheEntry, error) {
	resp, err := c.workshop.ListAddonCacheEntries(ctx, &manmanpb.ListAddonCacheEntriesRequest{
		AddonId: addonID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

// VerifyCacheEntry dispatches an Admin's on-demand SteamCMD verify of a single cache
// entry, independent of any install (FR11, plan #2175, #2186). serverID == 0 lets
// control-api pick a host that already holds a copy of the entry. The RPC only reports
// whether/where dispatch happened -- the up-to-date/changed outcome is not part of this
// response and only appears on the cache view's next manual reload.
func (c *ControlClient) VerifyCacheEntry(ctx context.Context, cacheEntryID, serverID int64) (*manmanpb.VerifyCacheEntryResponse, error) {
	return c.workshop.VerifyCacheEntry(ctx, &manmanpb.VerifyCacheEntryRequest{
		CacheEntryId: cacheEntryID,
		ServerId:     serverID,
	})
}

// EvictCacheEntry evicts exactly one content-addressed Workshop cache entry
// (FR12, plan #2175): control-api deletes the single S3 object at that
// entry's key and its metadata row directly -- no host command, no
// presigned-URL relay. There is no bulk/prefix form; callers must resolve
// the specific cache_entry_id first (e.g. from ListAddonCacheEntries).
func (c *ControlClient) EvictCacheEntry(ctx context.Context, cacheEntryID int64) (*manmanpb.EvictCacheEntryResponse, error) {
	return c.workshop.EvictCacheEntry(ctx, &manmanpb.EvictCacheEntryRequest{
		CacheEntryId: cacheEntryID,
	})
}

// AddCollectionToLibrary resolves a Steam Workshop collection's current
// membership and adds every item in it to a library in one action (FR1,
// plan #2175). A returned error means a job-level failure (unresolvable
// collection, missing game/library) -- a partial-failure result
// (completed_with_errors) is still a nil error here and is reported via the
// batch-status view (FR3), not as a UI-level error.
func (c *ControlClient) AddCollectionToLibrary(ctx context.Context, gameID, libraryID int64, collectionInput string, presetID int64) (*manmanpb.AddCollectionToLibraryResponse, error) {
	resp, err := c.workshop.AddCollectionToLibrary(ctx, &manmanpb.AddCollectionToLibraryRequest{
		GameId:          gameID,
		LibraryId:       libraryID,
		CollectionInput: collectionInput,
		PresetId:        presetID,
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// BatchCreateAddons takes a pasted block of mixed raw Workshop IDs and
// Workshop URLs and creates an addon per valid entry (FR2, plan #2175). As
// with AddCollectionToLibrary, a returned error means a job-level failure;
// per-entry parse/lookup failures are reported via the batch-status view
// (FR3), not as a UI-level error.
func (c *ControlClient) BatchCreateAddons(ctx context.Context, gameID, libraryID int64, entries string, presetID int64) (*manmanpb.BatchCreateAddonsResponse, error) {
	resp, err := c.workshop.BatchCreateAddons(ctx, &manmanpb.BatchCreateAddonsRequest{
		GameId:    gameID,
		LibraryId: libraryID,
		Entries:   entries,
		PresetId:  presetID,
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *ControlClient) DeleteAddon(ctx context.Context, addonID int64) error {
	_, err := c.workshop.DeleteAddon(ctx, &manmanpb.DeleteAddonRequest{
		AddonId: addonID,
	})
	return err
}

func (c *ControlClient) AddAddonToLibrary(ctx context.Context, libraryID, addonID int64) error {
	_, err := c.workshop.AddAddonToLibrary(ctx, &manmanpb.AddAddonToLibraryRequest{
		LibraryId: libraryID,
		AddonId:   addonID,
	})
	return err
}

func (c *ControlClient) RemoveAddonFromLibrary(ctx context.Context, libraryID, addonID int64) error {
	_, err := c.workshop.RemoveAddonFromLibrary(ctx, &manmanpb.RemoveAddonFromLibraryRequest{
		LibraryId: libraryID,
		AddonId:   addonID,
	})
	return err
}

func (c *ControlClient) AddLibraryReference(ctx context.Context, parentID, childID int64) error {
	_, err := c.workshop.AddLibraryReference(ctx, &manmanpb.AddLibraryReferenceRequest{
		ParentLibraryId: parentID,
		ChildLibraryId:  childID,
	})
	return err
}

func (c *ControlClient) RemoveLibraryReference(ctx context.Context, parentID, childID int64) error {
	_, err := c.workshop.RemoveLibraryReference(ctx, &manmanpb.RemoveLibraryReferenceRequest{
		ParentLibraryId: parentID,
		ChildLibraryId:  childID,
	})
	return err
}

// GetLibraryAddons returns addons in a library
func (c *ControlClient) GetLibraryAddons(ctx context.Context, libraryID int64) ([]*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.GetLibraryAddons(ctx, &manmanpb.GetLibraryAddonsRequest{
		LibraryId: libraryID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Addons, nil
}

// GetChildLibraries returns child libraries
func (c *ControlClient) GetChildLibraries(ctx context.Context, libraryID int64) ([]*manmanpb.WorkshopLibrary, error) {
	resp, err := c.workshop.GetChildLibraries(ctx, &manmanpb.GetChildLibrariesRequest{
		LibraryId: libraryID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Libraries, nil
}

// UpdateLibrary updates a library's name, description, and preset
func (c *ControlClient) UpdateLibrary(ctx context.Context, libraryID int64, name, description string, presetID int64) (*manmanpb.WorkshopLibrary, error) {
	resp, err := c.workshop.UpdateLibrary(ctx, &manmanpb.UpdateLibraryRequest{
		LibraryId:   libraryID,
		Name:        name,
		Description: description,
		PresetId:    presetID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to update library: %w", err)
	}
	return resp.Library, nil
}

// UpdateAddon updates an addon's name and description
func (c *ControlClient) UpdateAddon(ctx context.Context, addonID int64, name, description string) (*manmanpb.WorkshopAddon, error) {
	resp, err := c.workshop.UpdateAddon(ctx, &manmanpb.UpdateAddonRequest{
		AddonId:     addonID,
		Name:        name,
		Description: description,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to update addon: %w", err)
	}
	return resp.Addon, nil
}

// GameConfig-Library management methods (M6 #2365/#2370, plan #2359). The
// prior SGC-Library methods (AddLibraryToSGC/ListSGCLibraries/
// RemoveLibraryFromSGC/GetSGCLibraryAttachments) retired with
// sgc_workshop_libraries (NFR1); these are the sole library-attachment
// methods now.

func (c *ControlClient) AddLibraryToGameConfig(ctx context.Context, configID, libraryID, presetID, volumeID int64, pathOverride string) error {
	_, err := c.workshop.AddLibraryToGameConfig(ctx, &manmanpb.AddLibraryToGameConfigRequest{
		ConfigId:                 configID,
		LibraryId:                libraryID,
		PresetId:                 presetID,
		VolumeId:                 volumeID,
		InstallationPathOverride: pathOverride,
	})
	if err != nil {
		return fmt.Errorf("failed to add library to game config: %w", err)
	}
	return nil
}

func (c *ControlClient) RemoveLibraryFromGameConfig(ctx context.Context, configID, libraryID int64) error {
	_, err := c.workshop.RemoveLibraryFromGameConfig(ctx, &manmanpb.RemoveLibraryFromGameConfigRequest{
		ConfigId:  configID,
		LibraryId: libraryID,
	})
	if err != nil {
		return fmt.Errorf("failed to remove library from game config: %w", err)
	}
	return nil
}

func (c *ControlClient) ListGameConfigLibraries(ctx context.Context, configID int64) ([]*manmanpb.WorkshopLibrary, error) {
	resp, err := c.workshop.ListGameConfigLibraries(ctx, &manmanpb.ListGameConfigLibrariesRequest{
		ConfigId: configID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list game config libraries: %w", err)
	}
	return resp.Libraries, nil
}

func (c *ControlClient) GetGameConfigLibraryAttachments(ctx context.Context, configID int64) ([]*manmanpb.GameConfigWorkshopLibrary, error) {
	resp, err := c.workshop.GetGameConfigLibraryAttachments(ctx, &manmanpb.GetGameConfigLibraryAttachmentsRequest{
		ConfigId: configID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get game config library attachments: %w", err)
	}
	return resp.Attachments, nil
}

// ListLibraryMigrationConflicts lists every unresolved SGC->GC backfill
// conflict (FR12) for the resolution UI.
func (c *ControlClient) ListLibraryMigrationConflicts(ctx context.Context) ([]*manmanpb.WorkshopLibraryMigrationConflict, error) {
	resp, err := c.workshop.ListLibraryMigrationConflicts(ctx, &manmanpb.ListLibraryMigrationConflictsRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list library migration conflicts: %w", err)
	}
	return resp.Conflicts, nil
}

// ResolveLibraryMigrationConflict applies a union or override resolution to
// an SGC->GC backfill conflict (FR12). keepLibraryID is only meaningful
// (and required) when resolution == "override".
func (c *ControlClient) ResolveLibraryMigrationConflict(ctx context.Context, conflictID int64, resolution string, keepLibraryID int64) error {
	_, err := c.workshop.ResolveLibraryMigrationConflict(ctx, &manmanpb.ResolveLibraryMigrationConflictRequest{
		ConflictId:    conflictID,
		Resolution:    resolution,
		KeepLibraryId: keepLibraryID,
	})
	if err != nil {
		return fmt.Errorf("failed to resolve library migration conflict: %w", err)
	}
	return nil
}

// Path Preset Management

func (c *ControlClient) CreateAddonPathPreset(ctx context.Context, gameID int64, name, description, installationPath string) (*manmanpb.GameAddonPathPreset, error) {
	resp, err := c.workshop.CreateAddonPathPreset(ctx, &manmanpb.CreateAddonPathPresetRequest{
		GameId:           gameID,
		Name:             name,
		Description:      description,
		InstallationPath: installationPath,
	})
	if err != nil {
		return nil, err
	}
	return resp.Preset, nil
}

func (c *ControlClient) ListAddonPathPresets(ctx context.Context, gameID int64) ([]*manmanpb.GameAddonPathPreset, error) {
	resp, err := c.workshop.ListAddonPathPresets(ctx, &manmanpb.ListAddonPathPresetsRequest{
		GameId: gameID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Presets, nil
}

func (c *ControlClient) UpdateAddonPathPreset(ctx context.Context, presetID int64, name, description, installationPath string) error {
	_, err := c.workshop.UpdateAddonPathPreset(ctx, &manmanpb.UpdateAddonPathPresetRequest{
		PresetId:         presetID,
		Name:             name,
		Description:      description,
		InstallationPath: installationPath,
	})
	return err
}

func (c *ControlClient) DeleteAddonPathPreset(ctx context.Context, presetID int64) error {
	_, err := c.workshop.DeleteAddonPathPreset(ctx, &manmanpb.DeleteAddonPathPresetRequest{
		PresetId: presetID,
	})
	return err
}

// ============================================================================
// Backup Config methods
// ============================================================================

func (c *ControlClient) ListBackupConfigs(ctx context.Context, volumeID int64) ([]*manmanpb.BackupConfig, error) {
	resp, err := c.api.ListBackupConfigs(ctx, &manmanpb.ListBackupConfigsRequest{VolumeId: volumeID})
	if err != nil {
		return nil, err
	}
	return resp.Configs, nil
}

// ListBackupConfigItems lists every BackupConfig fleet-wide (no volume
// filter) with its volume/game-config/game display context
// (BackupConfigListItem, already populated server-side regardless of
// filter -- api/handlers/backup_config.go). Used to populate /backups'
// BackupConfig and Volume name-based filter pickers (task #2812's
// Implementation-phase refinement of the raw ID inputs Scaffold shipped)
// without a second RPC per volume.
func (c *ControlClient) ListBackupConfigItems(ctx context.Context) ([]*manmanpb.BackupConfigListItem, error) {
	resp, err := c.api.ListBackupConfigs(ctx, &manmanpb.ListBackupConfigsRequest{PageSize: 100})
	if err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// BackupConfigListFilter is the /backups fleet-wide "Backup configs" tab's
// optional filter set (FR10) plus paging, mirroring BackupListFilter's own
// convention: a zero VolumeID/GameConfigID means "no filter" on that field,
// and a nil Enabled means "no filter on enabled state" -- Enabled is a
// pointer, not a bool, specifically so "enabled=false" (show only disabled
// configs) is distinguishable from "unset" (show both), matching
// ListBackupConfigsRequest.enabled's own optional-bool shape
// (api_messages_backup.proto).
type BackupConfigListFilter struct {
	VolumeID     int64
	GameConfigID int64
	Enabled      *bool
	PageToken    string
	PageSize     int32
}

// ListBackupConfigsFleet lists BackupConfigs fleet-wide for the "Backup
// configs" tab (#2816, FR9-FR11) -- unlike ListBackupConfigs above (which
// always scopes to one volume for the Config Editor's Volumes tab), this
// forwards BackupConfigListFilter's optional volume/GameConfig/enabled
// filters onto the same ListBackupConfigsRequest and returns the full
// response so callers get both items (per-row volume/GameConfig/game
// display context, api_messages_backup.proto's BackupConfigListItem) and
// next_page_token for server-side pagination (NFR4).
func (c *ControlClient) ListBackupConfigsFleet(ctx context.Context, filter BackupConfigListFilter) (*manmanpb.ListBackupConfigsResponse, error) {
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	return c.api.ListBackupConfigs(ctx, &manmanpb.ListBackupConfigsRequest{
		VolumeId:     filter.VolumeID,
		GameConfigId: filter.GameConfigID,
		Enabled:      filter.Enabled,
		PageToken:    filter.PageToken,
		PageSize:     pageSize,
	})
}

func (c *ControlClient) CreateBackupConfig(ctx context.Context, volumeID int64, cadenceMinutes int32, backupPath string, enabled bool) (*manmanpb.BackupConfig, error) {
	resp, err := c.api.CreateBackupConfig(ctx, &manmanpb.CreateBackupConfigRequest{
		VolumeId:       volumeID,
		CadenceMinutes: cadenceMinutes,
		BackupPath:     backupPath,
		Enabled:        enabled,
	})
	if err != nil {
		return nil, err
	}
	return resp.Config, nil
}

// UpdateBackupConfig updates a BackupConfig's volume-level settings (FR14,
// #2363): cadence, backup path, enabled. There is no volume_id field here
// deliberately -- the API handler's UpdateBackupConfig never accepts one
// (manmanv2/api/handlers/backup_config.go), since BackupConfig.VolumeID is
// set once at creation and never reassigned.
func (c *ControlClient) UpdateBackupConfig(ctx context.Context, backupConfigID int64, cadenceMinutes int32, backupPath string, enabled bool) (*manmanpb.BackupConfig, error) {
	resp, err := c.api.UpdateBackupConfig(ctx, &manmanpb.UpdateBackupConfigRequest{
		BackupConfigId: backupConfigID,
		CadenceMinutes: cadenceMinutes,
		BackupPath:     backupPath,
		Enabled:        enabled,
	})
	if err != nil {
		return nil, err
	}
	return resp.Config, nil
}

func (c *ControlClient) DeleteBackupConfig(ctx context.Context, backupConfigID int64) error {
	_, err := c.api.DeleteBackupConfig(ctx, &manmanpb.DeleteBackupConfigRequest{BackupConfigId: backupConfigID})
	return err
}

// DeleteBackup deletes one backup run (FR7, FR8, task #2815) -- the API's
// DeleteBackup already deletes the S3 object first and only then
// soft-deletes the row, returning codes.FailedPrecondition when there is no
// S3 object yet (manmanv2/api/handlers/backup.go); this wrapper forwards
// that error as-is so the caller can render the precondition legibly
// instead of a generic failure.
func (c *ControlClient) DeleteBackup(ctx context.Context, backupID int64) error {
	_, err := c.api.DeleteBackup(ctx, &manmanpb.DeleteBackupRequest{BackupId: backupID})
	return err
}

func (c *ControlClient) TriggerBackup(ctx context.Context, sgcID, backupConfigID int64) (int64, error) {
	resp, err := c.api.TriggerBackup(ctx, &manmanpb.TriggerBackupRequest{
		ServerGameConfigId: sgcID,
		BackupConfigId:     backupConfigID,
	})
	if err != nil {
		return 0, err
	}
	return resp.BackupId, nil
}

// BackupListFilter is the /backups fleet-wide list's optional filter set
// (FR4) plus paging, mirroring ListBackupsRequest's own convention: every
// field's zero value ("" for Status/PageToken, 0 for the ID filters) means
// "no filter", not "filter on zero" (#2809, api_messages_backup.proto).
type BackupListFilter struct {
	ServerGameConfigID int64
	VolumeID           int64
	BackupConfigID     int64
	Status             string
	PageToken          string
	PageSize           int32
}

// ListBackups lists backup runs fleet-wide (FR1, FR4) -- unlike the
// per-SGC signature this replaces, no SGC scoping is assumed: a zero
// ServerGameConfigID in the filter means "every deployment", exactly like
// every other field. Forwards BackupListFilter onto the API's ListBackups
// RPC and returns the full response so callers get both the per-row
// display context (items -- deployment/volume names, #2809) and
// next_page_token for server-side pagination (NFR4).
func (c *ControlClient) ListBackups(ctx context.Context, filter BackupListFilter) (*manmanpb.ListBackupsResponse, error) {
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	return c.api.ListBackups(ctx, &manmanpb.ListBackupsRequest{
		ServerGameConfigId: filter.ServerGameConfigID,
		VolumeId:           filter.VolumeID,
		BackupConfigId:     filter.BackupConfigID,
		Status:             filter.Status,
		PageToken:          filter.PageToken,
		PageSize:           pageSize,
	})
}

// GetBackup fetches a single backup run by id (task #2814, FR6) -- the
// backup-run detail view's sole data source for the run itself. The API's
// GetBackup RPC returns codes.NotFound for an unknown id (backup.go); the
// handler maps that to a 404 rather than a bare 500.
func (c *ControlClient) GetBackup(ctx context.Context, backupID int64) (*manmanpb.Backup, error) {
	resp, err := c.api.GetBackup(ctx, &manmanpb.GetBackupRequest{BackupId: backupID})
	if err != nil {
		return nil, err
	}
	return resp.Backup, nil
}

// GetBackupDownloadURL issues a short-lived pre-signed public S3 GET URL for
// one completed backup run's archive, mirroring Workshop's
// GetCacheDownloadURL pattern (manmanv2/api/handlers/workshop/cache.go). The
// API returns codes.FailedPrecondition when the run has no S3 object yet
// (pending/running/failed); the handler maps that to an inline notice
// instead of a 500.
func (c *ControlClient) GetBackupDownloadURL(ctx context.Context, backupID int64) (*manmanpb.GetBackupDownloadURLResponse, error) {
	return c.api.GetBackupDownloadURL(ctx, &manmanpb.GetBackupDownloadURLRequest{BackupId: backupID})
}

// ListBackupConfigActions lists a BackupConfig's attached pre-backup Actions
// in execution order (task #2814, FR6; #2811 shipped the RPC). There is no
// per-run execution record in the schema -- the detail view resolves a run's
// Actions from its backup_config_id, not from the run itself, and must label
// that clearly rather than imply a per-run record (see handleBackupRunDetail
// in handlers_backups_fleet.go).
func (c *ControlClient) ListBackupConfigActions(ctx context.Context, backupConfigID int64) ([]*manmanpb.BackupConfigActionItem, error) {
	resp, err := c.api.ListBackupConfigActions(ctx, &manmanpb.ListBackupConfigActionsRequest{BackupConfigId: backupConfigID})
	if err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// AddBackupConfigAction attaches an existing Action to a BackupConfig at an
// explicit, dense (0-based) display_order position (task #2817, FR13) --
// the position an operator sees in the current list, not a sparse/gapped
// value (api/handlers/backup_config.go's own doc comment on this RPC).
func (c *ControlClient) AddBackupConfigAction(ctx context.Context, backupConfigID, actionID int64, displayOrder int32) error {
	_, err := c.api.AddBackupConfigAction(ctx, &manmanpb.AddBackupConfigActionRequest{
		BackupConfigId: backupConfigID,
		ActionId:       actionID,
		DisplayOrder:   displayOrder,
	})
	return err
}

// RemoveBackupConfigAction detaches one Action from a BackupConfig (task
// #2817, FR14) -- this only removes the attachment, never the Action
// definition itself (FR11, C30).
func (c *ControlClient) RemoveBackupConfigAction(ctx context.Context, backupConfigID, actionID int64) error {
	_, err := c.api.RemoveBackupConfigAction(ctx, &manmanpb.RemoveBackupConfigActionRequest{
		BackupConfigId: backupConfigID,
		ActionId:       actionID,
	})
	return err
}

// ReorderBackupConfigActions submits the full desired execution order for a
// BackupConfig's attached Actions (task #2817, FR15) -- actionIDs must be
// exactly the config's current attached-action set, just permuted; the API
// rejects anything else with codes.InvalidArgument
// (api/handlers/backup_config.go), which the caller renders inline.
func (c *ControlClient) ReorderBackupConfigActions(ctx context.Context, backupConfigID int64, actionIDs []int64) error {
	_, err := c.api.ReorderBackupConfigActions(ctx, &manmanpb.ReorderBackupConfigActionsRequest{
		BackupConfigId: backupConfigID,
		ActionIds:      actionIDs,
	})
	return err
}

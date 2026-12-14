package postgres

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/whale-net/everything/manmanv2/api/repository"
)

// NewRepository creates a new repository from an existing connection pool.
func NewRepository(pool *pgxpool.Pool) *repository.Repository {
	return &repository.Repository{
		Servers:                     NewServerRepository(pool),
		Games:                       NewGameRepository(pool),
		GameConfigs:                 NewGameConfigRepository(pool),
		ServerGameConfigs:           NewServerGameConfigRepository(pool),
		GameConfigWorkshopLibraries: NewGameConfigWorkshopLibraryRepository(pool),
		Sessions:                    NewSessionRepository(pool),
		ServerCapabilities:          NewServerCapabilityRepository(pool),
		LogReferences:               NewLogReferenceRepository(pool),
		Backups:                     NewBackupRepository(pool),
		BackupConfigs:               NewBackupConfigRepository(pool),
		ServerPorts:                 NewServerPortRepository(pool),
		ServerPortRanges:            NewServerPortRangeRepository(pool),
		ConfigurationStrategies:     NewConfigurationStrategyRepository(pool),
		ConfigurationPatches:        NewConfigurationPatchRepository(pool),
		GameConfigVolumes:           NewGameConfigVolumeRepository(pool),
		PatchScopes:                 NewConfigurationPatchRepository(pool),
		VolumeScopes:                NewGameConfigVolumeRepository(pool),
		ActionScopes:                NewActionRepository(pool),
		WorkshopAddons:              NewWorkshopAddonRepository(pool),
		WorkshopInstallations:       NewWorkshopInstallationRepository(pool),
		WorkshopLibraries:           NewWorkshopLibraryRepository(pool),
		WorkshopBatchJobs:           NewWorkshopBatchJobRepository(pool),
		AddonPathPresets:            NewAddonPathPresetRepository(pool),
		PendingRestarts:             NewPendingRestartRepository(pool),
		WorkshopCache:               NewWorkshopCacheRepository(pool),
		Actions:                     NewActionRepository(pool),
	}
}

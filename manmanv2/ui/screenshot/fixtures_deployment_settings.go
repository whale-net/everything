package main

import (
	"github.com/a-h/templ"

	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Deployment page Settings tab for vanilla on host-01, mirroring
// 31-deployment-settings.html.
func init() {
	Register(Fixture{
		Key:       "deployment-settings",
		Wireframe: "31-deployment-settings.html",
		Title:     "vanilla on host-01",
		Page:      deploymentSettingsFixturePage,
	})
}

func deploymentSettingsFixturePage() templ.Component {
	data := deploymentFixtureData()
	data.Tab = pages.DeploymentTabSettings
	data.Env = []pages.DeploymentEnvSetting{
		{Key: "BACKUPS", Value: "false", Source: components.SourceConfig, ConfigURL: components.ConfigPageURL(1, 11) + "#env-BACKUPS"},
		{Key: "SERVER_NAME", Value: "Midgard", Source: components.SourceConfig, ConfigURL: components.ConfigPageURL(1, 11) + "#env-SERVER_NAME"},
		{Key: "SERVER_PUBLIC", Value: "true", Source: components.SourceDeploymentOverride},
		{Key: "TZ", Value: "Etc/UTC", Source: components.SourceGameDefault},
	}
	data.Ports = []pages.DeploymentPortSetting{
		{ContainerPort: 2456, HostPort: 2500, Protocol: "UDP", Source: components.SourceDeploymentOverride},
	}
	data.Volumes = []pages.DeploymentVolume{
		{Name: "world", VolumeType: "bind", HostSubpath: "/srv/manman/sgc-prod-41/world", ContainerPath: "/config/worlds_local", BackupConfigIDs: []int64{1}},
		{Name: "config", VolumeType: "bind", HostSubpath: "/srv/manman/sgc-prod-41/config", ContainerPath: "/config"},
		{Name: "server-files", VolumeType: "named", HostSubpath: "manman-sgc-prod-41-server-files", ContainerPath: "/opt/valheim"},
	}
	data.Files = []pages.ConfigFileEntry{
		{StrategyID: 7, Name: "ValheimPlus", TargetPath: "/config/bepinex/valheim_plus.cfg", Format: "ini"},
	}
	return pages.DeploymentPage(data)
}

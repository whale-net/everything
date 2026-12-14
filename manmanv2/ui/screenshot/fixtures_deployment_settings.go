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
	data.Settings = pages.DeploymentSettings{
		Frame: components.EditorFrameData{
			Scope:      "deployment:101:settings",
			Version:    3,
			SaveURL:    pages.DeploymentSettingsURL(101),
			DiscardURL: pages.DeploymentSettingsURL(101),
			State:      components.EditorInvalid,
			Changes:    1,
			Errors:     []components.FieldError{{Field: "Port 2456/udp", Message: "Outside host-01's allowed ranges"}},
		},
		Env: []pages.DeploymentEnvRow{
			{Key: "SERVER_PUBLIC", Value: "true", Source: components.SourceDeploymentOverride, InheritedValue: "false", InheritedSource: components.SourceConfig},
			{Key: "BACKUPS", Value: "false", Source: components.SourceConfig, ConfigURL: components.ConfigPageURL(1, 11) + "#env-BACKUPS"},
			{Key: "SERVER_NAME", Value: "Midgard", Source: components.SourceConfig, ConfigURL: components.ConfigPageURL(1, 11) + "#env-SERVER_NAME"},
			{Key: "TZ", Value: "Etc/UTC", Source: components.SourceGameDefault},
		},
		Ports: []pages.DeploymentPortRow{
			{ContainerPort: "2456", Protocol: "UDP", HostPort: "2500", Error: "Outside host-01's allowed ranges"},
		},
		PortRanges: []string{"2456-2470/udp", "8200-8300/udp"},
		ServerName: "host-01",
		ServerURL:  components.ServersURL(1),
	}
	data.Volumes = []pages.DeploymentVolume{
		{Name: "world", VolumeType: "bind", HostSubpath: "/srv/manman/sgc-prod-41/world", ContainerPath: "/config/worlds_local", BackupConfigIDs: []int64{1}},
		{Name: "config", VolumeType: "bind", HostSubpath: "/srv/manman/sgc-prod-41/config", ContainerPath: "/config"},
		{Name: "server-files", VolumeType: "named", HostSubpath: "manman-sgc-prod-41-server-files", ContainerPath: "/opt/valheim"},
	}
	data.Files = []pages.DeploymentFileEntry{
		{ConfigFileEntry: pages.ConfigFileEntry{StrategyID: 7, Name: "ValheimPlus", TargetPath: "/config/bepinex/valheim_plus.cfg", Format: "ini"}, ConfigPatches: 2},
	}
	return pages.DeploymentPage(data)
}

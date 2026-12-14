package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Patches editors for Minecraft's vanilla config: server.properties at the
// config level (24-config-patches.html) and ops.json on host-01
// (26-deployment-patches.html).
func init() {
	Register(Fixture{
		Key:       "config-patches",
		Wireframe: "24-config-patches.html",
		Title:     "server.properties - vanilla",
		Page:      func() templ.Component { return pages.PatchesEditorPage(configPatchesFixtureData()) },
	})
	Register(Fixture{
		Key:       "deployment-patches",
		Wireframe: "26-deployment-patches.html",
		Title:     "ops.json - vanilla on host-01",
		Page:      func() templ.Component { return pages.PatchesEditorPage(deploymentPatchesFixtureData()) },
	})
}

func patchesFixtureFiles(url func(int64) string, active int64, deployment bool) []pages.PatchEditorFile {
	files := []pages.PatchEditorFile{
		{StrategyID: 1, Name: "server.properties", TargetPath: "/data/server.properties", Format: "properties", Group: "data", GroupPath: "/data", ConfigPatches: 3, DeploymentPatches: 1},
		{StrategyID: 2, Name: "whitelist.json", TargetPath: "/data/whitelist.json", Format: "json", Group: "data", GroupPath: "/data", ConfigPatches: 1, FromGameTemplate: true},
		{StrategyID: 3, Name: "ops.json", TargetPath: "/data/ops.json", Format: "json", Group: "data", GroupPath: "/data", DeploymentPatches: 1, FromGameTemplate: true},
	}
	if !deployment {
		files = append(files, pages.PatchEditorFile{StrategyID: 4, Name: "motd.yml", TargetPath: "/plugins/motd.yml", Format: "yaml"})
	}
	for i := range files {
		files[i].URL = url(files[i].StrategyID)
		files[i].Active = files[i].StrategyID == active
	}
	return files
}

func patchesFixturePath(deployment bool) []components.LevelPathItem {
	path := []components.LevelPathItem{
		{Level: components.LevelGame, Name: "Minecraft", URL: components.GamePageURL(1)},
		{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
	}
	if deployment {
		path = append(path, components.LevelPathItem{Level: components.LevelDeployment, Name: "host-01", URL: components.DeploymentPageURL(101)})
	}
	return append(path, components.LevelPathItem{Name: "Config files"})
}

func configPatchesFixtureData() pages.PatchesEditorData {
	u := func(id int64) string { return components.ConfigPatchesEditorURL(1, 11, id) }
	p1Rows := []pages.PatchKV{{Key: "online-mode", Value: "true"}, {Key: "max-players", Value: "20"}, {Key: "difficulty", Value: "hard"}, {Key: "pvp", Value: "true"}, {Key: "motd", Value: "ManManV2 Minecraft Server"}}
	p2Rows := []pages.PatchKV{{Key: "max-players", Value: "40"}, {Key: "view-distanse", Value: "12"}, {Key: "spawn-protection", Value: "off"}}
	preview := []pages.PatchPreviewLine{
		{Text: "difficulty=hard", Source: "P1", Level: components.LevelConfig},
		{Text: "max-players=40", Source: "P2", Level: components.LevelConfig},
		{Text: "motd=ManManV2 Minecraft Server", Source: "P1", Level: components.LevelConfig},
		{Text: "online-mode=true", Source: "P1", Level: components.LevelConfig},
		{Text: "pvp=true", Source: "P1", Level: components.LevelConfig},
		{Text: "spawn-protection=off", Source: "P2", Level: components.LevelConfig},
		{Text: "view-distanse=12", Source: "P2", Level: components.LevelConfig},
	}
	for i := range preview {
		preview[i].Number = i + 1
	}
	return pages.PatchesEditorData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "server.properties - vanilla", User: fixtureUser, Servers: gamesFixtureServers},
			Active: components.SectionGames,
		},
		Path:       patchesFixturePath(false),
		Level:      pages.PatchesEditorLevelConfig,
		OwnerName:  "vanilla",
		GameID:     1,
		ConfigID:   11,
		ConfigName: "vanilla",
		StrategyID: 1,
		FileName:   "server.properties",
		TargetPath: "/data/server.properties",
		FileFormat: "properties",
		FileKind:   "properties",
		Files:      patchesFixtureFiles(u, 1, false),
		Volumes:    []pages.PatchEditorVolume{{VolumeID: 1, Name: "data (/data)"}, {VolumeID: 2, Name: "plugins (/plugins)"}},
		VolumeID:   1,
		Selected:   pages.PatchKeyForID(1),
		Patches: []pages.PatchEditorRow{
			{PatchID: 1, Order: 1, Label: "Base Minecraft settings", VolumeID: 1, RowsMode: true, Rows: p1Rows, Edited: true,
				Content: pages.PropertiesContent(p1Rows, false)},
			{Order: 2, Label: "Bigger world", VolumeID: 1, RowsMode: true, Rows: p2Rows, Edited: true,
				Content: pages.PropertiesContent(p2Rows, false)},
			{PatchID: 3, Order: 3, VolumeID: 1, Disabled: true, RowsMode: true, Rows: []pages.PatchKV{{Key: "white-list", Value: "true"}}, Content: "white-list=true"},
		},
		DeploymentLayers: []pages.PatchDeploymentLayer{{
			Name: "host-01", URL: components.DeploymentPatchesEditorURL(101, 1),
			Patches: []pages.PatchLayerRow{{Label: "Patch 1", Lines: []string{"motd=ManManV2 Dev Server - SGC Override"}, Conflicts: []string{"motd"}}},
		}},
		Deployments: []pages.PatchDeploymentStart{
			{Name: "host-01", URL: components.DeploymentPageURL(101), Status: "running", NeedsRestart: true},
			{Name: "host-04", URL: components.DeploymentPageURL(104), Status: "stopped"},
		},
		Preview: pages.PatchPreview{
			Lines: preview,
			Note:  "No base template: only patched values are shown. The rest comes from the file already on each deployment's volume. Deployment patches apply on top of this, per deployment. Merging rewrites the whole file: keys are sorted and comments are dropped.",
		},
		Frame: components.EditorFrameData{
			Scope: "config:11:patches:1", Version: 7, SaveURL: u(1), DiscardURL: u(1),
			State: components.EditorSaveFailed, Changes: 2,
			SaveError: "the control API did not answer.",
		},
	}
}

func deploymentPatchesFixtureData() pages.PatchesEditorData {
	u := func(id int64) string { return components.DeploymentPatchesEditorURL(101, id) }
	live := &manmanpb.Session{SessionId: 501, Status: "running", StartedAt: fixtureNow.Add(-3 * time.Hour).Unix()}
	path := patchesFixturePath(true)
	return pages.PatchesEditorData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "ops.json - vanilla on host-01", User: fixtureUser, Servers: gamesFixtureServers},
			Active: components.SectionGames,
		},
		Path:         path,
		Level:        pages.PatchesEditorLevelDeployment,
		OwnerName:    "vanilla on host-01",
		GameID:       1,
		ConfigID:     11,
		SGCID:        101,
		ConfigName:   "vanilla",
		ServerName:   "host-01",
		StrategyID:   3,
		FileName:     "ops.json",
		TargetPath:   "/data/ops.json",
		FileFormat:   "json",
		FileKind:     "json",
		BaseTemplate: "[]",
		Files:        patchesFixtureFiles(u, 3, true),
		Volumes:      []pages.PatchEditorVolume{{VolumeID: 1, Name: "data (/data)"}},
		VolumeID:     1,
		Patches: []pages.PatchEditorRow{
			{PatchID: 9, Order: 1, Label: "Admins on this server", VolumeID: 1, Format: "json_patch", Edited: true, NeedsRestart: true,
				Content: "[\n  {\"op\": \"add\", \"path\": \"/-\", \"value\": {\"name\": \"Steve_Builds\", \"uuid\": \"069a79f4-…\", \"level\": 4}},\n  {\"op\": \"replace\", \"path\": \"/0/level\", \"value\": \"3\"},\n  {\"op\": \"add\", \"path\": \"/-\", \"value\": {\"name\": \"Alex_Mod\", \"level\": 2}\n]"},
		},
		HasHeader: true,
		Header: components.DeploymentHeaderData{
			SGCID: 101, Path: path[:3], Name: "vanilla on host-01", Latest: live,
			Connect: components.BuildConnectAddressView("203.0.113.7", []*manmanpb.PortBinding{{ContainerPort: 25565, HostPort: 25565, Protocol: "TCP"}}),
		},
		Rail: components.DeploymentRailData{
			Status: "running", ServerName: "host-01", ServerURL: components.ServersURL(1), ServerStatus: "online",
			ConfigName: "vanilla", ConfigURL: components.ConfigPageURL(1, 11), LiveSession: live,
			Links: components.DeploymentQuickLinks(101, 1, 1, 11), User: fixtureUser, Now: fixtureNow,
		},
		Running:      true,
		NeedsRestart: true,
		Preview: pages.PatchPreview{
			Lines: []pages.PatchPreviewLine{
				{Number: 1, Text: "["},
				{Number: 2, Text: "  {", Source: "host-01 P1", Level: components.LevelDeployment},
				{Number: 3, Text: `    "level": "3",`, Source: "host-01 P1", Level: components.LevelDeployment},
				{Number: 4, Text: `    "name": "Steve_Builds",`, Source: "host-01 P1", Level: components.LevelDeployment},
				{Number: 5, Text: `    "uuid": "069a79f4-…"`, Source: "host-01 P1", Level: components.LevelDeployment},
				{Number: 6, Text: "  }", Source: "host-01 P1", Level: components.LevelDeployment},
				{Number: 7, Text: "]"},
			},
			Omitted: []string{"host-01 P1 op 3 is left out of the preview until it is valid JSON."},
		},
		Frame: components.EditorFrameData{
			Scope: "deployment:101:patches:3", Version: 3, SaveURL: u(3), DiscardURL: u(3),
			State: components.EditorInvalid, Changes: 1,
			Errors: []components.FieldError{{Field: pages.PatchFieldName(0, "content"), Message: "patch 1 is not valid JSON: unexpected end of JSON input"}},
		},
	}
}

package main

import (
	"github.com/a-h/templ"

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

func patchesFixtureFiles(url func(int64) string, active int64) []pages.PatchEditorFile {
	files := []pages.PatchEditorFile{
		{StrategyID: 1, Name: "server.properties", TargetPath: "/data/server.properties", Format: "properties"},
		{StrategyID: 2, Name: "whitelist.json", TargetPath: "/data/whitelist.json", Format: "json"},
		{StrategyID: 3, Name: "ops.json", TargetPath: "/data/ops.json", Format: "json"},
	}
	for i := range files {
		files[i].URL = url(files[i].StrategyID)
		files[i].Active = files[i].StrategyID == active
	}
	return files
}

func configPatchesFixtureData() pages.PatchesEditorData {
	u := func(id int64) string { return components.ConfigPatchesEditorURL(1, 11, id) }
	return pages.PatchesEditorData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "server.properties - vanilla", User: fixtureUser, Servers: gamesFixtureServers},
			Active: components.SectionGames,
		},
		Path: []components.LevelPathItem{
			{Level: components.LevelGame, Name: "Minecraft", URL: components.GamePageURL(1)},
			{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
		},
		Level:      pages.PatchesEditorLevelConfig,
		OwnerName:  "vanilla",
		StrategyID: 1,
		FileName:   "server.properties",
		TargetPath: "/data/server.properties",
		FileFormat: "properties",
		Files:      patchesFixtureFiles(u, 1),
		Volumes:    []pages.PatchEditorVolume{{VolumeID: 1, Name: "data (/data)"}, {VolumeID: 2, Name: "plugins (/plugins)"}},
		Patches: []pages.PatchEditorRow{
			{PatchID: 1, Order: 1, Label: "Base Minecraft settings", VolumeID: 1, Format: "properties",
				Content: "online-mode=true\nmax-players=20\ndifficulty=hard\npvp=true\nmotd=ManManV2 Minecraft Server"},
			{Order: 2, Label: "Bigger world", VolumeID: 1, Format: "properties",
				Content: "max-players=40\nview-distanse=12\nspawn-protection=off"},
			{PatchID: 3, Order: 3, VolumeID: 1, Format: "properties", Disabled: true, Content: "white-list=true"},
		},
		Frame: components.EditorFrameData{
			Scope: "config:11:patches:1", Version: 7, SaveURL: u(1), DiscardURL: u(1),
			State: components.EditorDirty, Changes: 2,
			SaveError: "the control API did not answer.",
		},
	}
}

func deploymentPatchesFixtureData() pages.PatchesEditorData {
	u := func(id int64) string { return components.DeploymentPatchesEditorURL(101, id) }
	return pages.PatchesEditorData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "ops.json - vanilla on host-01", User: fixtureUser, Servers: gamesFixtureServers},
			Active: components.SectionGames,
		},
		Path: []components.LevelPathItem{
			{Level: components.LevelGame, Name: "Minecraft", URL: components.GamePageURL(1)},
			{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
			{Level: components.LevelDeployment, Name: "host-01", URL: components.DeploymentPageURL(101)},
		},
		Level:      pages.PatchesEditorLevelDeployment,
		OwnerName:  "vanilla on host-01",
		StrategyID: 3,
		FileName:   "ops.json",
		TargetPath: "/data/ops.json",
		FileFormat: "json",
		Files:      patchesFixtureFiles(u, 3),
		Volumes:    []pages.PatchEditorVolume{{VolumeID: 1, Name: "data (/data)"}},
		Patches: []pages.PatchEditorRow{
			{PatchID: 9, Order: 1, Label: "Admins on this server", VolumeID: 1, Format: "json_patch",
				Content: "[\n  {\"op\": \"add\", \"path\": \"/-\", \"value\": {\"name\": \"Steve_Builds\", \"level\": 4}},\n  {\"op\": \"replace\", \"path\": \"/0/level\", \"value\": \"3\"},\n  {\"op\": \"add\", \"path\": \"/-\", \"value\": {\"name\": \"Alex_Mod\", \"level\": 2}\n]"},
		},
		Frame: components.EditorFrameData{
			Scope: "deployment:101:patches:3", Version: 3, SaveURL: u(3), DiscardURL: u(3),
			State: components.EditorInvalid, Changes: 1,
			Errors: []components.FieldError{{Field: pages.PatchFieldName(0, "content"), Message: "patch 1 is not valid JSON: unexpected end of JSON input"}},
		},
	}
}

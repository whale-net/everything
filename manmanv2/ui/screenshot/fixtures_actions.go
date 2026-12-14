package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Actions editor for Valheim's vanilla config with Broadcast message
// overridden and a save that hit a newer version, mirroring
// 21-config-actions.html.
func init() {
	Register(Fixture{
		Key:       "config-actions",
		Wireframe: "21-config-actions.html",
		Title:     "vanilla actions - Valheim",
		Page:      func() templ.Component { return actionsFixturePage(configActionsFixtureData()) },
	})
	Register(Fixture{
		Key:       "game-actions",
		Wireframe: "21-config-actions.html",
		Title:     "Valheim actions",
		Page:      func() templ.Component { return actionsFixturePage(gameActionsFixtureData()) },
	})
}

func actionsFixtureLayout(title string) components.LayoutData {
	return components.LayoutData{Title: title, Active: "games", User: fixtureUser, Servers: gamesFixtureServers}
}

func actionsFixturePage(data pages.ActionsEditorData) templ.Component {
	return pages.ActionsEditor(actionsFixtureLayout(data.EntityName+" actions"), data)
}

var (
	fixtureSaveWorld = &manmanpb.ActionDefinition{
		ActionId: 1, Name: "save", Label: "Save world", CommandTemplate: "save",
		Description: "Flushes the world to disk.", Enabled: true, ButtonStyle: "primary",
	}
	fixtureBroadcast = &manmanpb.ActionDefinition{
		ActionId: 2, Name: "broadcast", Label: "Broadcast message", CommandTemplate: "say {{ .message }}",
		Description: "Shows a message to everyone online.", Enabled: true, ButtonStyle: "primary",
		InputFields: []*manmanpb.ActionInputField{{FieldId: 1, Name: "message", Label: "Message", FieldType: "text", Required: true}},
	}
	fixtureDevCommands = &manmanpb.ActionDefinition{
		ActionId: 3, Name: "devcommands", Label: "Enable dev commands", CommandTemplate: "devcommands",
		Enabled: true, ButtonStyle: "warning",
	}
)

func configActionsFixtureData() pages.ActionsEditorData {
	override := &manmanpb.ActionDefinition{
		ActionId: 21, Name: "broadcast", Label: "Broadcast message", CommandTemplate: "say [Midgard] {{ .message }}",
		Description: "Shows a message to everyone online.", Enabled: true, ButtonStyle: "primary",
		InputFields: []*manmanpb.ActionInputField{{FieldId: 11, Name: "message", Label: "Message", FieldType: "text", Required: true}},
	}
	return pages.ActionsEditorData{
		Level:      components.LevelConfig,
		GameID:     1,
		ConfigID:   11,
		EntityName: "vanilla",
		LevelPath: []components.LevelPathItem{
			{Level: components.LevelGame, Name: "Valheim", URL: components.GamePageURL(1)},
			{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
			{Name: "Actions"},
		},
		Frame: components.EditorFrameData{
			Scope:      "game_config:11:actions",
			Version:    4,
			SaveURL:    components.ConfigActionsEditorURL(1, 11),
			DiscardURL: components.ConfigActionsEditorURL(1, 11) + "?fragment=form",
			State:      components.EditorConflict,
			Changes:    1,
			Conflict:   &components.EditorConflictInfo{CurrentVersion: 5, SavedBy: "sam", SavedAt: time.Date(2026, 12, 14, 14, 32, 0, 0, time.UTC)},
		},
		Rows: []pages.ActionEditorRow{
			{Kind: pages.ActionRowInherited, GameActionID: 1, GameAction: fixtureSaveWorld},
			{Kind: pages.ActionRowInherited, GameActionID: 2, GameAction: fixtureBroadcast, Action: override},
			{Kind: pages.ActionRowInherited, GameActionID: 3, GameAction: fixtureDevCommands, Hidden: true},
			{Kind: pages.ActionRowOwn, Action: &manmanpb.ActionDefinition{
				ActionId: 31, Name: "resetevents", Label: "Reset raids", CommandTemplate: "resetevents",
				Description: "Clears queued raid events.", Enabled: true, ButtonStyle: "danger",
				RequiresConfirmation: true, ConfirmationMessage: "Reset all raids?",
			}},
		},
		FieldTypes:   []string{"text", "number", "select", "textarea", "checkbox", "radio", "email", "url"},
		ButtonStyles: []string{"primary", "secondary", "success", "danger", "warning", "info", "light", "dark"},
		IconOptions:  []pages.ActionIconOption{{Class: "", Label: "None"}, {Class: "fa-save", Label: "Save"}},
		Selected:     pages.ActionItemKey(1),
	}
}

func gameActionsFixtureData() pages.ActionsEditorData {
	data := configActionsFixtureData()
	data.Level = components.LevelGame
	data.ConfigID = 0
	data.EntityName = "Valheim"
	data.LevelPath = []components.LevelPathItem{
		{Level: components.LevelGame, Name: "Valheim", URL: components.GamePageURL(1)},
		{Name: "Actions"},
	}
	data.Frame = components.EditorFrameData{
		Scope:      "game:1:actions",
		Version:    7,
		SaveURL:    components.GameActionsEditorURL(1),
		DiscardURL: components.GameActionsEditorURL(1) + "?fragment=form",
	}
	data.Rows = []pages.ActionEditorRow{
		{Kind: pages.ActionRowOwn, Action: fixtureSaveWorld},
		{Kind: pages.ActionRowOwn, Action: fixtureBroadcast},
		{Kind: pages.ActionRowOwn, Action: fixtureDevCommands},
	}
	data.Selected = pages.ActionItemKey(1)
	return data
}

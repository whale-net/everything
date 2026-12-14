package main

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// actionFieldTypes are the input field types the actions editor offers.
var actionFieldTypes = []string{"text", "number", "select", "textarea", "checkbox", "radio", "email", "url"}

// actionButtonStyles are the button style hints the actions editor offers.
var actionButtonStyles = []string{"primary", "secondary", "success", "danger", "warning", "info", "light", "dark"}

// getIconOptions returns common Font Awesome icons for action buttons
func getIconOptions() []pages.ActionIconOption {
	return []pages.ActionIconOption{
		{Class: "", Label: "None"},
		{Class: "fa-play", Label: "Play"},
		{Class: "fa-stop", Label: "Stop"},
		{Class: "fa-pause", Label: "Pause"},
		{Class: "fa-save", Label: "Save"},
		{Class: "fa-trash", Label: "Trash"},
		{Class: "fa-power-off", Label: "Power Off"},
		{Class: "fa-refresh", Label: "Refresh"},
		{Class: "fa-redo", Label: "Redo"},
		{Class: "fa-bomb", Label: "Bomb"},
		{Class: "fa-wrench", Label: "Wrench"},
		{Class: "fa-cog", Label: "Settings"},
		{Class: "fa-terminal", Label: "Terminal"},
		{Class: "fa-server", Label: "Server"},
		{Class: "fa-database", Label: "Database"},
		{Class: "fa-upload", Label: "Upload"},
		{Class: "fa-download", Label: "Download"},
		{Class: "fa-warning", Label: "Warning"},
		{Class: "fa-info-circle", Label: "Info"},
		{Class: "fa-bell", Label: "Bell"},
		{Class: "fa-comment", Label: "Comment"},
		{Class: "fa-users", Label: "Users"},
		{Class: "fa-user", Label: "User"},
		{Class: "fa-map", Label: "Map"},
		{Class: "fa-gamepad", Label: "Gamepad"},
	}
}

// handleGameActions serves the game-level actions editor at
// /games/{gid}/actions.
func (app *App) handleGameActions(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "games" || parts[2] != "actions" {
		http.NotFound(w, r)
		return
	}
	gameID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	app.handleActionsEditor(w, r, actionScopeRef{Level: "game", GameID: gameID})
}

// handleConfigActions serves the config-level actions editor at
// /games/{gid}/configs/{cid}/actions.
func (app *App) handleConfigActions(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "games" || parts[2] != "configs" || parts[4] != "actions" {
		http.NotFound(w, r)
		return
	}
	gameID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		http.Error(w, "Invalid game ID", http.StatusBadRequest)
		return
	}
	configID, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		http.Error(w, "Invalid config ID", http.StatusBadRequest)
		return
	}
	app.handleActionsEditor(w, r, actionScopeRef{Level: "game_config", GameID: gameID, ConfigID: configID})
}

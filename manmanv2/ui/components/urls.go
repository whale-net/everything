package components

import (
	"fmt"
	"net/url"
)

// URL helpers every SPA page and editor links through. Editors that have
// not landed yet point at today's routes.

// GamesTreeURL returns the Games tree, optionally with a selection key.
func GamesTreeURL(sel string) string {
	if sel == "" {
		return "/games"
	}
	return "/games?sel=" + url.QueryEscape(sel)
}

func GamePageURL(gameID int64) string { return fmt.Sprintf("/games/%d", gameID) }

func ConfigPageURL(gameID, configID int64) string {
	return fmt.Sprintf("/games/%d/configs/%d", gameID, configID)
}

func DeploymentPageURL(sgcID int64) string { return fmt.Sprintf("/deployments/%d", sgcID) }

func GameActionsEditorURL(gameID int64) string { return fmt.Sprintf("/games/%d/actions", gameID) }

func ConfigActionsEditorURL(gameID, configID int64) string {
	return ConfigPageURL(gameID, configID) + "/actions"
}

// ConfigVolumesEditorURL opens the config's volumes editor.
func ConfigVolumesEditorURL(gameID, configID int64) string {
	return ConfigPageURL(gameID, configID) + "/volumes"
}

// ConfigPatchesEditorURL opens the config-level patch editor for one file
// (strategy), or the config's first file when strategyID is zero.
func ConfigPatchesEditorURL(gameID, configID, strategyID int64) string {
	return withStrategyPath(ConfigPageURL(gameID, configID)+"/patches", strategyID)
}

// DeploymentPatchesEditorURL opens the deployment-level patch editor for one
// file (strategy), or the first file when strategyID is zero.
func DeploymentPatchesEditorURL(sgcID, strategyID int64) string {
	return withStrategyPath(DeploymentPageURL(sgcID)+"/patches", strategyID)
}

func ActivityURL() string { return "/activity" }

func SessionURL(sessionID int64) string { return fmt.Sprintf("/sessions/%d", sessionID) }

// ServersURL returns the Servers page, with hostID's manage pane open when non-zero.
func ServersURL(hostID int64) string {
	if hostID == 0 {
		return "/servers"
	}
	return fmt.Sprintf("/servers/%d", hostID)
}

func BackupsURL() string { return "/backups" }

// WorkshopURL returns the Workshop page, optionally on a named tab.
func WorkshopURL(tab string) string {
	if tab == "" {
		return "/workshop"
	}
	return "/workshop?tab=" + url.QueryEscape(tab)
}

// WorkshopInstallsURL returns the Workshop Installs tab for a game, with a
// deployment expanded; a zero id leaves that choice to the page.
func WorkshopInstallsURL(gameID, deploymentID int64) string {
	u := WorkshopURL("installs")
	if gameID != 0 {
		u += fmt.Sprintf("&game_id=%d", gameID)
	}
	if deploymentID != 0 {
		u += fmt.Sprintf("&deployment_id=%d", deploymentID)
	}
	return u
}

func withStrategyPath(base string, strategyID int64) string {
	if strategyID == 0 {
		return base
	}
	return fmt.Sprintf("%s/%d", base, strategyID)
}

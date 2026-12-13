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

// ConfigVolumesEditorURL points at the Config page until the volumes editor
// lands; today's volume routes are POST-only.
func ConfigVolumesEditorURL(gameID, configID int64) string {
	return ConfigPageURL(gameID, configID)
}

// ConfigPatchesEditorURL opens the config-level patch editor, scoped to one
// strategy when strategyID is non-zero.
func ConfigPatchesEditorURL(gameID, configID, strategyID int64) string {
	return withStrategy(ConfigPageURL(gameID, configID)+"/editor", strategyID)
}

// DeploymentPatchesEditorURL opens the deployment-level patch editor.
func DeploymentPatchesEditorURL(sgcID, strategyID int64) string {
	return withStrategy(DeploymentPageURL(sgcID)+"/patches", strategyID)
}

func ActivityURL() string { return "/activity" }

func SessionURL(sessionID int64) string { return fmt.Sprintf("/sessions/%d", sessionID) }

// ServersURL returns the Servers page, with hostID's quick look open when non-zero.
func ServersURL(hostID int64) string {
	if hostID == 0 {
		return "/infrastructure"
	}
	return fmt.Sprintf("/infrastructure?manage=%d", hostID)
}

func BackupsURL() string { return "/backups" }

// WorkshopURL returns the Workshop page, optionally on a named tab.
func WorkshopURL(tab string) string {
	if tab == "" {
		return "/workshop"
	}
	return "/workshop?tab=" + url.QueryEscape(tab)
}

func withStrategy(base string, strategyID int64) string {
	if strategyID == 0 {
		return base
	}
	return fmt.Sprintf("%s?strategy=%d", base, strategyID)
}

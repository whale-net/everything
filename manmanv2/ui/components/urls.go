package components

// URL helpers every SPA page and editor links through. Editors that have
// not landed yet point at today's routes.

// GamesTreeURL returns the Games tree, optionally with a selection key.
func GamesTreeURL(sel string) string { return "" }

func GamePageURL(gameID int64) string { return "" }

func ConfigPageURL(gameID, configID int64) string { return "" }

func DeploymentPageURL(sgcID int64) string { return "" }

func GameActionsEditorURL(gameID int64) string { return "" }

func ConfigActionsEditorURL(gameID, configID int64) string { return "" }

func ConfigVolumesEditorURL(gameID, configID int64) string { return "" }

func ConfigPatchesEditorURL(gameID, configID, strategyID int64) string { return "" }

func DeploymentPatchesEditorURL(sgcID, strategyID int64) string { return "" }

func ActivityURL() string { return "" }

func SessionURL(sessionID int64) string { return "" }

func ServersURL(hostID int64) string { return "" }

func BackupsURL() string { return "" }

func WorkshopURL(tab string) string { return "" }

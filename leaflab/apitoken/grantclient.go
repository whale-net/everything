package apitoken

// Messages shown when no separate login client is configured for agent and
// export grants.
const (
	AgentAccessUnavailableMsg  = "agent access is unavailable: no separate agent login client is configured"
	ExportAccessUnavailableMsg = "export access is unavailable: no separate export login client is configured"
)

// SeparateGrantClient reports whether grantClientID names a login client of its
// own. An unset ID, or the web UI's client, does not.
func SeparateGrantClient(grantClientID, uiClientID string) bool {
	return grantClientID != "" && grantClientID != uiClientID
}

package main

import "net/http"

// handleAgentCredentials renders the signed-in user's live sign_in agent credentials.
func (app *App) handleAgentCredentials(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleRevokeAgentCredential revokes one of the signed-in user's agent credentials.
func (app *App) handleRevokeAgentCredential(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

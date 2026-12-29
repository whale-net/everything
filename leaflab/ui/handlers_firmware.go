package main

import "net/http"

// handleApproveRelease approves a release for a board and re-renders the
// firmware panel, with any refusal shown in place.
func (app *App) handleApproveRelease(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "release approval is not implemented", http.StatusNotImplemented)
}

package main

import (
	"net/http"
	"strconv"
	"strings"
)

// handleServers serves GET /servers and /servers/{id}: the SPA Servers page
// with the selected host's manage pane open.
func (app *App) handleServers(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "Servers page not implemented", http.StatusNotImplemented)
}

// serversSelectedHostID resolves the selected host from "/servers/{id}" or
// "?sel=<id>"; zero means no selection.
func serversSelectedHostID(r *http.Request) int64 {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "servers" {
		if id, err := strconv.ParseInt(parts[1], 10, 64); err == nil && id > 0 {
			return id
		}
	}
	id, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("sel")), 10, 64)
	return id
}

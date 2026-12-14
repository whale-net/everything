package main

import (
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// handleInfrastructure serves GET /infrastructure: a permanent redirect
// onto the Servers page, keeping "?manage=<id>" as the selected host.
func (app *App) handleInfrastructure(w http.ResponseWriter, r *http.Request) {
	manageServerID, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("manage")), 10, 64)
	if manageServerID < 0 {
		manageServerID = 0
	}
	http.Redirect(w, r, components.ServersURL(manageServerID), http.StatusMovedPermanently)
}

// handleInfrastructureAction serves the "/infrastructure/{id}/..." routes:
// FR3 DrainServer, FR4 UndrainServer (task #2369, one action per host, no
// reason/justification field, no confirmation form beyond the page's
// hx-confirm affordance -- both underlying RPCs are idempotent, #2366, so
// the only error branch is a genuine transport/lookup failure), plus task
// #2372's folded-in host management sub-routes: "update-address" and the
// "ports/{set,remove,edit}" trio (moved here from the retired
// "/servers/{id}/..." equivalents, handlers_server_ports.go, when
// pages/server_detail.templ retired -- see pages.InfrastructureHost's doc
// comment).
func (app *App) handleInfrastructureAction(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 3 || pathParts[0] != "infrastructure" {
		http.NotFound(w, r)
		return
	}

	serverID, err := strconv.ParseInt(pathParts[1], 10, 64)
	if err != nil || serverID <= 0 {
		http.Error(w, "Invalid server ID", http.StatusBadRequest)
		return
	}

	// "/infrastructure/{id}/ports/{set,remove,edit}" (task #2372).
	if pathParts[2] == "ports" {
		if len(pathParts) != 4 {
			http.NotFound(w, r)
			return
		}
		switch pathParts[3] {
		case "set":
			app.handleServerPortRangeSet(w, r, pathParts[1])
		case "remove":
			app.handleServerPortRangeRemove(w, r, pathParts[1])
		case "edit":
			app.handleServerPortRangeEdit(w, r, pathParts[1])
		default:
			http.NotFound(w, r)
		}
		return
	}

	if len(pathParts) != 3 {
		http.NotFound(w, r)
		return
	}

	// "/infrastructure/{id}/update-address" (task #2372).
	if pathParts[2] == "update-address" {
		app.handleInfrastructureUpdateAddress(w, r, pathParts[1])
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()
	switch pathParts[2] {
	case "drain":
		server, err := app.grpc.DrainServer(ctx, serverID)
		if err != nil {
			log.Printf("Error draining server %d: %v", serverID, err)
			http.Error(w, "Failed to drain server", http.StatusInternalServerError)
			return
		}
		slog.Info("host drain requested from infrastructure page", "server_id", serverID, "drain_state", server.GetDrainState())
	case "undrain":
		server, err := app.grpc.UndrainServer(ctx, serverID)
		if err != nil {
			log.Printf("Error undraining server %d: %v", serverID, err)
			http.Error(w, "Failed to undrain server", http.StatusInternalServerError)
			return
		}
		slog.Info("host undrain requested from infrastructure page", "server_id", serverID, "drain_state", server.GetDrainState())
	default:
		http.NotFound(w, r)
		return
	}

	http.Redirect(w, r, infrastructureManageRedirectTarget(serverID), http.StatusSeeOther)
}

// handleInfrastructureUpdateAddress handles POST
// /infrastructure/{id}/update-address, updating (or clearing) a host's
// public connect address (#1528, FR4). Moved here from the retired
// handleServerUpdateAddress (handlers_servers.go, task #2372) when
// pages/server_detail.templ retired -- see pages.InfrastructureHost's doc
// comment. The update_paths field mask is always sent -- including on an
// empty submitted value -- so clearing the address does not fall back to
// update-all semantics (see #1527's clear-via-field-mask contract).
func (app *App) handleInfrastructureUpdateAddress(w http.ResponseWriter, r *http.Request, serverIDStr string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	serverID, err := strconv.ParseInt(serverIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid server ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	hostPublicAddress := r.FormValue("host_public_address")

	ctx := r.Context()
	_, err = app.grpc.GetAPI().UpdateServer(ctx, &manmanpb.UpdateServerRequest{
		ServerId:          serverID,
		HostPublicAddress: hostPublicAddress,
		UpdatePaths:       []string{"host_public_address"},
	})
	if err != nil {
		log.Printf("Error updating public address for server %d: %v", serverID, err)
		http.Error(w, "Failed to update public address", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, infrastructureManageRedirectTarget(serverID), http.StatusSeeOther)
}

// infrastructureManageRedirectTarget is the post-action redirect for every
// host-management route: back to the Servers page with this host selected.
func infrastructureManageRedirectTarget(serverID int64) string {
	return components.ServersURL(serverID)
}

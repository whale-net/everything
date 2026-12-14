package main

import (
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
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

// handleInfrastructureAction serves the Servers page's sub-routes:
// "/infrastructure/hosts" (live host rows), and per host
// "/infrastructure/{id}/drain", "/undrain" and "/network". The retired
// address and port-range routes redirect to the host's manage pane.
func (app *App) handleInfrastructureAction(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) == 2 && pathParts[0] == "infrastructure" && pathParts[1] == "hosts" {
		app.handleServersLive(w, r)
		return
	}
	if len(pathParts) < 3 || pathParts[0] != "infrastructure" {
		http.NotFound(w, r)
		return
	}

	serverID, err := strconv.ParseInt(pathParts[1], 10, 64)
	if err != nil || serverID <= 0 {
		http.Error(w, "Invalid server ID", http.StatusBadRequest)
		return
	}

	// Retired: the network editor replaces the address and range forms.
	if pathParts[2] == "update-address" || pathParts[2] == "ports" {
		http.Redirect(w, r, infrastructureManageRedirectTarget(serverID), http.StatusSeeOther)
		return
	}

	if len(pathParts) != 3 {
		http.NotFound(w, r)
		return
	}

	switch pathParts[2] {
	case "network":
		app.handleServerNetwork(w, r, serverID)
	case "drain":
		app.handleServerDrain(w, r, serverID, true)
	case "undrain":
		app.handleServerDrain(w, r, serverID, false)
	default:
		http.NotFound(w, r)
	}
}

// handleServerDrain posts DrainServer or UndrainServer. htmx gets the drain
// controls back with the row's Scheduling cell out of band and a toast;
// a plain form post returns to the host's pane.
func (app *App) handleServerDrain(w http.ResponseWriter, r *http.Request, serverID int64, drain bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	verb := "undrain"
	call := app.grpc.UndrainServer
	if drain {
		verb, call = "drain", app.grpc.DrainServer
	}
	server, err := call(ctx, serverID)
	if err != nil {
		log.Printf("ERROR: servers: %s server %d: %v", verb, serverID, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, verb+" this host"))
		return
	}
	slog.Info("host drain state changed from servers page", "server_id", serverID, "action", verb, "drain_state", server.GetDrainState())

	if !isHTMXRequest(r) {
		http.Redirect(w, r, infrastructureManageRedirectTarget(serverID), http.StatusSeeOther)
		return
	}
	// The RPC returns the host; fill in what it may leave out for the pane.
	if server.GetServerId() == 0 {
		server.ServerId = serverID
	}
	if server.GetName() == "" {
		if resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: serverID}); err == nil && resp.GetServer() != nil {
			server.Name = resp.GetServer().GetName()
		}
	}
	host := &pages.InfrastructureHost{Server: server}
	setToast(w, toastSuccess, pages.DrainToast(server.GetName(), drain))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ServerDrainControls(host).Render(ctx, w); err != nil {
		log.Printf("ERROR: servers: render drain controls: %v", err)
		return
	}
	if err := pages.ServerSchedulingCell(host, true).Render(ctx, w); err != nil {
		log.Printf("ERROR: servers: render scheduling cell: %v", err)
	}
}

// infrastructureManageRedirectTarget is the post-action redirect for every
// host-management route: back to the Servers page with this host selected.
func infrastructureManageRedirectTarget(serverID int64) string {
	return components.ServersURL(serverID)
}

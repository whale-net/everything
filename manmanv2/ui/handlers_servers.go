package main

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// handleServers serves GET /servers and /servers/{id}: the SPA Servers page
// with the selected host's manage pane open. Deeper legacy paths such as
// /servers/{id}/update-address redirect to that host's page.
func (app *App) handleServers(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) > 2 {
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || id <= 0 {
			id = 0
		}
		http.Redirect(w, r, components.ServersURL(id), http.StatusMovedPermanently)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	app.renderServers(w, r, serversSelectedHostID(r), "", nil)
}

// renderServers renders the Servers page. portsNotice/portsEdit apply only
// to the selected host's allowed-port-ranges card.
func (app *App) renderServers(w http.ResponseWriter, r *http.Request, selectedID int64, portsNotice string, portsEdit *manmanpb.PortRange) {
	ctx := r.Context()
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("Error fetching servers: %v", err)
		http.Error(w, "Failed to fetch servers", http.StatusInternalServerError)
		return
	}

	data := pages.ServersPageData{
		Hosts: make([]*pages.InfrastructureHost, 0, len(servers)),
	}
	for _, server := range servers {
		host := &pages.InfrastructureHost{Server: server}
		portsResp, err := app.grpc.GetAPI().ListAllocatedPorts(ctx, &manmanpb.ListAllocatedPortsRequest{ServerId: server.ServerId})
		if err != nil {
			// Allocated ports are a health indicator; degrade this row only.
			log.Printf("Servers: failed to list allocated ports for server %d: %v", server.ServerId, err)
		} else {
			host.AllocatedPorts = portsResp.GetPorts()
		}
		if selectedID != 0 && server.ServerId == selectedID {
			host.ManageOpen = true
			host.PortsNotice = portsNotice
			host.PortsEdit = portsEdit
			// ListServers may omit port ranges; the manage pane needs them.
			if len(server.AllowedPortRanges) == 0 {
				if getResp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: server.ServerId}); err == nil && getResp.GetServer() != nil {
					server.AllowedPortRanges = getResp.GetServer().AllowedPortRanges
				}
			}
			data.Selected = host
		}
		data.Hosts = append(data.Hosts, host)
	}

	layout, err := app.buildTemplLayoutData(r, "Servers", "Servers", htmxauth.GetUser(ctx), nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{Layout: layout, Active: components.SectionServers}

	if err := RenderTempl(w, r, "Servers", pages.Servers(data)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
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

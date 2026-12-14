package main

import (
	"context"
	"fmt"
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
	app.renderServers(w, r, serversSelectedHostID(r))
}

// renderServers renders the Servers page with selectedID's pane open.
func (app *App) renderServers(w http.ResponseWriter, r *http.Request, selectedID int64) {
	ctx := r.Context()
	data, err := app.loadServersPageData(ctx, selectedID)
	if err != nil {
		log.Printf("ERROR: servers: list hosts: %v", err)
		http.Error(w, "Failed to fetch servers", http.StatusInternalServerError)
		return
	}
	if data.Selected != nil {
		form := app.serverNetworkState(ctx, data.Selected).form()
		data.Network = &form
	}

	layout, err := app.buildTemplLayoutData(r, "Servers", "Servers", htmxauth.GetUser(ctx), nil)
	if err != nil {
		log.Printf("ERROR: servers: build layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{Layout: layout, Active: components.SectionServers}

	if err := RenderTempl(w, r, "Servers", pages.Servers(data)); err != nil {
		log.Printf("ERROR: servers: render: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleServersLive serves GET /infrastructure/hosts: the host rows and
// header counts the page polls, keeping "?sel=<id>" highlighted.
func (app *App) handleServersLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := app.loadServersPageData(r.Context(), serversSelectedHostID(r))
	if err != nil {
		log.Printf("WARNING: servers: live refresh: %v", err)
		writeHTMXError(w, r, http.StatusBadGateway, "Couldn't refresh the host list. Showing the last known state.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ServersLive(data).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: servers: render live rows: %v", err)
	}
}

// loadServersPageData lists every host with its deployments and port
// allocations. Per-host lookups degrade that host only; the selected host's
// deployments also get their display names.
func (app *App) loadServersPageData(ctx context.Context, selectedID int64) (pages.ServersPageData, error) {
	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		return pages.ServersPageData{}, err
	}
	data := pages.ServersPageData{Hosts: make([]*pages.InfrastructureHost, 0, len(servers))}
	sgcsByServer := make(map[int64][]*manmanpb.ServerGameConfig, len(servers))
	anyDeployments := false
	for _, server := range servers {
		sgcs, err := app.grpc.ListServerGameConfigs(ctx, server.GetServerId())
		if err != nil {
			log.Printf("WARNING: servers: list deployments for server %d: %v", server.GetServerId(), err)
			continue
		}
		sgcsByServer[server.GetServerId()] = sgcs
		anyDeployments = anyDeployments || len(sgcs) > 0
	}
	var latest map[int64]*manmanpb.Session
	if anyDeployments {
		latest = app.latestSessionsByDeployment(ctx)
	}

	for _, server := range servers {
		host := &pages.InfrastructureHost{Server: server}
		if portsResp, err := app.grpc.GetAPI().ListAllocatedPorts(ctx, &manmanpb.ListAllocatedPortsRequest{ServerId: server.GetServerId()}); err != nil {
			log.Printf("WARNING: servers: list allocated ports for server %d: %v", server.GetServerId(), err)
		} else {
			host.AllocatedPorts = portsResp.GetPorts()
		}
		for _, sgc := range sgcsByServer[server.GetServerId()] {
			host.Deployments = append(host.Deployments, hostDeployment(sgc, latest[sgc.GetServerGameConfigId()]))
		}
		if selectedID != 0 && server.GetServerId() == selectedID {
			// ListServers may omit port ranges; the manage pane needs them.
			if len(server.GetAllowedPortRanges()) == 0 {
				if getResp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: server.GetServerId()}); err == nil && getResp.GetServer() != nil {
					server.AllowedPortRanges = getResp.GetServer().GetAllowedPortRanges()
				}
			}
			app.labelHostDeployments(ctx, host)
			data.Selected = host
		}
		data.Hosts = append(data.Hosts, host)
	}
	return data, nil
}

// latestSessionsByDeployment maps each deployment to its newest session; a
// failed lookup leaves every deployment without one.
func (app *App) latestSessionsByDeployment(ctx context.Context) map[int64]*manmanpb.Session {
	sessions, err := app.grpc.ListSessions(ctx, false)
	if err != nil {
		log.Printf("WARNING: servers: list sessions: %v", err)
		return nil
	}
	bySGC := map[int64][]*manmanpb.Session{}
	for _, s := range sessions {
		bySGC[s.GetServerGameConfigId()] = append(bySGC[s.GetServerGameConfigId()], s)
	}
	out := make(map[int64]*manmanpb.Session, len(bySGC))
	for id, list := range bySGC {
		out[id] = components.LatestSession(list)
	}
	return out
}

func hostDeployment(sgc *manmanpb.ServerGameConfig, latest *manmanpb.Session) pages.HostDeployment {
	status := string(components.DeploymentNeverDeployed)
	if latest != nil {
		status = latest.GetStatus()
	}
	return pages.HostDeployment{ID: sgc.GetServerGameConfigId(), ConfigID: sgc.GetGameConfigId(), Status: status, Ports: sgc.GetPortBindings()}
}

// labelHostDeployments names a host's deployments "Game / config", one
// lookup per distinct config and game.
func (app *App) labelHostDeployments(ctx context.Context, host *pages.InfrastructureHost) {
	configs := map[int64]*manmanpb.GameConfig{}
	games := map[int64]*manmanpb.Game{}
	for i := range host.Deployments {
		d := &host.Deployments[i]
		d.Label = fmt.Sprintf("Deployment %d", d.ID)
		configID := d.ConfigID
		cfg, ok := configs[configID]
		if !ok {
			c, err := app.grpc.GetGameConfig(ctx, configID)
			if err != nil {
				log.Printf("WARNING: servers: get game config %d: %v", configID, err)
			}
			configs[configID], cfg = c, c
		}
		if cfg == nil {
			continue
		}
		game, ok := games[cfg.GetGameId()]
		if !ok {
			g, err := app.grpc.GetGame(ctx, cfg.GetGameId())
			if err != nil {
				log.Printf("WARNING: servers: get game %d: %v", cfg.GetGameId(), err)
			}
			games[cfg.GetGameId()], game = g, g
		}
		if game == nil {
			d.Label = cfg.GetName()
			continue
		}
		d.Label = game.GetName() + " / " + cfg.GetName()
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
	if id < 0 {
		return 0
	}
	return id
}

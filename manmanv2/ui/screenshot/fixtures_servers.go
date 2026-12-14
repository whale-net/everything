package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Servers page with host-01's manage pane open, mirroring 50-servers.html.
func init() {
	Register(Fixture{
		Key:       "servers",
		Wireframe: "50-servers.html",
		Title:     "Servers",
		Page:      func() templ.Component { return pages.Servers(serversFixtureData()) },
	})
}

func serversFixtureHosts() []*manmanpb.Server {
	ago := func(sec int64) int64 { return fixtureNow.Unix() - sec }
	return []*manmanpb.Server{
		{ServerId: 1, Name: "host-01", Status: "online", IsDefault: true, DrainState: "schedulable", HostPublicAddress: "203.0.113.7", LastSeen: ago(8),
			AllowedPortRanges: []*manmanpb.PortRange{{Start: 2456, End: 2470, Protocol: "UDP"}, {Start: 8200, End: 8300, Protocol: "UDP"}}},
		{ServerId: 2, Name: "host-02", Status: "online", DrainState: "schedulable", HostPublicAddress: "203.0.113.8", LastSeen: ago(5)},
		{ServerId: 3, Name: "host-03", Status: "online", DrainState: "draining", HostPublicAddress: "203.0.113.9", LastSeen: ago(3)},
		{ServerId: 4, Name: "host-04", Status: "online", DrainState: "schedulable", HostPublicAddress: "203.0.113.10", LastSeen: ago(6)},
		{ServerId: 5, Name: "host-05", Status: "offline", DrainState: "drained", HostPublicAddress: "203.0.113.11", LastSeen: ago(9 * 24 * 3600)},
	}
}

func serversFixtureData() pages.ServersPageData {
	servers := serversFixtureHosts()
	data := pages.ServersPageData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Servers", Active: "Servers", User: fixtureUser, Servers: servers},
			Active: components.SectionServers,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1, OfflineHosts: 1, ShowServers: true},
		},
	}
	for _, s := range servers {
		h := &pages.InfrastructureHost{Server: s}
		if s.ServerId == 1 {
			h.ManageOpen = true
			data.Selected = h
		}
		data.Hosts = append(data.Hosts, h)
	}
	return data
}

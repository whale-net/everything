package pages

import "github.com/whale-net/everything/manmanv2/ui/components"

// ServersPageData drives the SPA Servers page: the host list plus the one
// host whose manage pane is open (nil when no host is selected).
type ServersPageData struct {
	Workspace components.WorkspaceData
	Hosts     []*InfrastructureHost
	Selected  *InfrastructureHost
}

// ServersSummary counts hosts per header badge: online, draining, offline.
type ServersSummary struct {
	Online, Draining, Offline int
}

// serversSummary tallies the header badges; draining is counted
// independently of online/offline since a draining host is still online.
func serversSummary(hosts []*InfrastructureHost) ServersSummary {
	var s ServersSummary
	for _, h := range hosts {
		if h.Server.GetStatus() == "online" {
			s.Online++
		} else {
			s.Offline++
		}
		if h.Server.GetDrainState() == "draining" {
			s.Draining++
		}
	}
	return s
}

// serverStatusLabel renders an empty status as "unknown" rather than blank.
func serverStatusLabel(status string) string {
	if status == "" {
		return "unknown"
	}
	return status
}

func isSelectedHost(data ServersPageData, host *InfrastructureHost) bool {
	return data.Selected != nil && data.Selected.Server.GetServerId() == host.Server.GetServerId()
}

func selectedHostID(data ServersPageData) int64 {
	if data.Selected == nil {
		return 0
	}
	return data.Selected.Server.GetServerId()
}

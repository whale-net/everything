package pages

import (
	"fmt"
	"time"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

// ServersPageData drives the SPA Servers page: the host list plus the one
// host whose manage pane is open (nil when no host is selected).
type ServersPageData struct {
	Workspace components.WorkspaceData
	Hosts     []*InfrastructureHost
	Selected  *InfrastructureHost
	// Network is the selected host's network editor; nil without a selection.
	Network *ServerNetworkForm
	// Now anchors relative times; zero means time.Now().
	Now time.Time
}

func (d ServersPageData) now() time.Time {
	if d.Now.IsZero() {
		return time.Now()
	}
	return d.Now
}

// ServersSummary counts hosts per header badge: online (and accepting),
// draining, and offline.
type ServersSummary struct {
	Online, Draining, Offline int
}

// serversSummary tallies the header badges. Each host lands in exactly one
// bucket: offline wins, then draining, else online.
func serversSummary(hosts []*InfrastructureHost) ServersSummary {
	var s ServersSummary
	for _, h := range hosts {
		switch {
		case h.Server.GetStatus() != "online":
			s.Offline++
		case h.Server.GetDrainState() == drainDraining:
			s.Draining++
		default:
			s.Online++
		}
	}
	return s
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

// Element ids the live refresh and drain responses swap.
const (
	ServersRowsID      = "servers-rows"
	ServersSummaryID   = "servers-summary"
	ServerDrainID      = "server-drain-controls"
	serverDrainPending = "server-drain-pending"
	// ServersLiveTrigger is how often the host rows refresh.
	ServersLiveTrigger = "every 10s"
)

// ServersHostsURL is the live host-rows fragment, keeping the selection.
func ServersHostsURL(selected int64) string {
	if selected > 0 {
		return fmt.Sprintf("/infrastructure/hosts?sel=%d", selected)
	}
	return "/infrastructure/hosts"
}

// ServerDrainURL posts Drain or Undrain for a host.
func ServerDrainURL(serverID int64, drain bool) string {
	if drain {
		return fmt.Sprintf("/infrastructure/%d/drain", serverID)
	}
	return fmt.Sprintf("/infrastructure/%d/undrain", serverID)
}

// ServerNetworkURL loads (GET, Discard) and saves (POST) a host's network.
func ServerNetworkURL(serverID int64) string {
	return fmt.Sprintf("/infrastructure/%d/network", serverID)
}

// ServerSchedulingCellID is a host row's Scheduling cell, swapped after a drain.
func ServerSchedulingCellID(serverID int64) string {
	return fmt.Sprintf("host-scheduling-%d", serverID)
}

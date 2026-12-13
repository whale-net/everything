package pages

import "github.com/whale-net/everything/manmanv2/ui/components"

// ServersPageData drives the SPA Servers page: the host list plus the one
// host whose manage pane is open (nil when no host is selected).
type ServersPageData struct {
	Workspace components.WorkspaceData
	Hosts     []*InfrastructureHost
	Selected  *InfrastructureHost
}

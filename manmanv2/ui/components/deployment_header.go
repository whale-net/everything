package components

import (
	"fmt"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// DeploymentHeaderFrom is the "from" form value header actions post, so an
// action handler can answer with a re-rendered header plus a toast.
const DeploymentHeaderFrom = "deployment-header"

// DeploymentHeaderData drives DeploymentHeader: the level path, name, live
// status, connect address, optional password and the primary actions.
type DeploymentHeaderData struct {
	SGCID int64
	Path  []LevelPathItem
	// Name is the deployment's display name, e.g. "vanilla on host-01".
	Name string
	// Latest is the deployment's newest session; nil when never deployed.
	Latest  *manmanpb.Session
	Connect ConnectAddressView
	// Password is the join password; "" hides the password control.
	Password string
}

// Status is the live status the header badge shows: the latest session's
// status, or never_deployed when there is none.
func (d DeploymentHeaderData) Status() string {
	if d.Latest == nil {
		return string(DeploymentNeverDeployed)
	}
	return d.Latest.GetStatus()
}

// Actions are the header's primary actions for the current status.
func (d DeploymentHeaderData) Actions() []DeploymentHeaderAction {
	return DeploymentHeaderActions(d.Latest)
}

// DeploymentHeaderAction is one header button: the verb it posts, its label,
// button classes and confirmation prompt.
type DeploymentHeaderAction struct {
	Verb    string // start | stop | restart
	Label   string
	Class   string
	Confirm string
}

// DeploymentHeaderActions maps the latest session to the header's actions:
// running offers Restart (ghost) and Stop (red), stopped/crashed/lost offer
// Start, never deployed offers Deploy; transitional or unknown states offer
// nothing until they settle.
func DeploymentHeaderActions(latest *manmanpb.Session) []DeploymentHeaderAction {
	if latest == nil {
		return []DeploymentHeaderAction{{Verb: "start", Label: "Deploy", Class: "btn btn-primary", Confirm: "Deploy this server now?"}}
	}
	switch latest.GetStatus() {
	case "running":
		return []DeploymentHeaderAction{
			{Verb: "restart", Label: "Restart", Class: "btn btn-ghost", Confirm: "Restart the server? Players will be disconnected."},
			{Verb: "stop", Label: "Stop", Class: "btn btn-error", Confirm: "Stop the server? Players will be disconnected."},
		}
	case "stopped", "crashed", "lost":
		return []DeploymentHeaderAction{{Verb: "start", Label: "Start", Class: "btn btn-primary", Confirm: "Start the server now?"}}
	default:
		return nil
	}
}

// DeploymentActionURL is the POST endpoint for a deployment start/stop/restart.
func DeploymentActionURL(sgcID int64, verb string) string {
	return fmt.Sprintf("/sessions/deployments/%d/%s", sgcID, verb)
}

// DeploymentHeaderID is the header's element id; header actions swap it.
func DeploymentHeaderID(sgcID int64) string {
	return fmt.Sprintf("deployment-header-%d", sgcID)
}

// DeploymentRailData drives DeploymentRail: live status, where it runs, the
// live session, last backup and role-filtered quick links.
type DeploymentRailData struct {
	Status       string
	ServerName   string
	ServerURL    string
	ServerStatus string
	ConfigName   string
	ConfigURL    string
	// LiveSession is the running session; nil when none is live.
	LiveSession *manmanpb.Session
	// LastBackup is nil when the deployment has never been backed up.
	LastBackup *RailBackup
	// Mods summarises the deployment's Workshop addon installs; nil hides
	// the row.
	Mods  *RailMods
	Links []QuickLink
	User  *htmxauth.UserInfo
	// Now anchors "Up for"; zero means time.Now().
	Now time.Time
}

// RailBackup is the deployment's most recent backup run.
type RailBackup struct {
	Status string
	At     time.Time
	URL    string
}

// RailMods counts a deployment's addon installs by state; URL opens them on
// the Workshop Installs tab.
type RailMods struct {
	Installed  int
	Installing int
	Failed     int
	URL        string
}

// Label is the Mods row's link text.
func (m RailMods) Label() string {
	if m.Installed == 0 && m.Installing == 0 && m.Failed == 0 {
		return "None installed"
	}
	return fmt.Sprintf("%d installed", m.Installed)
}

// QuickLink is one rail link; AdminOnly links show only to admin roles.
type QuickLink struct {
	Label     string
	URL       string
	AdminOnly bool
}

// DeploymentQuickLinks is the standard rail link set for a deployment.
func DeploymentQuickLinks(sgcID, hostID, gameID, configID int64) []QuickLink {
	return []QuickLink{
		{Label: "Sessions", URL: DeploymentPageURL(sgcID) + "?tab=sessions"},
		{Label: "Backups", URL: BackupsURL()},
		{Label: "Activity", URL: ActivityURL()},
		{Label: "File patches", URL: DeploymentPatchesEditorURL(sgcID, 0), AdminOnly: true},
		{Label: "Game commands", URL: ConfigActionsEditorURL(gameID, configID), AdminOnly: true},
		{Label: "Manage server", URL: ServersURL(hostID), AdminOnly: true},
	}
}

// VisibleQuickLinks keeps only the links user's role can open.
func VisibleQuickLinks(links []QuickLink, user *htmxauth.UserInfo) []QuickLink {
	admin := HasAdminRole(user)
	var out []QuickLink
	for _, l := range links {
		if l.AdminOnly && !admin {
			continue
		}
		out = append(out, l)
	}
	return out
}

// UpFor is how long the live session has been running; "" when none is live.
func (d DeploymentRailData) UpFor() string {
	if d.LiveSession == nil || d.LiveSession.GetStartedAt() == 0 {
		return ""
	}
	now := d.Now
	if now.IsZero() {
		now = time.Now()
	}
	return HumanDuration(now.Sub(UnixTime(d.LiveSession.GetStartedAt())))
}

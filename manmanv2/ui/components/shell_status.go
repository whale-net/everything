package components

import (
	"net/url"
	"strconv"
	"strings"
)

// Shell fragment routes the workspace top bar loads lazily.
const (
	ShellSearchPath = "/shell/search"
	ShellStatusPath = "/shell/status"
)

// Games tree filter values the top-bar counts link to; the Games tree honours
// the same ?filter= values.
const (
	GamesFilterRunning   = "running"
	GamesFilterAttention = "attention"
)

// GamesTreeFilterURL returns the Games tree filtered to one status group.
func GamesTreeFilterURL(filter string) string {
	if filter == "" {
		return GamesTreeURL("")
	}
	return "/games?filter=" + url.QueryEscape(filter)
}

// ShellStatus is the fleet summary behind the top-bar counts and sidebar
// badges. ShowServers is false for non-Admins, who get no Servers badge.
type ShellStatus struct {
	RunningDeployments int
	CrashedDeployments int
	CrashedSessions    int // sessions that crashed today (Activity)
	FailedBackupRuns   int // backup runs that failed today (Backups)
	OfflineHosts       int // Servers, Admins only
	ShowServers        bool
}

// sectionBadge returns the sidebar badge count for a section; zero means none.
func (s *ShellStatus) sectionBadge(section WorkspaceSection) int {
	if s == nil {
		return 0
	}
	switch section {
	case SectionGames:
		return s.CrashedDeployments
	case SectionActivity:
		return s.CrashedSessions
	case SectionBackups:
		return s.FailedBackupRuns
	case SectionServers:
		if s.ShowServers {
			return s.OfflineHosts
		}
	}
	return 0
}

// JumpKind is the level a jump-search result opens.
type JumpKind string

const (
	JumpGame       JumpKind = "Game"
	JumpConfig     JumpKind = "Config"
	JumpDeployment JumpKind = "Deployment"
	JumpServer     JumpKind = "Server"
)

// JumpResult is one jump-search hit: what it is, where it lives, and the page
// it opens.
type JumpResult struct {
	Kind    JumpKind
	Name    string
	Context string // e.g. the parent game, or a server's address
	URL     string
}

// sectionBadgeID is the DOM id of a sidebar badge slot.
func sectionBadgeID(section WorkspaceSection) string {
	return "nav-badge-" + strings.ToLower(string(section))
}

// sectionBadgeLabel is the badge's accessible name, e.g. "2 need attention in Games".
func sectionBadgeLabel(section WorkspaceSection, n int) string {
	return strconv.Itoa(n) + " need attention in " + string(section)
}

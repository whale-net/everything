package pages

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// TreeSelection is the Games tree's selected row, parsed from ?sel=kind:id.
type TreeSelection struct {
	Kind components.Level
	ID   int64
}

// Empty reports whether nothing is selected.
func (s TreeSelection) Empty() bool { return s.Kind == "" || s.ID == 0 }

// Key renders the selection back into its ?sel= form.
func (s TreeSelection) Key() string {
	if s.Empty() {
		return ""
	}
	return string(s.Kind) + ":" + strconv.FormatInt(s.ID, 10)
}

// ParseTreeSelection parses "game:1", "config:2" or "deployment:3"; anything
// else is an empty selection.
func ParseTreeSelection(sel string) TreeSelection {
	kind, idStr, ok := strings.Cut(sel, ":")
	if !ok {
		return TreeSelection{}
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		return TreeSelection{}
	}
	switch components.Level(kind) {
	case components.LevelGame, components.LevelConfig, components.LevelDeployment:
		return TreeSelection{Kind: components.Level(kind), ID: id}
	}
	return TreeSelection{}
}

// TreeDeploymentRow is one deployment under a config.
type TreeDeploymentRow struct {
	Deployment *manmanpb.ServerGameConfig
	Server     *manmanpb.Server
	Latest     *manmanpb.Session
	Status     string
	Actions    components.DeploymentActions
	Connect    components.ConnectAddressView
	// OverrideCount is how many settings this deployment overrides from its config.
	OverrideCount int
}

// ID returns the deployment's id.
func (d TreeDeploymentRow) ID() int64 { return d.Deployment.GetServerGameConfigId() }

// HostName is the server the deployment runs on.
func (d TreeDeploymentRow) HostName() string {
	if name := d.Server.GetName(); name != "" {
		return name
	}
	return "server " + strconv.FormatInt(d.Deployment.GetServerId(), 10)
}

// TreeBackupOption is one backup schedule a deployment can be backed up with now.
type TreeBackupOption struct {
	BackupConfigID int64
	Label          string
}

// TreeConfigRow is one config under a game. Paired is set when the config
// has exactly one deployment, which then renders on the config's own row.
type TreeConfigRow struct {
	Config      *manmanpb.GameConfig
	Paired      bool
	Deployments []TreeDeploymentRow
	Backups     []TreeBackupOption
}

// ID returns the config's id.
func (c TreeConfigRow) ID() int64 { return c.Config.GetConfigId() }

// TreeGameRow is one game at the top of the tree.
type TreeGameRow struct {
	Game    *manmanpb.Game
	Configs []TreeConfigRow
}

// ID returns the game's id.
func (g TreeGameRow) ID() int64 { return g.Game.GetGameId() }

// Deployments flattens every deployment under the game.
func (g TreeGameRow) Deployments() []TreeDeploymentRow {
	var out []TreeDeploymentRow
	for _, c := range g.Configs {
		out = append(out, c.Deployments...)
	}
	return out
}

// Status values for deployments that have never had a session and configs
// or games with no deployment.
const (
	TreeStatusNeverStarted = "never started"
	TreeStatusNotDeployed  = "not deployed"
)

// TreeDeploymentStatus is a deployment's status: its latest session's status,
// or "never started".
func TreeDeploymentStatus(latest *manmanpb.Session) string {
	if s := latest.GetStatus(); s != "" {
		return s
	}
	return TreeStatusNeverStarted
}

func needsAttention(status string) bool {
	switch status {
	case "crashed", "lost", "failed", "error":
		return true
	}
	return false
}

// NeedsAttention reports whether a deployment has crashed or failed.
func (d TreeDeploymentRow) NeedsAttention() bool { return needsAttention(d.Status) }

// NeedsAttention reports whether any deployment under the config needs attention.
func (c TreeConfigRow) NeedsAttention() bool {
	for _, d := range c.Deployments {
		if d.NeedsAttention() {
			return true
		}
	}
	return false
}

// NeedsAttention reports whether any deployment under the game needs attention.
func (g TreeGameRow) NeedsAttention() bool {
	for _, c := range g.Configs {
		if c.NeedsAttention() {
			return true
		}
	}
	return false
}

// statusSeverity orders statuses for a rollup: lower is shown first.
func statusSeverity(status string) int {
	switch status {
	case "crashed", "lost", "failed", "error":
		return 0
	case "pending", "starting", "stopping":
		return 1
	case "running":
		return 2
	case "stopped", "completed":
		return 3
	default:
		return 4
	}
}

// TreeRollup is a status badge summarizing several deployments, e.g. "1 crashed".
type TreeRollup struct {
	Status string
	Label  string
}

// RollupStatus summarizes deployments by their most severe status.
func RollupStatus(deps []TreeDeploymentRow) TreeRollup {
	if len(deps) == 0 {
		return TreeRollup{Status: TreeStatusNotDeployed, Label: components.StatusLabel(TreeStatusNotDeployed)}
	}
	worst := deps[0].Status
	for _, d := range deps[1:] {
		if statusSeverity(d.Status) < statusSeverity(worst) {
			worst = d.Status
		}
	}
	n := 0
	for _, d := range deps {
		if statusSeverity(d.Status) == statusSeverity(worst) {
			n++
		}
	}
	if statusSeverity(worst) == 4 {
		return TreeRollup{Status: worst, Label: components.StatusLabel(worst)}
	}
	return TreeRollup{Status: worst, Label: strconv.Itoa(n) + " " + worst}
}

// Rollup is the config row's status badge.
func (c TreeConfigRow) Rollup() TreeRollup { return RollupStatus(c.Deployments) }

// Rollup is the game row's status badge.
func (g TreeGameRow) Rollup() TreeRollup { return RollupStatus(g.Deployments()) }

func lessByAttentionThenName(ai, aj bool, ni, nj string, idi, idj int64) bool {
	if ai != aj {
		return ai
	}
	li, lj := strings.ToLower(ni), strings.ToLower(nj)
	if li != lj {
		return li < lj
	}
	return idi < idj
}

// activityRank orders games after attention: running, then mid-transition,
// then not deployed, then stopped.
func activityRank(status string) int {
	switch {
	case status == "running":
		return 0
	case components.IsTransientStatus(status):
		return 1
	case status == TreeStatusNotDeployed || status == TreeStatusNeverStarted:
		return 2
	}
	return 3
}

// SortGamesTree orders siblings so a subtree needing attention sorts first.
// Games then go by activity (running first), configs by creation (id) and
// deployments by name. It also sets each config's Paired flag.
func SortGamesTree(games []TreeGameRow) {
	for gi := range games {
		configs := games[gi].Configs
		for ci := range configs {
			deps := configs[ci].Deployments
			sort.SliceStable(deps, func(i, j int) bool {
				return lessByAttentionThenName(deps[i].NeedsAttention(), deps[j].NeedsAttention(),
					deps[i].HostName(), deps[j].HostName(), deps[i].ID(), deps[j].ID())
			})
			configs[ci].Paired = len(deps) == 1
		}
		sort.SliceStable(configs, func(i, j int) bool {
			if ai, aj := configs[i].NeedsAttention(), configs[j].NeedsAttention(); ai != aj {
				return ai
			}
			return configs[i].ID() < configs[j].ID()
		})
	}
	sort.SliceStable(games, func(i, j int) bool {
		ai, aj := games[i].NeedsAttention(), games[j].NeedsAttention()
		if ai == aj {
			if ri, rj := activityRank(games[i].Rollup().Status), activityRank(games[j].Rollup().Status); ri != rj {
				return ri < rj
			}
		}
		return lessByAttentionThenName(ai, aj,
			games[i].Game.GetName(), games[j].Game.GetName(), games[i].ID(), games[j].ID())
	})
}

// GamesTreeData drives the Games tree page.
type GamesTreeData struct {
	Workspace components.WorkspaceData
	// Games is the tree after Filter; Counts and TotalGames are from the
	// whole fleet.
	Games      []TreeGameRow
	Filter     GamesFilter
	Counts     TreeCounts
	TotalGames int
	Selection  TreeSelection
	QuickLook  QuickLookData
}

// QuickLookData is the resolved selection: the selected game, plus config and
// deployment when the selection is at those levels.
type QuickLookData struct {
	Selection  TreeSelection
	Game       *TreeGameRow
	Config     *TreeConfigRow
	Deployment *TreeDeploymentRow
	// Servers are the hosts a config can be deployed to.
	Servers []*manmanpb.Server
	// Filter is the tree's filter, kept in the pane's selection links.
	Filter GamesFilter
	// Fleet is shown when nothing is selected.
	Fleet  QuickLookFleet
	Detail QuickLookDetail
	// Now anchors relative times; zero means time.Now().
	Now time.Time
}

// Found reports whether the selection resolved to a row in the tree.
func (q QuickLookData) Found() bool { return q.Game != nil }

// ResolveQuickLook finds the selected row and its ancestors in the tree.
func ResolveQuickLook(games []TreeGameRow, sel TreeSelection) QuickLookData {
	q := QuickLookData{Selection: sel}
	if sel.Empty() {
		return q
	}
	for gi := range games {
		g := &games[gi]
		if sel.Kind == components.LevelGame && g.ID() == sel.ID {
			q.Game = g
			return q
		}
		for ci := range g.Configs {
			c := &g.Configs[ci]
			if sel.Kind == components.LevelConfig && c.ID() == sel.ID {
				q.Game, q.Config = g, c
				return q
			}
			for di := range c.Deployments {
				d := &c.Deployments[di]
				if sel.Kind == components.LevelDeployment && d.ID() == sel.ID {
					q.Game, q.Config, q.Deployment = g, c, d
					return q
				}
			}
		}
	}
	return q
}

// SelectionKey builds a ?sel= value for a level and id.
func SelectionKey(kind components.Level, id int64) string {
	return TreeSelection{Kind: kind, ID: id}.Key()
}

// GamesFilter narrows the tree to one status group (?filter=), matching the
// values the top-bar counts link to.
type GamesFilter string

const (
	GamesFilterAll       GamesFilter = ""
	GamesFilterRunning   GamesFilter = components.GamesFilterRunning
	GamesFilterAttention GamesFilter = components.GamesFilterAttention
)

// ParseGamesFilter reads ?filter=; unknown values show everything.
func ParseGamesFilter(s string) GamesFilter {
	switch f := GamesFilter(strings.TrimSpace(s)); f {
	case GamesFilterRunning, GamesFilterAttention:
		return f
	}
	return GamesFilterAll
}

// URL is the Games tree with this filter applied.
func (f GamesFilter) URL() string { return components.GamesTreeFilterURL(string(f)) }

// keeps reports whether a deployment belongs in the filtered tree.
func (f GamesFilter) keeps(d TreeDeploymentRow) bool {
	switch f {
	case GamesFilterRunning:
		return d.Status == "running"
	case GamesFilterAttention:
		return d.NeedsAttention()
	}
	return true
}

// FilterGamesTree keeps the deployments matching f, dropping configs and
// games left with none. Paired flags are kept from the unfiltered tree.
func FilterGamesTree(games []TreeGameRow, f GamesFilter) []TreeGameRow {
	if f == GamesFilterAll {
		return games
	}
	var out []TreeGameRow
	for _, g := range games {
		var configs []TreeConfigRow
		for _, c := range g.Configs {
			var deps []TreeDeploymentRow
			for _, d := range c.Deployments {
				if f.keeps(d) {
					deps = append(deps, d)
				}
			}
			if len(deps) > 0 {
				c.Deployments = deps
				configs = append(configs, c)
			}
		}
		if len(configs) > 0 {
			g.Configs = configs
			out = append(out, g)
		}
	}
	return out
}

// TreeCounts are the fleet-wide numbers behind the filter bar.
type TreeCounts struct {
	Running   int
	Attention int
}

// CountGamesTree counts running and attention-needing deployments.
func CountGamesTree(games []TreeGameRow) TreeCounts {
	var c TreeCounts
	for _, g := range games {
		for _, d := range g.Deployments() {
			switch {
			case d.Status == "running":
				c.Running++
			case d.NeedsAttention():
				c.Attention++
			}
		}
	}
	return c
}

// HasTransient reports whether any deployment is mid-transition, so the
// tree refreshes faster until it settles.
func HasTransient(games []TreeGameRow) bool {
	for _, g := range games {
		for _, d := range g.Deployments() {
			if components.IsTransientStatus(d.Status) {
				return true
			}
		}
	}
	return false
}

// Row actions a deployment can take from the tree.
const (
	TreeActionStart   = "start"
	TreeActionStop    = "stop"
	TreeActionRestart = "restart"
)

// RowAction is the deployment row's one contextual action: Stop while
// running, Restart after a crash, Start when stopped; "" while in transition.
func (d TreeDeploymentRow) RowAction() string {
	switch {
	case d.Actions.CanStop:
		return TreeActionStop
	case d.NeedsAttention() && d.Actions.CanRestart:
		return TreeActionRestart
	case d.Actions.CanStart:
		return TreeActionStart
	}
	return ""
}

// NeverStarted reports a deployment that has never had a session.
func (d TreeDeploymentRow) NeverStarted() bool { return d.Latest == nil }

// DetailText is the row's one-line summary for its status: the crash exit
// and time, when it last ran, or how long it has been starting. Running rows
// show their connect address instead, so they return "".
func (d TreeDeploymentRow) DetailText(now time.Time) string {
	s := d.Latest
	if s == nil {
		return "Not started yet."
	}
	started := components.UnixTime(s.GetStartedAt())
	ended := components.UnixTime(s.GetEndedAt())
	if ended.IsZero() {
		ended = started
	}
	switch {
	case d.NeedsAttention():
		var parts []string
		if s.GetExitCode() != 0 {
			parts = append(parts, fmt.Sprintf("exit %d", s.GetExitCode()))
		}
		if !ended.IsZero() {
			parts = append(parts, components.RelativeTimeShort(ended, now))
		}
		return strings.Join(parts, ", ")
	case components.IsTransientStatus(d.Status):
		if started.IsZero() {
			return ""
		}
		return "started " + components.RelativeTimeShort(started, now)
	case d.Status == "running" || ended.IsZero():
		return ""
	}
	return "last ran " + components.RelativeTimeShort(ended, now)
}

// OverridingDeployments counts the config's deployments that override it.
func (c TreeConfigRow) OverridingDeployments() int {
	n := 0
	for _, d := range c.Deployments {
		if d.OverrideCount > 0 {
			n++
		}
	}
	return n
}

// InGame reports whether the selection is this game or anything under it.
func (s TreeSelection) InGame(g TreeGameRow) bool {
	if s.Kind == components.LevelGame {
		return s.ID == g.ID()
	}
	for _, c := range g.Configs {
		if s.InConfig(c) {
			return true
		}
	}
	return false
}

// InConfig reports whether the selection is this config or one of its deployments.
func (s TreeSelection) InConfig(c TreeConfigRow) bool {
	switch s.Kind {
	case components.LevelConfig:
		return s.ID == c.ID()
	case components.LevelDeployment:
		for _, d := range c.Deployments {
			if d.ID() == s.ID {
				return true
			}
		}
	}
	return false
}

// GameCollapsed reports whether a game starts collapsed: everything under it
// is deployed and stopped, and the selection is elsewhere.
func GameCollapsed(g TreeGameRow, sel TreeSelection) bool {
	if len(g.Configs) == 0 || sel.InGame(g) {
		return false
	}
	for _, c := range g.Configs {
		if len(c.Deployments) == 0 {
			return false
		}
		for _, d := range c.Deployments {
			if d.Status != "stopped" && d.Status != "completed" {
				return false
			}
		}
	}
	return true
}

// GameInitials is the game's two-letter avatar text.
func GameInitials(name string) string {
	r := []rune(strings.TrimSpace(name))
	if len(r) > 2 {
		r = r[:2]
	}
	return string(r)
}

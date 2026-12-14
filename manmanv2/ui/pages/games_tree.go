package pages

import (
	"sort"
	"strconv"
	"strings"

	"github.com/whale-net/everything/manmanv2/ui/components"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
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
		return TreeRollup{Status: TreeStatusNotDeployed, Label: TreeStatusNotDeployed}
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
		return TreeRollup{Status: worst, Label: worst}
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

// SortGamesTree orders siblings so a subtree needing attention sorts first,
// otherwise by name. It also sets each config's Paired flag.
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
			return lessByAttentionThenName(configs[i].NeedsAttention(), configs[j].NeedsAttention(),
				configs[i].Config.GetName(), configs[j].Config.GetName(), configs[i].ID(), configs[j].ID())
		})
	}
	sort.SliceStable(games, func(i, j int) bool {
		return lessByAttentionThenName(games[i].NeedsAttention(), games[j].NeedsAttention(),
			games[i].Game.GetName(), games[j].Game.GetName(), games[i].ID(), games[j].ID())
	})
}

// GamesTreeData drives the Games tree page.
type GamesTreeData struct {
	Workspace components.WorkspaceData
	Games     []TreeGameRow
	Selection TreeSelection
	QuickLook QuickLookData
	// Notice and Error report the outcome of a row action swapped back in place.
	Notice string
	Error  string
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

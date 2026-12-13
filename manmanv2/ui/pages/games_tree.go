package pages

import (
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
}

// TreeConfigRow is one config under a game. Paired is set when the config
// has exactly one deployment, which then renders on the config's own row.
type TreeConfigRow struct {
	Config      *manmanpb.GameConfig
	Paired      bool
	Deployments []TreeDeploymentRow
}

// TreeGameRow is one game at the top of the tree.
type TreeGameRow struct {
	Game    *manmanpb.Game
	Configs []TreeConfigRow
}

// NeedsAttention reports whether a deployment has crashed or failed.
func (d TreeDeploymentRow) NeedsAttention() bool {
	// TODO(impl): crashed/lost/failed session statuses.
	return false
}

// NeedsAttention reports whether any deployment under the config needs attention.
func (c TreeConfigRow) NeedsAttention() bool {
	// TODO(impl)
	return false
}

// NeedsAttention reports whether any deployment under the game needs attention.
func (g TreeGameRow) NeedsAttention() bool {
	// TODO(impl)
	return false
}

// SortGamesTree orders siblings so a subtree needing attention sorts first,
// otherwise by name.
func SortGamesTree(games []TreeGameRow) {
	// TODO(impl)
}

// GamesTreeData drives the Games tree page.
type GamesTreeData struct {
	Workspace components.WorkspaceData
	Games     []TreeGameRow
	Selection TreeSelection
	QuickLook QuickLookData
}

// QuickLookData is the resolved selection: the selected game, plus config and
// deployment when the selection is at those levels.
type QuickLookData struct {
	Selection  TreeSelection
	Game       *TreeGameRow
	Config     *TreeConfigRow
	Deployment *TreeDeploymentRow
}

// ResolveQuickLook finds the selected row and its ancestors in the tree.
func ResolveQuickLook(games []TreeGameRow, sel TreeSelection) QuickLookData {
	// TODO(impl)
	return QuickLookData{Selection: sel}
}

package main

import (
	"context"
	"io"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

// Shared tree row: a 3-level game > config > deployment sample, compared
// against the tree in 10-fleet.html.
func init() {
	Register(Fixture{
		Key:       "tree-row",
		Wireframe: "10-fleet.html",
		Title:     "Tree row",
		Page:      treeRowFixturePage,
	})
}

func rawSlot(html string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, html)
		return err
	})
}

// treeNode renders row with kids nested beneath it.
func treeNode(row components.TreeRowData, kids ...templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return components.TreeRow(row).Render(templ.WithChildren(ctx, templ.Join(kids...)), w)
	})
}

func treeLabel(level components.Level, name, status string) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		if err := components.LevelDot(level).Render(ctx, w); err != nil {
			return err
		}
		if _, err := io.WriteString(w, `<span class="font-semibold whitespace-nowrap">`+templ.EscapeString(name)+`</span>`); err != nil {
			return err
		}
		if status == "" {
			return nil
		}
		return components.StatusBadge(status).Render(ctx, w)
	})
}

func treeRowFixturePage() templ.Component {
	row := func(id string, depth int, level components.Level, name, status string) components.TreeRowData {
		return components.TreeRowData{
			ID: id, Depth: depth, Href: "#" + id, Status: status,
			Label: treeLabel(level, name, status),
		}
	}
	parent := func(r components.TreeRowData) components.TreeRowData {
		r.Expandable = true
		r.Status = ""
		return r
	}

	enshrouded := parent(row("game-2", 0, components.LevelGame, "Enshrouded", ""))
	enshrouded.Detail = rawSlot("1 config")
	enshrouded.Action = rawSlot(`<button class="btn btn-sm btn-ghost">Add config</button>`)
	ensDefault := row("dep-2", 1, components.LevelDeployment, "default / host-02", "crashed")
	ensDefault.Detail = rawSlot("exit 137, 12m ago")
	ensDefault.Action = rawSlot(`<button class="btn btn-sm btn-soft btn-success">Restart</button>`)

	valheim := parent(row("game-1", 0, components.LevelGame, "Valheim", ""))
	valheim.Detail = rawSlot("2 configs")
	valheim.Action = rawSlot(`<button class="btn btn-sm btn-ghost">Add config</button>`)
	vanilla := parent(row("cfg-11", 1, components.LevelConfig, "vanilla", ""))
	vanilla.Detail = rawSlot(`<span class="font-mono">lloesche/valheim-server:latest</span>`)
	host1 := row("dep-101", 2, components.LevelDeployment, "host-01", "running")
	host1.Selected = true
	host1.Detail = rawSlot(`<span class="font-mono">203.0.113.7:2456</span>`)
	host1.Action = rawSlot(`<button class="btn btn-sm btn-soft btn-error">Stop</button>`)
	host4 := row("dep-104", 2, components.LevelDeployment, "host-04", "stopped")
	host4.Detail = rawSlot("last ran 3d ago")
	host4.Action = rawSlot(`<button class="btn btn-sm btn-soft btn-success">Start</button>`)
	host5 := row("dep-105", 2, components.LevelDeployment, "host-05", "never_deployed")
	modded := parent(row("cfg-12", 1, components.LevelConfig, "modded-plus", ""))
	modded.Collapsed = true

	tree := treeNode(enshrouded, treeNode(ensDefault))
	tree2 := treeNode(valheim,
		treeNode(vanilla, treeNode(host1), treeNode(host4), treeNode(host5)),
		treeNode(modded, treeNode(row("dep-103", 2, components.LevelDeployment, "host-03", "running"))),
	)
	body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return components.TreeView("Games").Render(templ.WithChildren(ctx, templ.Join(tree, tree2)), w)
	})
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return components.WorkspaceLayout(components.WorkspaceData{
			Layout: components.LayoutData{Title: "Tree row", Active: "games", User: fixtureUser},
			Active: components.SectionGames,
		}).Render(templ.WithChildren(ctx, body), w)
	})
}

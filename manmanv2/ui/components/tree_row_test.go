package components

import (
	"context"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

func textSlot(s string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, templ.EscapeString(s))
		return err
	})
}

// sampleTree is game > config > two deployments, host-01 selected.
func sampleTree(selected string) templ.Component {
	row := func(id string, depth int, status string, expandable bool) TreeRowData {
		return TreeRowData{
			ID: id, Depth: depth, Href: "/games?sel=" + id, Status: status,
			Selected: id == selected, Expandable: expandable, Label: textSlot(id),
		}
	}
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		deps := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			if err := TreeRow(row("host-01", 2, "running", false)).Render(ctx, w); err != nil {
				return err
			}
			if err := TreeRow(row("host-04", 2, "stopped", false)).Render(ctx, w); err != nil {
				return err
			}
			return TreeRow(row("host-05", 2, "never_deployed", false)).Render(ctx, w)
		})
		config := templ.WithChildren(ctx, deps)
		cfg := templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
			return TreeRow(row("vanilla", 1, "", true)).Render(config, w)
		})
		game := TreeRow(row("valheim", 0, "", true))
		return TreeView("Games").Render(templ.WithChildren(ctx, templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			return game.Render(templ.WithChildren(ctx, cfg), w)
		})), w)
	})
}

var tagRe = regexp.MustCompile(`<(/?)([a-z]+)([^>]*)>`)

// rowGuideDepths maps each row id to the number of guide-line containers
// enclosing it.
func rowGuideDepths(t *testing.T, html string) map[string]int {
	t.Helper()
	var stack []string
	depths := map[string]int{}
	idRe := regexp.MustCompile(`href="/games\?sel=([^"]+)"`)
	for _, m := range tagRe.FindAllStringSubmatch(html, -1) {
		closing, name, attrs := m[1] == "/", m[2], m[3]
		if name != "div" {
			if name == "a" && !closing {
				if id := idRe.FindStringSubmatch(attrs); id != nil {
					n := 0
					for _, a := range stack {
						if strings.Contains(a, "data-tree-guide=") && strings.Contains(a, "border-l") {
							n++
						}
					}
					depths[id[1]] = n
				}
			}
			continue
		}
		if closing {
			stack = stack[:len(stack)-1]
		} else {
			stack = append(stack, attrs)
		}
	}
	if len(stack) != 0 {
		t.Fatalf("unbalanced divs: %d left open", len(stack))
	}
	return depths
}

func TestTreeRow_GuideLinePerLevel(t *testing.T) {
	html := renderComponent(t, sampleTree("host-01"))
	want := map[string]int{"valheim": 0, "vanilla": 1, "host-01": 2, "host-04": 2, "host-05": 2}
	got := rowGuideDepths(t, html)
	for id, d := range want {
		if got[id] != d {
			t.Errorf("row %s inside %d guide lines, want %d", id, got[id], d)
		}
	}
	for _, d := range []string{`data-tree-guide="1"`, `data-tree-guide="2"`} {
		if strings.Count(html, d) != 1 {
			t.Errorf("want one %s container in:\n%s", d, html)
		}
	}
}

func TestTreeRow_ExactlyOneAriaCurrent(t *testing.T) {
	for _, sel := range []string{"valheim", "vanilla", "host-04"} {
		html := renderComponent(t, sampleTree(sel))
		if n := strings.Count(html, `aria-current="`); n != 1 {
			t.Fatalf("selected %s: want 1 aria-current, got %d", sel, n)
		}
		if !regexp.MustCompile(`href="/games\?sel=` + sel + `"[^>]*aria-current="page"`).MatchString(html) {
			t.Errorf("aria-current not on %s's row link", sel)
		}
		hl := regexp.MustCompile(`(?s)<div data-tree-row[^>]*class="[^"]*border-primary bg-primary/10"[^>]*>\s*(?:<button.*?</button>\s*)?<a href="/games\?sel=([^"]+)"`).FindAllStringSubmatch(html, -1)
		if len(hl) != 1 || hl[0][1] != sel {
			t.Errorf("selected %s: highlighted rows = %v", sel, hl)
		}
	}
	if html := renderComponent(t, sampleTree("")); strings.Contains(html, `aria-current="`) {
		t.Error("no row selected but aria-current rendered")
	}
	// Client-side selection clears every previous aria-current before setting one.
	if !strings.Contains(treeSelectData, "removeAttribute('aria-current')") {
		t.Error("select() does not clear the previous aria-current")
	}
}

func TestTreeRow_DimmedDotForStoppedAndNeverDeployed(t *testing.T) {
	html := renderComponent(t, sampleTree(""))
	rowRe := regexp.MustCompile(`(?s)<div data-tree-row[^>]*>.*?href="/games\?sel=([^"]+)".*?</a>`)
	rows := map[string]string{}
	for _, m := range rowRe.FindAllStringSubmatch(html, -1) {
		rows[m[1]] = m[0]
	}
	for _, id := range []string{"host-04", "host-05"} {
		r := rows[id]
		if !strings.Contains(r, "data-dimmed") || !strings.Contains(r, "bg-base-content opacity-40") {
			t.Errorf("%s dot not dimmed: %s", id, r)
		}
	}
	if r := rows["host-01"]; strings.Contains(r, "data-dimmed") || !strings.Contains(r, "bg-success") {
		t.Errorf("running row dimmed or not green: %s", r)
	}
	if strings.Contains(rows["valheim"], "rounded-full") {
		t.Error("row without status rendered a dot")
	}
}

func TestTreeDotClass_UnmappedStatusStaysVisible(t *testing.T) {
	c := TreeDotClass("rebalancing")
	if strings.Contains(c, "bg-neutral") || !strings.Contains(c, "bg-base-content/70") {
		t.Errorf("unmapped status dot = %q", c)
	}
}

func TestTreeRow_CaretAndCollapse(t *testing.T) {
	open := renderComponent(t, TreeRow(TreeRowData{ID: "g", Href: "/g", Expandable: true}))
	if !strings.Contains(open, `aria-controls="g-children"`) || !strings.Contains(open, `aria-expanded="true"`) {
		t.Errorf("caret missing aria wiring: %s", open)
	}
	if strings.Contains(open, "display: none") {
		t.Error("expanded row hides its children")
	}
	closed := renderComponent(t, TreeRow(TreeRowData{ID: "g", Href: "/g", Expandable: true, Collapsed: true}))
	if !strings.Contains(closed, `aria-expanded="false"`) || !strings.Contains(closed, "display: none") {
		t.Errorf("collapsed row still shows children: %s", closed)
	}
	leaf := renderComponent(t, TreeRow(TreeRowData{ID: "d", Href: "/d", Action: textSlot("Stop")}))
	if strings.Contains(leaf, "aria-expanded") || strings.Contains(leaf, "data-tree-guide") {
		t.Error("leaf row rendered a caret or children container")
	}
	if !strings.Contains(leaf, `<div class="ml-auto shrink-0">Stop</div>`) {
		t.Errorf("action slot not rendered trailing: %s", leaf)
	}
}

// The caret's rotation must follow aria-expanded only: a static -rotate-90
// survives Alpine's x-bind:class and pins an expanded row's caret at ▸.
func TestTreeRow_CaretRotationFollowsAriaExpanded(t *testing.T) {
	for _, collapsed := range []bool{false, true} {
		out := renderComponent(t, TreeRow(TreeRowData{ID: "g", Href: "/g", Expandable: true, Collapsed: collapsed}))
		if regexp.MustCompile(`class="(?:[^"]* )?-rotate-90`).MatchString(out) {
			t.Errorf("collapsed=%v: static -rotate-90 emitted: %s", collapsed, out)
		}
		if strings.Contains(out, "x-bind:class") {
			t.Errorf("collapsed=%v: caret class bound reactively on top of static classes", collapsed)
		}
		if !strings.Contains(out, `class="group cursor-pointer"`) || !strings.Contains(out, "group-aria-[expanded=false]:-rotate-90") {
			t.Errorf("collapsed=%v: caret not driven by the button's aria-expanded: %s", collapsed, out)
		}
	}
}

func renderTreeRow(t *testing.T, row TreeRowData) string {
	t.Helper()
	var b strings.Builder
	if err := TreeRow(row).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestTreeRow_AsideOutsideSelectLink(t *testing.T) {
	html := renderTreeRow(t, TreeRowData{
		ID: "d1", Href: "/games?sel=deployment:1", Label: textSlot("host-01"),
		Aside: textSlot("ASIDE"), Action: textSlot("ACTION"),
	})
	link := regexp.MustCompile(`(?s)<a [^>]*data-tree-select.*?</a>`).FindString(html)
	if !strings.Contains(link, "host-01") || strings.Contains(link, "ASIDE") {
		t.Errorf("label belongs inside the link and the aside outside it, link: %s", link)
	}
	if !(strings.Index(html, "</a>") < strings.Index(html, "ASIDE") && strings.Index(html, "ASIDE") < strings.Index(html, "ACTION")) {
		t.Errorf("expected link, then aside, then action: %s", html)
	}
	if !strings.Contains(link, `class="contents"`) {
		t.Errorf("the link must not box its content, so label, detail and aside share one line: %s", link)
	}
}

func TestTreeRow_AttentionAndAncestor(t *testing.T) {
	plain := renderTreeRow(t, TreeRowData{ID: "a", Href: "/x"})
	if !strings.Contains(plain, `data-border="border-base-300"`) || !strings.Contains(plain, "border-base-300 bg-base-100") {
		t.Errorf("plain row: %s", plain)
	}
	attn := renderTreeRow(t, TreeRowData{ID: "b", Href: "/x", Attention: true, Ancestor: true})
	if !strings.Contains(attn, `data-border="border-error/40"`) || !strings.Contains(attn, "border-error/40 bg-base-200") {
		t.Errorf("attention ancestor row: %s", attn)
	}
	sel := renderTreeRow(t, TreeRowData{ID: "c", Href: "/x", Attention: true, Selected: true})
	if !strings.Contains(sel, "border-primary bg-primary/10") || strings.Contains(sel, "border-error/40 bg") {
		t.Errorf("selection wins over attention: %s", sel)
	}
	// Client-side selection recomputes the ancestor shading along the new path.
	if !strings.Contains(treeSelectData, "row.dataset.border") || !strings.Contains(treeSelectData, "path.has(row)") {
		t.Error("select() does not restore borders or ancestor shading")
	}
}

func TestTreeRow_Dashed(t *testing.T) {
	if html := renderTreeRow(t, TreeRowData{ID: "c1", Href: "/x", Dashed: true}); !strings.Contains(html, "border-dashed") {
		t.Errorf("Dashed rows draw a dashed border: %s", html)
	}
	if html := renderTreeRow(t, TreeRowData{ID: "c2", Href: "/x"}); strings.Contains(html, "border-dashed") {
		t.Errorf("rows are solid by default")
	}
}

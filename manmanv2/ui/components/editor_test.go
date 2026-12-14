package components

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
)

func renderEditorFrame(t *testing.T, data EditorFrameData) string {
	t.Helper()
	child := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, `<textarea name="patch_content">  draft body  </textarea>`)
		return err
	})
	var buf bytes.Buffer
	ctx := templ.WithChildren(context.Background(), child)
	if err := EditorFrame(data).Render(ctx, &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

// outsideTemplate strips the clean-state <template> so assertions only see
// markup that is live in the DOM.
func outsideTemplate(html string) string {
	start := strings.Index(html, "<template data-editor-unsaved-template>")
	if start < 0 {
		return html
	}
	end := strings.Index(html[start:], "</template>")
	if end < 0 {
		return html[:start]
	}
	return html[:start] + html[start+end+len("</template>"):]
}

func baseFrame() EditorFrameData {
	return EditorFrameData{
		Scope:      "config:12:patches:3",
		Version:    7,
		SaveURL:    "/configs/12/patches/3",
		DiscardURL: "/configs/12/patches/3",
	}
}

// Test plan #7: the unsaved bar and leave guard are absent at rest.
func TestEditorFrame_CleanHasNoUnsavedBarOrLeaveGuard(t *testing.T) {
	html := renderEditorFrame(t, baseFrame())
	live := outsideTemplate(html)

	if strings.Contains(live, "<div data-editor-unsaved-bar") {
		t.Errorf("clean frame renders a live unsaved bar:\n%s", live)
	}
	if strings.Contains(html, "<script data-editor-leave-guard") {
		t.Errorf("clean frame renders the leave guard")
	}
	if !strings.Contains(html, `data-editor-dirty="false"`) {
		t.Errorf("clean frame not marked clean")
	}
	if !strings.Contains(html, "<template data-editor-unsaved-template>") {
		t.Errorf("clean frame lacks the unsaved bar template the tracker clones")
	}
	if !strings.Contains(html, `name="expected_version" value="7"`) {
		t.Errorf("hidden expected_version missing")
	}
	if !strings.Contains(html, "data-editor-tracker") {
		t.Errorf("tracker script missing")
	}
	if !strings.Contains(html, "  draft body  ") {
		t.Errorf("children not rendered verbatim")
	}
}

// Test plan #7: every dirty state renders the bar and arms the leave guard.
func TestEditorFrame_DirtyStatesRenderBarAndLeaveGuard(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*EditorFrameData)
		marker string
	}{
		{"dirty", func(d *EditorFrameData) { d.State = EditorDirty; d.Changes = 2 }, "2 changes"},
		{"invalid", func(d *EditorFrameData) {
			d.State = EditorInvalid
			d.Errors = []FieldError{{Field: "patch_content", Message: "not valid JSON"}}
		}, "data-editor-validation-errors"},
		{"save failed", func(d *EditorFrameData) {
			d.State = EditorSaveFailed
			d.SaveError = "the control API did not answer."
		}, "data-editor-retry"},
		{"conflict", func(d *EditorFrameData) {
			d.State = EditorConflict
			d.Conflict = &EditorConflictInfo{
				CurrentVersion: 8,
				SavedBy:        "alice",
				SavedAt:        time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC),
				CurrentContent: `{"a":1}`,
			}
		}, "data-editor-conflict-current"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := baseFrame()
			tc.mutate(&d)
			html := renderEditorFrame(t, d)
			live := outsideTemplate(html)
			if !strings.Contains(live, "<div data-editor-unsaved-bar") {
				t.Errorf("dirty frame lacks unsaved bar")
			}
			if !strings.Contains(html, "<script data-editor-leave-guard") {
				t.Errorf("dirty frame lacks leave guard")
			}
			if strings.Contains(html, "<template data-editor-unsaved-template>") {
				t.Errorf("dirty frame should not carry the clean template")
			}
			if !strings.Contains(html, `data-editor-dirty="true"`) {
				t.Errorf("dirty frame not marked dirty")
			}
			if !strings.Contains(html, tc.marker) {
				t.Errorf("missing %q", tc.marker)
			}
			if !strings.Contains(html, "  draft body  ") {
				t.Errorf("draft not rendered verbatim")
			}
		})
	}
}

func TestEditorFrame_ValidationErrorsDisableSaveWarningsDoNot(t *testing.T) {
	d := baseFrame()
	d.State = EditorInvalid
	d.Errors = []FieldError{{Message: "bad"}}
	html := renderEditorFrame(t, d)
	if !strings.Contains(html, `data-editor-save disabled`) {
		t.Errorf("Save not disabled with blocking errors:\n%s", html)
	}

	d = baseFrame()
	d.State = EditorDirty
	d.Warnings = []string{"port overlaps another deployment"}
	html = renderEditorFrame(t, d)
	if strings.Contains(html, `data-editor-save disabled`) {
		t.Errorf("Save disabled by warnings only")
	}
	if !strings.Contains(html, "data-editor-validation-warnings") {
		t.Errorf("warnings not rendered")
	}
}

func TestEditorFrame_ConflictShowsWhoAndWhen(t *testing.T) {
	d := baseFrame()
	d.State = EditorConflict
	d.Conflict = &EditorConflictInfo{
		CurrentVersion: 8,
		SavedBy:        "alice",
		SavedAt:        time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC),
		CurrentContent: "port = 1234",
	}
	html := renderEditorFrame(t, d)
	for _, want := range []string{"alice saved v8", AbsoluteTime(d.Conflict.SavedAt), "port = 1234"} {
		if !strings.Contains(html, want) {
			t.Errorf("conflict alert missing %q", want)
		}
	}
}

func TestEditorFrameData_ChangeLabel(t *testing.T) {
	for n, want := range map[int]string{0: "Unsaved changes", 1: "1 change", 3: "3 changes"} {
		if got := (EditorFrameData{Changes: n}).ChangeLabel(); got != want {
			t.Errorf("ChangeLabel(%d) = %q, want %q", n, got, want)
		}
	}
}

func renderEditorComponent(t *testing.T, c templ.Component) string {
	t.Helper()
	var buf bytes.Buffer
	if err := c.Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

func textComponent(s string) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	})
}

func layoutData() EditorLayoutData {
	return EditorLayoutData{
		ID:       "actions",
		Title:    "Actions",
		Selected: "b",
		List:     OrderedListData{Name: "action", AddLabel: "Add action", Reorder: true, Remove: true},
		Items: []EditorItem{
			{Key: "a", Label: "Restart", Detail: textComponent(`<input name="row.0.label" value="Restart">`)},
			{Key: "b", Label: "Backup", Meta: "backup_now", Badges: []EditorBadge{{Label: "Game", Variant: "info"}},
				Detail: textComponent(`<input name="row.1.label" value="Backup">`)},
		},
	}
}

// Every item's fields render so switching items keeps the draft; only the
// selected pane is visible and highlighted.
func TestEditorLayout_RendersEveryPaneAndHighlightsSelected(t *testing.T) {
	html := renderEditorComponent(t, EditorLayout(layoutData()))
	for _, want := range []string{
		`name="row.0.label"`, `name="row.1.label"`,
		`<section id="actions-detail-0" data-editor-detail="a" aria-label="Restart" hidden>`,
		`<section id="actions-detail-1" data-editor-detail="b" aria-label="Backup">`,
		`name="selected" value="b" data-editor-ignore data-editor-selected-input`,
		`value="action:add"`, `value="action:up:1"`, `value="action:down:0"`, `value="action:remove:1"`,
		"backup_now", "badge-soft badge-info",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("layout missing %q", want)
		}
	}
	if !strings.Contains(html, `class="`+editorItemClass(true)+`" data-editor-select="b"`) {
		t.Errorf("selected item not highlighted:\n%s", html)
	}
	list := html[strings.Index(html, "<ol"):strings.Index(html, "</ol>")]
	if strings.Count(list, "aria-current") != 1 {
		t.Errorf("want exactly one aria-current item")
	}
	if !strings.Contains(html, `value="action:up:0" class="btn btn-sm btn-square btn-ghost join-item" disabled`) {
		t.Errorf("first item's Move up not disabled")
	}
}

// An item stacks its label above its meta row and clips long paths inside
// the button, so they never overlap the row's move buttons.
func TestEditorItemClass_StacksAndClips(t *testing.T) {
	for _, sel := range []bool{true, false} {
		classes := strings.Fields(editorItemClass(sel))
		for _, want := range []string{"flex-col", "items-start", "min-w-0", "overflow-hidden"} {
			if !slices.Contains(classes, want) {
				t.Errorf("editorItemClass(%v) missing %q", sel, want)
			}
		}
	}
	html := renderEditorComponent(t, EditorLayout(layoutData()))
	if !strings.Contains(html, `<span class="block max-w-full min-w-0 truncate font-mono" title="backup_now">backup_now</span>`) {
		t.Errorf("item meta does not truncate:\n%s", html)
	}
}

// Edited compares each pane with its loaded values, so reverting an edit
// clears the badge just as it clears the unsaved bar.
func TestEditorLayout_EditedBadgeClearsOnRevert(t *testing.T) {
	html := renderEditorComponent(t, EditorLayout(layoutData()))
	for _, want := range []string{
		"loaded.set(s, values(s))",
		"loaded.get(s) !== values(s)",
		"badge.hidden = !edited",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("layout script missing %q", want)
		}
	}
	if strings.Contains(html, "badge.hidden = false") {
		t.Errorf("Edited badge is set once and never cleared")
	}
}

func TestEditorLayout_UnknownSelectionFallsBackToFirst(t *testing.T) {
	d := layoutData()
	d.Selected = "gone"
	html := renderEditorComponent(t, EditorLayout(d))
	if !strings.Contains(html, `data-editor-detail="a" aria-label="Restart">`) {
		t.Errorf("first pane not shown for unknown selection")
	}
	d.Items = nil
	html = renderEditorComponent(t, EditorLayout(d))
	if !strings.Contains(html, "data-editor-layout-empty") {
		t.Errorf("empty list label missing")
	}
}

func TestOrderedList_NestedOpsAreNamespaced(t *testing.T) {
	steps := OrderedListData{Name: "volume.2.step", AddLabel: "Add step", Reorder: true, Remove: true, ItemNoun: "step"}
	html := renderEditorComponent(t, OrderedList(steps, []OrderedListItem{
		{Key: "s0", Body: textComponent("stop")},
		{Key: "s1", Body: textComponent("flush")},
	}))
	for _, want := range []string{
		`data-ordered-list="volume.2.step"`, `value="volume.2.step:add"`,
		`value="volume.2.step:down:0"`, `value="volume.2.step:remove:1"`,
		`aria-label="Move step 2 up"`, "data-ordered-list-keys",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("ordered list missing %q", want)
		}
	}
	if strings.Contains(html, "data-ordered-list-empty") {
		t.Errorf("non-empty list shows empty label")
	}
}

func TestParseListOp(t *testing.T) {
	cases := map[string]struct {
		op ListOp
		ok bool
	}{
		"action:add":         {ListOp{List: "action", Kind: ListOpAdd}, true},
		"volume.2.step:up:3": {ListOp{List: "volume.2.step", Kind: ListOpUp, Index: 3}, true},
		"action:remove:0":    {ListOp{List: "action", Kind: ListOpRemove}, true},
		"action:select:1":    {ListOp{List: "action", Kind: ListOpSelect, Index: 1}, true},
		"action:up":          {ListOp{}, false},
		"action:up:-1":       {ListOp{}, false},
		"action:add:1":       {ListOp{}, false},
		"action:explode:1":   {ListOp{}, false},
		"":                   {ListOp{}, false},
		"add_action":         {ListOp{}, false},
	}
	for in, want := range cases {
		got, ok := ParseListOp(in)
		if ok != want.ok || got != want.op {
			t.Errorf("ParseListOp(%q) = %+v, %v; want %+v, %v", in, got, ok, want.op, want.ok)
		}
		if ok && ListOpValue(got.List, got.Kind, got.Index) != in {
			t.Errorf("ListOpValue round trip of %q failed", in)
		}
	}
}

func TestApplyListOp(t *testing.T) {
	items := []string{"a", "b", "c"}
	cases := []struct {
		op   ListOp
		want []string
		sel  int
	}{
		{ListOp{Kind: ListOpAdd}, []string{"a", "b", "c", "new"}, 3},
		{ListOp{Kind: ListOpUp, Index: 1}, []string{"b", "a", "c"}, 0},
		{ListOp{Kind: ListOpUp, Index: 0}, []string{"a", "b", "c"}, 0},
		{ListOp{Kind: ListOpDown, Index: 1}, []string{"a", "c", "b"}, 2},
		{ListOp{Kind: ListOpDown, Index: 2}, []string{"a", "b", "c"}, 2},
		{ListOp{Kind: ListOpRemove, Index: 2}, []string{"a", "b"}, 1},
		{ListOp{Kind: ListOpRemove, Index: 0}, []string{"b", "c"}, 0},
		{ListOp{Kind: ListOpSelect, Index: 2}, []string{"a", "b", "c"}, 2},
		{ListOp{Kind: ListOpRemove, Index: 9}, []string{"a", "b", "c"}, -1},
	}
	for _, tc := range cases {
		got, sel := ApplyListOp(items, tc.op, func() string { return "new" })
		if strings.Join(got, ",") != strings.Join(tc.want, ",") || sel != tc.sel {
			t.Errorf("ApplyListOp(%+v) = %v, %d; want %v, %d", tc.op, got, sel, tc.want, tc.sel)
		}
	}
	if strings.Join(items, ",") != "a,b,c" {
		t.Errorf("ApplyListOp mutated its input: %v", items)
	}
	if got, sel := ApplyListOp([]string{"only"}, ListOp{Kind: ListOpRemove}, nil); len(got) != 0 || sel != -1 {
		t.Errorf("removing the last item = %v, %d", got, sel)
	}
}

// The switch guard runs on htmx 4's htmx:config:request (not htmx:confirm),
// covers scope switches inside an editor, and ignores selection inputs.
func TestEditorTracker_GuardsScopeSwitchesAndIgnoresSelection(t *testing.T) {
	html := renderEditorFrame(t, baseFrame())
	for _, want := range []string{
		"htmx:config:request",
		"insideEditor(elt) && !elt.matches('[data-editor-scope-switch]')",
		"[data-editor-ignore][name]",
		"beforeunload",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("tracker missing %q", want)
		}
	}
	if strings.Contains(html, "addEventListener('htmx:confirm'") {
		t.Errorf("tracker relies on htmx:confirm, which htmx 4 fires only for hx-confirm")
	}
}

// A save swap must not run htmx's settle step: it copies the old element's
// value onto the focused input, so Enter-to-save would show the stale value.
func TestEditorFrame_SaveSwapSkipsSettle(t *testing.T) {
	html := renderEditorFrame(t, baseFrame())
	if !strings.Contains(html, `hx-swap="outerHTML settle:0"`) {
		t.Errorf("editor form must swap with settle:0:\n%s", html)
	}
}

// Enter in a field submits the form's first submit button, so the frame's
// default save must precede every op button in the children.
func TestEditorFrame_DefaultSubmitPrecedesOpButtons(t *testing.T) {
	child := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, `<input name="name"/><button type="submit" name="op" value="env-add">Add</button>`)
		return err
	})
	var buf bytes.Buffer
	if err := EditorFrame(baseFrame()).Render(templ.WithChildren(context.Background(), child), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	html := buf.String()
	first := strings.Index(html, `type="submit"`)
	def := strings.Index(html, "data-editor-default-submit")
	op := strings.Index(html, `value="env-add"`)
	if def < 0 || first < 0 || op < 0 {
		t.Fatalf("missing default submit or op button:\n%s", html)
	}
	if first > def || def > op {
		t.Errorf("first submit in the form must be the default save (first=%d default=%d op=%d):\n%s", first, def, op, html)
	}
	tag := html[strings.LastIndex(html[:def], "<button"):def]
	if strings.Contains(tag, "name=") {
		t.Errorf("default submit must post no op: %s", tag)
	}
}

// Blocking errors turn the one unsaved bar red with the error list inside
// it, instead of a separate alert above it.
func TestEditorFrame_InvalidRendersSingleRedBar(t *testing.T) {
	f := baseFrame()
	f.State = EditorInvalid
	f.Changes = 1
	f.Errors = []FieldError{{Field: "Name", Message: "Name is required."}, {Message: "Image is required."}}
	live := outsideTemplate(renderEditorFrame(t, f))

	start := strings.Index(live, "<div data-editor-unsaved-bar")
	if start < 0 {
		t.Fatalf("invalid frame has no unsaved bar:\n%s", live)
	}
	if strings.Count(live, "data-editor-validation-errors") != 1 {
		t.Errorf("want exactly one validation error list:\n%s", live)
	}
	if strings.Index(live, "data-editor-validation-errors") < start {
		t.Errorf("validation errors must be inside the unsaved bar:\n%s", live)
	}
	for _, want := range []string{"border-error bg-error/10", "Fix 2 errors to save. Your draft is kept.", "Name is required.", "Image is required."} {
		if !strings.Contains(live, want) {
			t.Errorf("invalid bar missing %q:\n%s", want, live)
		}
	}
	if strings.Contains(live, "Fix these before saving") {
		t.Errorf("invalid frame must not render a second alert:\n%s", live)
	}

	f.State, f.Errors = EditorDirty, nil
	dirty := outsideTemplate(renderEditorFrame(t, f))
	if !strings.Contains(dirty, "border-warning bg-warning/10") || strings.Contains(dirty, "border-error") {
		t.Errorf("dirty bar without errors must be the warning bar:\n%s", dirty)
	}
}

func TestEditorFrame_SinceLabel(t *testing.T) {
	f := baseFrame()
	f.State = EditorDirty
	if html := renderEditorFrame(t, f); !strings.Contains(html, "since v7.") {
		t.Errorf("versioned scope must name its version:\n%s", html)
	}
	f.Version = 0
	if html := renderEditorFrame(t, f); strings.Contains(html, "since v0") || !strings.Contains(html, "since you opened it.") {
		t.Errorf("versionless scope must not show v0:\n%s", html)
	}
}

func TestConflictAlert_VersionlessWording(t *testing.T) {
	f := baseFrame()
	f.Version = 0
	f.State = EditorConflict
	f.Conflict = &EditorConflictInfo{CurrentContent: "Image: x"}
	html := renderEditorFrame(t, f)
	if strings.Contains(html, "v0") {
		t.Errorf("versionless conflict must not name v0:\n%s", html)
	}
	for _, want := range []string{"Someone else saved this since you opened it.", "Replaces their changes with your draft."} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q:\n%s", want, html)
		}
	}
	f.Conflict = &EditorConflictInfo{CurrentVersion: 8, SavedBy: "alex"}
	if html := renderEditorFrame(t, f); !strings.Contains(html, "alex saved v8 at") || !strings.Contains(html, "Replaces v8 with your draft.") {
		t.Errorf("versioned conflict must keep its version wording:\n%s", html)
	}
}

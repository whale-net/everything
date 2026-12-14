package pages

import (
	"context"
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func renderActionsEditorForm(t *testing.T, data ActionsEditorData) string {
	t.Helper()
	var sb strings.Builder
	if err := ActionsEditorForm(data).Render(context.Background(), &sb); err != nil {
		t.Fatalf("ActionsEditorForm render failed: %v", err)
	}
	return sb.String()
}

func configActionsData(state components.EditorState) ActionsEditorData {
	game := func(id int64, name string) *manmanpb.ActionDefinition {
		return &manmanpb.ActionDefinition{ActionId: id, Name: name, Label: name, CommandTemplate: name + "-cmd"}
	}
	return ActionsEditorData{
		Level:    components.LevelConfig,
		GameID:   1,
		ConfigID: 3,
		Frame:    components.EditorFrameData{Scope: "game_config:3:actions", Version: 4, SaveURL: "/save", DiscardURL: "/save?fragment=form", State: state},
		Rows: []ActionEditorRow{
			{Kind: ActionRowInherited, GameActionID: 1, GameAction: game(1, "save")},
			{Kind: ActionRowInherited, GameActionID: 2, GameAction: game(2, "restart"), Action: &manmanpb.ActionDefinition{Name: "restart", Label: "Restart now"}},
			{Kind: ActionRowInherited, GameActionID: 3, GameAction: game(3, "stop"), Hidden: true},
			{Kind: ActionRowOwn, Action: &manmanpb.ActionDefinition{ActionId: 7, Name: "announce"}},
		},
	}
}

// rowMarkup returns the rendered detail pane for the row named name.
func rowMarkup(t *testing.T, body, name string) string {
	t.Helper()
	start := strings.Index(body, `data-action-name="`+name+`"`)
	if start < 0 {
		t.Fatalf("row %q not rendered", name)
	}
	end := strings.Index(body[start:], "</section>")
	return body[start : start+end]
}

// itemMarkup returns the rendered master-list entry for row i.
func itemMarkup(t *testing.T, body string, i int) string {
	t.Helper()
	start := strings.Index(body, `data-editor-item="`+ActionItemKey(i)+`"`)
	if start < 0 {
		t.Fatalf("list item %d not rendered", i)
	}
	end := strings.Index(body[start:], "</li>")
	return body[start : start+end]
}

func TestActionsEditorForm_RowBadges(t *testing.T) {
	body := renderActionsEditorForm(t, configActionsData(components.EditorClean))

	cases := []struct {
		name     string
		want     []string
		dontWant []string
	}{
		{"save", []string{`data-action-badge="game-default"`, ">Override<", "Hide on this config"}, []string{`data-action-badge="overridden"`, `data-action-badge="hidden"`}},
		{"restart", []string{`data-action-badge="overridden"`, "Revert to game"}, []string{`data-action-badge="game-default"`, `data-action-badge="hidden"`}},
		{"stop", []string{`data-action-badge="game-default"`, `data-action-badge="hidden"`}, []string{`data-action-badge="overridden"`}},
		{"announce", []string{`data-action-badge="own"`, ">Config<", "Delete on save"}, []string{`data-action-badge="game-default"`, `data-action-badge="hidden"`, ">Override<"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := rowMarkup(t, body, tc.name)
			for _, w := range tc.want {
				if !strings.Contains(row, w) {
					t.Errorf("row %q missing %q", tc.name, w)
				}
			}
			for _, w := range tc.dontWant {
				if strings.Contains(row, w) {
					t.Errorf("row %q unexpectedly has %q", tc.name, w)
				}
			}
		})
	}
}

func TestActionsEditorForm_UnsavedBarOnlyWhenDirty(t *testing.T) {
	clean := renderActionsEditorForm(t, configActionsData(components.EditorClean))
	slot := clean[strings.Index(clean, "data-editor-bar-slot"):]
	slot = slot[:strings.Index(slot, "</div>")]
	if strings.Contains(slot, "data-editor-unsaved-bar") {
		t.Errorf("clean editor renders the unsaved bar in its slot")
	}
	if strings.Contains(clean, "data-editor-leave-guard") {
		t.Errorf("clean editor arms the leave guard")
	}
	if !strings.Contains(clean, `data-editor-dirty="false"`) {
		t.Errorf("clean editor not marked clean")
	}

	for _, state := range []components.EditorState{components.EditorDirty, components.EditorInvalid, components.EditorConflict, components.EditorSaveFailed} {
		body := renderActionsEditorForm(t, configActionsData(state))
		slot := body[strings.Index(body, "data-editor-bar-slot"):]
		if !strings.Contains(slot[:strings.Index(slot, "data-action-row=")], "data-editor-unsaved-bar") {
			t.Errorf("state %v: unsaved bar not rendered in its slot", state)
		}
		if !strings.Contains(body, `data-editor-dirty="true"`) {
			t.Errorf("state %v: editor not marked dirty", state)
		}
	}
}

func TestActionsEditorForm_GameLevelHasNoInheritedControls(t *testing.T) {
	data := ActionsEditorData{
		Level: components.LevelGame,
		Frame: components.EditorFrameData{Scope: "game:1:actions", Version: 1, SaveURL: "/save"},
		Rows:  []ActionEditorRow{{Kind: ActionRowOwn, Action: &manmanpb.ActionDefinition{ActionId: 1, Name: "save"}}},
	}
	body := renderActionsEditorForm(t, data)
	for _, w := range []string{"Override", "Hide on this config", `data-action-badge="game-default"`} {
		if strings.Contains(body, w) {
			t.Errorf("game-level editor renders %q", w)
		}
	}
	if !strings.Contains(rowMarkup(t, body, "save"), ">Game<") {
		t.Errorf("game-level own action not badged Game")
	}
}

// The master list badges each action as inherited, overridden, hidden or
// added at this level.
func TestActionsEditorForm_ListSourceBadges(t *testing.T) {
	body := renderActionsEditorForm(t, configActionsData(components.EditorClean))
	if !strings.Contains(body, `data-editor-layout="actions-editor"`) {
		t.Fatalf("editor not rendered on the shared EditorLayout")
	}
	cases := []struct {
		i        int
		want     []string
		dontWant []string
	}{
		{0, []string{">Game<"}, []string{"Overridden here", "Hidden here"}},
		{1, []string{">Overridden here<"}, []string{">Game<", "Hidden here"}},
		{2, []string{">Hidden here<"}, []string{"Overridden here"}},
		{3, []string{">Config<"}, []string{">Game<", "Overridden here", "Hidden here"}},
	}
	for _, tc := range cases {
		item := itemMarkup(t, body, tc.i)
		for _, w := range tc.want {
			if !strings.Contains(item, w) {
				t.Errorf("item %d missing %q", tc.i, w)
			}
		}
		for _, w := range tc.dontWant {
			if strings.Contains(item, w) {
				t.Errorf("item %d unexpectedly has %q", tc.i, w)
			}
		}
	}
}

// The posted selection picks the visible detail pane; the others stay in
// the form, hidden.
func TestActionsEditorForm_SelectedDetail(t *testing.T) {
	data := configActionsData(components.EditorClean)
	data.Selected = ActionItemKey(3)
	body := renderActionsEditorForm(t, data)
	if !strings.Contains(itemMarkup(t, body, 3), "aria-current") {
		t.Errorf("selected item not marked current")
	}
	if strings.Contains(itemMarkup(t, body, 0), "aria-current") {
		t.Errorf("first item still marked current")
	}
	if !strings.Contains(body, `data-editor-detail="action-0" aria-label="save" hidden`) {
		t.Errorf("unselected detail pane not hidden")
	}
	if strings.Contains(body, `data-editor-detail="action-3" aria-label="announce" hidden`) {
		t.Errorf("selected detail pane hidden")
	}
	if strings.Count(body, `name="row" value=`) != len(data.Rows) {
		t.Errorf("every row's fields must stay in the form")
	}
}

// The detail form edits the selected action with the shared field
// components, and an invalid row is flagged in the list with its error inline.
func TestActionsEditorForm_DetailUsesSharedFields(t *testing.T) {
	data := configActionsData(components.EditorInvalid)
	data.Frame.Errors = []components.FieldError{{Field: "row.3.a.command_template", Message: "{{ .x }} is not a parameter"}}
	body := renderActionsEditorForm(t, data)
	row := rowMarkup(t, body, "announce")
	for _, w := range []string{
		`<span class="fieldset-legend">Command template</span>`,
		`<span class="fieldset-legend">Button label</span>`,
		`<span class="fieldset-legend">Name</span>`,
		`class="input w-full input-error font-mono"`,
		"{{ .x }} is not a parameter",
		"data-action-preview",
	} {
		if !strings.Contains(row, w) {
			t.Errorf("announce detail missing %q", w)
		}
	}
	if !strings.Contains(itemMarkup(t, body, 3), "data-editor-item-invalid") {
		t.Errorf("invalid row not flagged in the list")
	}
	if strings.Contains(itemMarkup(t, body, 0), "data-editor-item-invalid") {
		t.Errorf("valid row flagged in the list")
	}
}

// The full page renders inside the workspace shell, not the legacy layout.
func TestActionsEditor_WorkspaceShell(t *testing.T) {
	data := configActionsData(components.EditorClean)
	data.EntityName = "vanilla"
	var sb strings.Builder
	if err := ActionsEditor(components.LayoutData{Title: "vanilla actions"}, data).Render(context.Background(), &sb); err != nil {
		t.Fatalf("render: %v", err)
	}
	body := sb.String()
	for _, w := range []string{
		`class="menu-active" aria-current="page"><span>Games</span>`,
		">vanilla actions</h1>",
		`id="` + ActionsVersionID + `"`,
		`data-editor-layout="actions-editor"`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("page missing %q", w)
		}
	}
	i := strings.Index(body, `id="`+ActionsVersionID+`"`)
	if label := body[i : i+strings.Index(body[i:], ">")]; strings.Contains(label, "hx-swap-oob") {
		t.Errorf("full page renders the version out of band: %s", label)
	}
}

// A swapped fragment carries the new version out of band.
func TestActionsEditorFragment_VersionOOB(t *testing.T) {
	data := configActionsData(components.EditorClean)
	data.Frame.Version = 5
	var sb strings.Builder
	if err := ActionsEditorFragment(data).Render(context.Background(), &sb); err != nil {
		t.Fatalf("render: %v", err)
	}
	body := sb.String()
	i := strings.Index(body, `id="`+ActionsVersionID+`"`)
	if i < 0 {
		t.Fatalf("fragment has no version label")
	}
	label := body[i : i+strings.Index(body[i:], "</span>")]
	if !strings.Contains(label, `hx-swap-oob="true"`) || !strings.Contains(label, "v5") {
		t.Errorf("version label not swapped out of band: %s", label)
	}
}

func TestActionTemplateRefsAndPreview(t *testing.T) {
	got := ActionTemplateRefs("say {{ .msg }} to {{.who}} {{ .msg }} {{- .tail -}}")
	if strings.Join(got, ",") != "msg,who,tail" {
		t.Errorf("ActionTemplateRefs = %v", got)
	}
	a := &manmanpb.ActionDefinition{
		CommandTemplate: "say [{{ .tag }}] {{ .msg }}",
		InputFields:     []*manmanpb.ActionInputField{{Name: "tag", DefaultValue: "Midgard"}, {Name: "msg"}},
	}
	if p := actionPreviewCommand(a); p != "say [Midgard] {msg}" {
		t.Errorf("preview = %q", p)
	}
}
